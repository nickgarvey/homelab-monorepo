// Package search is the search stage: it keeps the corpus search index in
// the Postgres corpus-pg (k8s/manifests/wow-corpus/README.md, "corpus-pg")
// up to date with the docs in the bucket.
//
//  1. Every docs part not loaded yet goes into table docs, which keeps each
//     document's newest revision; the topics (or articles) whose documents
//     changed are marked in dirty_topics.
//  2. Each marked topic is cut into chunks again (internal/chunk). Chunk ids
//     hash their text, so the topic's unchanged chunks keep their rows and
//     vectors; chunks it no longer produces are deleted.
//  3. Every hotfix part not loaded yet (internal/hotfix) replaces its posts'
//     rows in table hotfixes.
//  4. Chunks without a vector are embedded (newest first), up to a cap per
//     run; the rest wait for the next run.
//
// Every step is idempotent: a retry or an extra run finds nothing to do.
package search

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"homelab/wow-corpus/internal/blob"
	"homelab/wow-corpus/internal/chunk"
	"homelab/wow-corpus/internal/docs"
	"homelab/wow-corpus/internal/hotfix"
)

// Dims is the embedding size of Qwen3-Embedding-4B, which the corpus was
// chosen to be embedded with (ait nix-vuUmz.13).
const Dims = 2560

// Config says where the index and the embedder are.
type Config struct {
	DSN        string // corpus-pg, as a libpq connection string
	EmbedURL   string // OpenAI-compatible base URL (litellm)
	EmbedModel string
	EmbedKey   string
	EmbedMax   int           // most chunks embedded per run
	EmbedTime  time.Duration // most time spent embedding per run
	Batch      int           // chunks per embedding request
	Workers    int           // embedding requests in flight
}

// DefaultConfig: the embedder on wabbajack's iGPU does about 4.4 chunks a
// second, so a run embeds for at most 40 minutes.
var DefaultConfig = Config{EmbedModel: "qwen3-embedding-4b", EmbedMax: 20000, EmbedTime: 40 * time.Minute, Batch: 16, Workers: 4}

// Result is what a run did.
type Result struct {
	Parts         int    `json:"parts"`
	Docs          int64  `json:"docs"`
	Topics        int    `json:"topics"`
	ChunksAdded   int64  `json:"chunks_added"`
	ChunksRemoved int64  `json:"chunks_removed"`
	Embedded      int    `json:"embedded"`
	Pending       int64  `json:"pending"`
	HotfixParts   int    `json:"hotfix_parts,omitempty"`
	Stopped       string `json:"stopped,omitempty"`
	Skipped       string `json:"skipped,omitempty"`
}

var schema = []string{
	`CREATE EXTENSION IF NOT EXISTS vector`,
	// The newest revision of every document.
	`CREATE TABLE IF NOT EXISTS docs (
		key text PRIMARY KEY,
		source text NOT NULL,
		hash text NOT NULL,
		topic_key text NOT NULL,
		post_number int,
		url text NOT NULL,
		title text NOT NULL,
		role text NOT NULL,
		published timestamptz,
		fetched_at timestamptz NOT NULL,
		text text NOT NULL)`,
	`CREATE INDEX IF NOT EXISTS docs_topic ON docs (topic_key)`,
	`CREATE TABLE IF NOT EXISTS parts (part text PRIMARY KEY, loaded_at timestamptz NOT NULL)`,
	`CREATE TABLE IF NOT EXISTS dirty_topics (topic_key text PRIMARY KEY)`,
	// The searchable passages. Same layout as the bake-off's table, so its
	// vectors could be restored into it.
	`CREATE TABLE IF NOT EXISTS chunks (
		id text PRIMARY KEY,
		source text NOT NULL,
		topic_key text NOT NULL,
		url text NOT NULL,
		title text NOT NULL,
		published timestamptz,
		roles text[] NOT NULL,
		doc_keys text[] NOT NULL,
		text text NOT NULL,
		tokens int NOT NULL,
		tsv tsvector GENERATED ALWAYS AS (to_tsvector('english', text)) STORED,
		embedding halfvec(2560))`,
	`CREATE INDEX IF NOT EXISTS chunks_tsv ON chunks USING gin (tsv)`,
	`CREATE INDEX IF NOT EXISTS chunks_topic ON chunks (topic_key)`,
	`CREATE INDEX IF NOT EXISTS chunks_embedding_hnsw ON chunks USING hnsw (embedding halfvec_cosine_ops)`,
	`CREATE INDEX IF NOT EXISTS chunks_unembedded ON chunks (published) WHERE embedding IS NULL`,
	// Each Blizzard post's current hotfix rows (internal/hotfix).
	`CREATE TABLE IF NOT EXISTS hotfixes (
		doc_key text NOT NULL,
		n int NOT NULL,
		doc_hash text NOT NULL,
		url text NOT NULL,
		title text NOT NULL,
		published timestamptz,
		effective timestamptz,
		heading text NOT NULL,
		entity text NOT NULL,
		change text NOT NULL,
		old text NOT NULL,
		new text NOT NULL,
		model text NOT NULL,
		extracted_at timestamptz NOT NULL,
		PRIMARY KEY (doc_key, n))`,
	`CREATE INDEX IF NOT EXISTS hotfixes_effective ON hotfixes (effective)`,
	// Readers (the WoW Forever MCP).
	`GRANT USAGE ON SCHEMA public TO wow_corpus_read`,
	`GRANT SELECT ON ALL TABLES IN SCHEMA public TO wow_corpus_read`,
	`ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT ON TABLES TO wow_corpus_read`,
}

