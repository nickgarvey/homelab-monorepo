package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// embedder calls an OpenAI-compatible /embeddings endpoint: llama-server,
// litellm, OpenAI.
type embedder struct {
	url, model, key string
	extra           map[string]any
	dims            int // truncate to this many and renormalise (Matryoshka); 0 keeps all
	client          *http.Client
}

func (e *embedder) embed(ctx context.Context, texts []string, extra map[string]any) ([][]float32, int, error) {
	body := map[string]any{"model": e.model, "input": texts}
	for k, v := range e.extra {
		body[k] = v
	}
	for k, v := range extra {
		body[k] = v
	}
	b, _ := json.Marshal(body)
	var lastErr error
	for attempt := 0; attempt < 6; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(1<<attempt) * time.Second)
		}
		req, _ := http.NewRequestWithContext(ctx, "POST", strings.TrimSuffix(e.url, "/")+"/embeddings", bytes.NewReader(b))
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
			lastErr = fmt.Errorf("%s: %s", resp.Status, truncate(string(rb), 300))
			if resp.StatusCode == 400 || resp.StatusCode == 401 || resp.StatusCode == 403 || resp.StatusCode == 404 {
				return nil, 0, lastErr
			}
			continue
		}
		var out struct {
			Data []struct {
				Index     int       `json:"index"`
				Embedding []float32 `json:"embedding"`
			} `json:"data"`
			Usage struct {
				PromptTokens int `json:"prompt_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal(rb, &out); err != nil {
			return nil, 0, err
		}
		if len(out.Data) != len(texts) {
			return nil, 0, fmt.Errorf("asked for %d embeddings, got %d", len(texts), len(out.Data))
		}
		vecs := make([][]float32, len(texts))
		for _, d := range out.Data {
			vecs[d.Index] = normalise(d.Embedding, e.dims)
		}
		return vecs, out.Usage.PromptTokens, nil
	}
	return nil, 0, lastErr
}

func normalise(v []float32, dims int) []float32 {
	if dims > 0 && dims < len(v) {
		v = v[:dims]
	}
	var s float64
	for _, x := range v {
		s += float64(x) * float64(x)
	}
	n := float32(math.Sqrt(s))
	if n == 0 {
		return v
	}
	out := make([]float32, len(v))
	for i, x := range v {
		out[i] = x / n
	}
	return out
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

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// embedderFlags are the flags that say how to reach a model.
type embedderFlags struct {
	name, url, model, keyEnv, extra, queryPrefix, queryExtra *string
	dims                                                     *int
}

func addEmbedderFlags(fs *flag.FlagSet) embedderFlags {
	return embedderFlags{
		name:        fs.String("name", "", "short name; the vectors go in emb_<name>"),
		url:         fs.String("url", "http://127.0.0.1:8090/v1", "OpenAI-compatible base URL"),
		model:       fs.String("model", "", "model name sent to the endpoint"),
		keyEnv:      fs.String("key-env", "", "environment variable holding the API key"),
		extra:       fs.String("doc-extra", "", "JSON object merged into document requests"),
		queryPrefix: fs.String("query-prefix", "", `text put before each question ("\n" for a newline)`),
		queryExtra:  fs.String("query-extra", "", "JSON object merged into question requests"),
		dims:        fs.Int("dims", 0, "keep the first N dimensions (Matryoshka); 0 keeps all"),
	}
}

func (f embedderFlags) embedder() (*embedder, error) {
	e := &embedder{url: *f.url, model: *f.model, dims: *f.dims, client: &http.Client{Timeout: 10 * time.Minute}}
	if *f.keyEnv != "" {
		e.key = os.Getenv(*f.keyEnv)
		if e.key == "" {
			return nil, fmt.Errorf("%s is empty", *f.keyEnv)
		}
	}
	if *f.extra != "" {
		if err := json.Unmarshal([]byte(*f.extra), &e.extra); err != nil {
			return nil, fmt.Errorf("-doc-extra: %w", err)
		}
	}
	return e, nil
}

func cmdEmbed(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("embed", flag.ExitOnError)
	ef := addEmbedderFlags(fs)
	set := fs.String("set", "eval", "eval (the eval set) or all (every chunk)")
	batch := fs.Int("batch", 32, "texts per request")
	workers := fs.Int("workers", 4, "requests in flight")
	limit := fs.Int("limit", 0, "stop after this many chunks (0: all)")
	fs.Parse(args)
	name, err := ident(*ef.name)
	if err != nil {
		return err
	}
	e, err := ef.embedder()
	if err != nil {
		return err
	}
	db, err := connect(ctx)
	if err != nil {
		return err
	}
	defer db.Close()

	// Learn the dimension from one call, and make the table.
	probe, _, err := e.embed(ctx, []string{"probe"}, nil)
	if err != nil {
		return err
	}
	dims := len(probe[0])
	table := "emb_" + name
	if _, err := db.Exec(ctx, fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (id text PRIMARY KEY REFERENCES chunks, embedding vector(%d) NOT NULL)`, table, dims)); err != nil {
		return err
	}
	if _, err := db.Exec(ctx, `INSERT INTO models (name, model, dims, query_prefix) VALUES ($1, $2, $3, $4)
		ON CONFLICT (name) DO UPDATE SET model = $2, dims = $3, query_prefix = $4`,
		name, *ef.model, dims, unescape(*ef.queryPrefix)); err != nil {
		return err
	}

	q := fmt.Sprintf(`SELECT c.id, c.text FROM chunks c %s WHERE NOT EXISTS (SELECT 1 FROM %s e WHERE e.id = c.id) ORDER BY c.id`,
		map[string]string{"eval": "JOIN eval_set USING (id)", "all": ""}[*set], table)
	if *limit > 0 {
		q += fmt.Sprintf(" LIMIT %d", *limit)
	}
	rows, err := db.Query(ctx, q)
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
	if err := rows.Err(); err != nil {
		return err
	}
	slog.Info("to embed", "model", name, "chunks", len(todo), "dims", dims)

	jobs := make(chan []item)
	var done, tokens atomic.Int64
	var firstErr error
	var mu sync.Mutex
	start := time.Now()
	var wg sync.WaitGroup
	for w := 0; w < *workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for b := range jobs {
				texts := make([]string, len(b))
				for i, it := range b {
					texts[i] = it.text
				}
				vecs, n, err := e.embed(ctx, texts, nil)
				if err == nil {
					err = storeVecs(ctx, db, table, b, vecs, func(it item) string { return it.id })
				}
				if err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					mu.Unlock()
					continue
				}
				tokens.Add(int64(n))
				d := done.Add(int64(len(b)))
				if d%(int64(*batch)*50) < int64(len(b)) {
					el := time.Since(start).Seconds()
					slog.Info("progress", "done", d, "of", len(todo), "tok/s", int(float64(tokens.Load())/el))
				}
			}
		}()
	}
	for i := 0; i < len(todo); i += *batch {
		mu.Lock()
		failed := firstErr != nil
		mu.Unlock()
		if failed {
			break
		}
		jobs <- todo[i:min(i+*batch, len(todo))]
	}
	close(jobs)
	wg.Wait()
	secs := time.Since(start).Seconds()
	if _, err := db.Exec(ctx, `UPDATE models SET tokens = tokens + $2, seconds = seconds + $3 WHERE name = $1`, name, tokens.Load(), secs); err != nil {
		return err
	}
	slog.Info("embedded", "model", name, "chunks", done.Load(), "tokens", tokens.Load(), "seconds", int(secs))
	return firstErr
}

func storeVecs[T any](ctx context.Context, db *pgxpool.Pool, table string, items []T, vecs [][]float32, id func(T) string) error {
	b := &pgx.Batch{}
	for i, it := range items {
		b.Queue(fmt.Sprintf(`INSERT INTO %s (id, embedding) VALUES ($1, $2::text::vector) ON CONFLICT (id) DO NOTHING`, table), id(it), vecText(vecs[i]))
	}
	return db.SendBatch(ctx, b).Close()
}

func unescape(s string) string { return strings.ReplaceAll(s, `\n`, "\n") }