// Migrate creates what is missing.
func Migrate(ctx context.Context, db *pgxpool.Pool) error {
	for _, s := range schema {
		if _, err := db.Exec(ctx, s); err != nil {
			return fmt.Errorf("%.60s: %w", s, err)
		}
	}
	return nil
}

// Run is the search stage.
func Run(ctx context.Context, st blob.Store, cfg Config) (Result, error) {
	var res Result
	if cfg.DSN == "" {
		res.Skipped = "no CORPUS_PG_DSN"
		return res, nil
	}
	db, err := pgxpool.New(ctx, cfg.DSN)
	if err != nil {
		return res, err
	}
	defer db.Close()
	if err := Migrate(ctx, db); err != nil {
		return res, err
	}
	if err := loadParts(ctx, st, db, &res); err != nil {
		return res, fmt.Errorf("load docs: %w", err)
	}
	if err := rechunk(ctx, db, &res); err != nil {
		return res, fmt.Errorf("chunk: %w", err)
	}
	if err := loadHotfixes(ctx, st, db, &res); err != nil {
		return res, fmt.Errorf("load hotfixes: %w", err)
	}
	if err := embed(ctx, db, cfg, &res); err != nil {
		return res, fmt.Errorf("embed: %w", err)
	}
	return res, nil
}

// topicOf gives a document's topic and its place in it: a forum post's URL
// is .../t/<slug>/<topic id>/<post number>; anything else is its own topic.
func topicOf(d docs.Doc) (string, *int32) {
	if strings.HasPrefix(d.Source, "forums") {
		f := strings.Split(strings.TrimRight(d.URL, "/"), "/")
		if len(f) >= 4 && f[len(f)-4] == "t" {
			if _, err := strconv.ParseInt(f[len(f)-2], 10, 64); err == nil {
				if n, err := strconv.Atoi(f[len(f)-1]); err == nil {
					p := int32(n)
					return d.Source + ":topic:" + f[len(f)-2], &p
				}
			}
		}
	}
	return d.Key, nil
}

func loadParts(ctx context.Context, st blob.Store, db *pgxpool.Pool, res *Result) error {
	parts, err := docs.Parts(ctx, st)
	if err != nil {
		return err
	}
	loaded := map[string]bool{}
	rows, err := db.Query(ctx, `SELECT part FROM parts`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return err
		}
		loaded[p] = true
	}
	rows.Close()
	for _, p := range parts {
		if loaded[p] {
			continue
		}
		ds, err := docs.ReadPart(ctx, st, p)
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		n, err := loadPart(ctx, db, p, ds)
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		res.Parts++
		res.Docs += n
	}
	return nil
}

// loadPart stores a part's documents where they are newer than the stored
// revision, marks their topics, and records the part, in one transaction.
func loadPart(ctx context.Context, db *pgxpool.Pool, part string, ds []docs.Doc) (int64, error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `CREATE TEMP TABLE new_docs (LIKE docs) ON COMMIT DROP`); err != nil {
		return 0, err
	}
	cols := []string{"key", "source", "hash", "topic_key", "post_number", "url", "title", "role", "published", "fetched_at", "text"}
	_, err = tx.CopyFrom(ctx, pgx.Identifier{"new_docs"}, cols, pgx.CopyFromSlice(len(ds), func(i int) ([]any, error) {
		d := ds[i]
		topic, num := topicOf(d)
		var pub any
		if !d.Published.IsZero() {
			pub = d.Published
		}
		return []any{d.Key, d.Source, d.Hash, topic, num, d.URL, d.Title, d.Role, pub, d.FetchedAt, d.Text}, nil
	}))
	if err != nil {
		return 0, err
	}
	_, err = tx.Exec(ctx, `
		WITH up AS (
			INSERT INTO docs SELECT DISTINCT ON (key) * FROM new_docs ORDER BY key, fetched_at DESC
			ON CONFLICT (key) DO UPDATE SET source = EXCLUDED.source, hash = EXCLUDED.hash,
				topic_key = EXCLUDED.topic_key, post_number = EXCLUDED.post_number, url = EXCLUDED.url,
				title = EXCLUDED.title, role = EXCLUDED.role, published = EXCLUDED.published,
				fetched_at = EXCLUDED.fetched_at, text = EXCLUDED.text
			WHERE docs.fetched_at < EXCLUDED.fetched_at
			RETURNING topic_key)
		INSERT INTO dirty_topics SELECT DISTINCT topic_key FROM up ON CONFLICT DO NOTHING`)
	if err != nil {
		return 0, err
	}
	var n int64
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM new_docs`).Scan(&n); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO parts (part, loaded_at) VALUES ($1, now())`, part); err != nil {
		return 0, err
	}
	return n, tx.Commit(ctx)
}

// rechunk cuts every marked topic again, 200 topics per transaction.
func rechunk(ctx context.Context, db *pgxpool.Pool, res *Result) error {
	for {
		var topics []string
		rows, err := db.Query(ctx, `SELECT topic_key FROM dirty_topics ORDER BY topic_key LIMIT 200`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var t string
			if err := rows.Scan(&t); err != nil {
				return err
			}
			topics = append(topics, t)
		}
		rows.Close()
		if len(topics) == 0 {
			return nil
		}
		if err := rechunkTopics(ctx, db, topics, res); err != nil {
			return err
		}
		res.Topics += len(topics)
	}
}

func rechunkTopics(ctx context.Context, db *pgxpool.Pool, topics []string, res *Result) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, `SELECT topic_key, key, source, post_number, url, title, role, published, text
		FROM docs WHERE topic_key = ANY($1) ORDER BY topic_key, post_number, key`, topics)
	if err != nil {
		return err
	}
	type topic struct {
		source, title string
		posts         []chunk.Post
		article       *docs.Doc
	}
	byTopic := map[string]*topic{}
	for rows.Next() {
		var tk, key, source, url, title, role, text string
		var num *int32
		var pub *time.Time
		if err := rows.Scan(&tk, &key, &source, &num, &url, &title, &role, &pub, &text); err != nil {
			return err
		}
		t := byTopic[tk]
		if t == nil {
			t = &topic{source: source, title: title}
			byTopic[tk] = t
		}
		var published time.Time
		if pub != nil {
			published = *pub
		}
		if num == nil {
			t.article = &docs.Doc{Key: key, Source: source, URL: url, Title: title, Role: role, Published: published, Text: text}
			continue
		}
		t.posts = append(t.posts, chunk.Post{Key: key, Number: int(*num), Role: role, Published: published, URL: url, Text: text})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var all []chunk.Chunk
	keep := map[string][]string{}
	for _, tk := range topics {
		t := byTopic[tk]
		var cs []chunk.Chunk
		switch {
		case t == nil:
		case t.article != nil:
			a := t.article
			cs = chunk.Article(a.Source, a.Key, a.URL, a.Title, a.Role, a.Published, a.Text, chunk.MaxTokens)
		default:
			cs = chunk.Topic(t.source, tk, t.title, t.posts, chunk.MaxTokens)
		}
		for _, c := range cs {
			keep[tk] = append(keep[tk], c.ID)
		}
		all = append(all, cs...)
	}
	if _, err := tx.Exec(ctx, `CREATE TEMP TABLE new_chunks (LIKE chunks INCLUDING DEFAULTS) ON COMMIT DROP`); err != nil {
		return err
	}
	cols := []string{"id", "source", "topic_key", "url", "title", "published", "roles", "doc_keys", "text", "tokens"}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"new_chunks"}, cols, pgx.CopyFromSlice(len(all), func(i int) ([]any, error) {
		c := all[i]
		var pub any
		if !c.Published.IsZero() {
			pub = c.Published
		}
		return []any{c.ID, c.Source, c.TopicKey, c.URL, c.Title, pub, c.Roles, c.DocKeys, c.Text, c.Tokens}, nil
	})); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO chunks (id, source, topic_key, url, title, published, roles, doc_keys, text, tokens)
		SELECT DISTINCT ON (id) id, source, topic_key, url, title, published, roles, doc_keys, text, tokens FROM new_chunks
		ON CONFLICT (id) DO NOTHING`)
	if err != nil {
		return err
	}
	res.ChunksAdded += tag.RowsAffected()
	for _, tk := range topics {
		ids := keep[tk]
		if ids == nil {
			ids = []string{}
		}
		tag, err := tx.Exec(ctx, `DELETE FROM chunks WHERE topic_key = $1 AND NOT (id = ANY($2))`, tk, ids)
		if err != nil {
			return err
		}
		res.ChunksRemoved += tag.RowsAffected()
	}
	if _, err := tx.Exec(ctx, `DELETE FROM dirty_topics WHERE topic_key = ANY($1)`, topics); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// embed gives vectors to the chunks that have none, newest first, until the
// cap or the time limit.
func embed(ctx context.Context, db *pgxpool.Pool, cfg Config, res *Result) error {
	if err := db.QueryRow(ctx, `SELECT count(*) FROM chunks WHERE embedding IS NULL`).Scan(&res.Pending); err != nil {
		return err
	}
	if res.Pending == 0 {
		return nil
	}
	if cfg.EmbedURL == "" {
		res.Stopped = "no embedder configured"
		return nil
	}
	rows, err := db.Query(ctx, `SELECT id, text FROM chunks WHERE embedding IS NULL ORDER BY published DESC NULLS LAST, id LIMIT $1`, cfg.EmbedMax)
	if err != nil {
		return err
	}
	type item struct{ id, text string }
	var todo []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.text); err != nil {
			return err
		}
		todo = append(todo, it)
	}
	rows.Close()
	e := &embedder{url: cfg.EmbedURL, model: cfg.EmbedModel, key: cfg.EmbedKey, client: &http.Client{Timeout: 5 * time.Minute}}
	deadline := time.Now().Add(cfg.EmbedTime)
	jobs := make(chan []item)
	var mu sync.Mutex
	var firstErr error
	done := 0
	var wg sync.WaitGroup
	for w := 0; w < max(cfg.Workers, 1); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for b := range jobs {
				texts := make([]string, len(b))
				for i, it := range b {
					texts[i] = it.text
				}
				vecs, err := e.embed(ctx, texts)
				if err == nil {
					batch := &pgx.Batch{}
					for i, it := range b {
						batch.Queue(`UPDATE chunks SET embedding = $2::text::halfvec WHERE id = $1`, it.id, vecText(vecs[i]))
					}
					err = db.SendBatch(ctx, batch).Close()
				}
				mu.Lock()
				if err != nil && firstErr == nil {
					firstErr = err
				}
				if err == nil {
					done += len(b)
				}
				mu.Unlock()
			}
		}()
	}
	stop := ""
	for i := 0; i < len(todo); i += max(cfg.Batch, 1) {
		mu.Lock()
		failed := firstErr != nil
		mu.Unlock()
		if failed {
			break
		}
		if time.Now().After(deadline) {
			stop = fmt.Sprintf("time limit %s reached", cfg.EmbedTime)
			break
		}
		jobs <- todo[i:min(i+max(cfg.Batch, 1), len(todo))]
	}
	close(jobs)
	wg.Wait()
	res.Embedded = done
	res.Pending -= int64(done)
	if firstErr != nil {
		return firstErr
	}
	if res.Pending > 0 {
		if stop == "" {
			stop = fmt.Sprintf("cap of %d chunks reached", cfg.EmbedMax)
		}
		res.Stopped = fmt.Sprintf("%s; %d chunks wait for the next run", stop, res.Pending)
	}
	slog.Info("search: embedded", "chunks", done, "pending", res.Pending)
	return nil
}

type embedder struct {
	url, model, key string
	client          *http.Client
}

func (e *embedder) embed(ctx context.Context, texts []string) ([][]float32, error) {
	body, _ := json.Marshal(map[string]any{"model": e.model, "input": texts})
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(5<<attempt) * time.Second):
			}
		}
		req, _ := http.NewRequestWithContext(ctx, "POST", strings.TrimSuffix(e.url, "/")+"/embeddings", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if e.key != "" {
			req.Header.Set("Authorization", "Bearer "+e.key)
		}
		resp, err := e.client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		rb, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			lastErr = fmt.Errorf("embedder: %s: %.200s", resp.Status, rb)
			if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != 429 {
				return nil, lastErr
			}
			continue
		}
		var out struct {
			Data []struct {
				Index     int       `json:"index"`
				Embedding []float32 `json:"embedding"`
			} `json:"data"`
		}
		if err := json.Unmarshal(rb, &out); err != nil {
			return nil, err
		}
		if len(out.Data) != len(texts) {
			return nil, fmt.Errorf("embedder: asked for %d, got %d", len(texts), len(out.Data))
		}
		vecs := make([][]float32, len(texts))
		for _, d := range out.Data {
			if len(d.Embedding) != Dims {
				return nil, fmt.Errorf("embedder: %d dimensions, want %d", len(d.Embedding), Dims)
			}
			vecs[d.Index] = d.Embedding
		}
		return vecs, nil
	}
	return nil, lastErr
}

func vecText(v []float32) string {
	var sb strings.Builder
	sb.WriteByte('[')
	for i, x := range v {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(strconv.FormatFloat(float64(x), 'g', 7, 32))
	}
	sb.WriteByte(']')
	return sb.String()
}

// loadHotfixes loads every hotfix part not loaded yet, oldest first: a part's
// rows replace the older rows of the same posts.
func loadHotfixes(ctx context.Context, st blob.Store, db *pgxpool.Pool, res *Result) error {
	parts, err := hotfix.Parts(ctx, st)
	if err != nil {
		return err
	}
	for _, p := range parts {
		var done bool
		if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM parts WHERE part = $1)`, p).Scan(&done); err != nil {
			return err
		}
		if done {
			continue
		}
		rows, err := hotfix.ReadPart(ctx, st, p)
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		if err := loadHotfixPart(ctx, db, p, rows); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		res.HotfixParts++
	}
	return nil
}

func loadHotfixPart(ctx context.Context, db *pgxpool.Pool, part string, rows []hotfix.Row) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	newest := map[string]time.Time{}
	for _, r := range rows {
		if r.ExtractedAt.After(newest[r.DocKey]) {
			newest[r.DocKey] = r.ExtractedAt
		}
	}
	for k, t := range newest {
		if _, err := tx.Exec(ctx, `DELETE FROM hotfixes WHERE doc_key = $1 AND extracted_at < $2`, k, t); err != nil {
			return err
		}
	}
	b := &pgx.Batch{}
	for _, r := range rows {
		if !r.ExtractedAt.Equal(newest[r.DocKey]) {
			continue
		}
		var pub, eff any
		if !r.Published.IsZero() {
			pub = r.Published
		}
		if !r.Effective.IsZero() {
			eff = r.Effective
		}
		b.Queue(`INSERT INTO hotfixes (doc_key, n, doc_hash, url, title, published, effective, heading, entity, change, old, new, model, extracted_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
			ON CONFLICT (doc_key, n) DO UPDATE SET doc_hash = EXCLUDED.doc_hash, url = EXCLUDED.url, title = EXCLUDED.title,
				published = EXCLUDED.published, effective = EXCLUDED.effective, heading = EXCLUDED.heading,
				entity = EXCLUDED.entity, change = EXCLUDED.change, old = EXCLUDED.old, new = EXCLUDED.new,
				model = EXCLUDED.model, extracted_at = EXCLUDED.extracted_at
			WHERE hotfixes.extracted_at <= EXCLUDED.extracted_at`,
			r.DocKey, r.N, r.DocHash, r.URL, r.Title, pub, eff, r.Heading, r.Entity, r.Change, r.Old, r.New, r.Model, r.ExtractedAt)
	}
	if err := tx.SendBatch(ctx, b).Close(); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO parts (part, loaded_at) VALUES ($1, now())`, part); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
