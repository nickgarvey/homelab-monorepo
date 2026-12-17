package forevermcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Corpus is search_corpus: semantic search over the WoW Forever knowledge
// corpus (forum posts and Warcraft Tavern articles) in corpus-pg
// (k8s/manifests/wow-corpus/README.md, "corpus-pg"). The question is
// embedded with Qwen3-Embedding-4B, the 50 nearest passages come from the
// HNSW index, and a Qwen3-Reranker-0.6B fine-tuned on the corpus orders
// them. Both models are behind litellm. The bake-offs in ait nix-vuUmz.13
// and nix-vuUmz.18 chose them.
type Corpus struct {
	DB          *pgxpool.Pool
	LiteLLM     string // base URL, e.g. http://litellm.litellm.svc.cluster.local:4000
	Key         string
	EmbedModel  string
	RerankModel string
	HTTP        *http.Client
}

// queryPrefix is the instruction the questions were embedded with in the
// bake-off; documents carry none. It must stay as it is.
const queryPrefix = "Instruct: Given a question about World of Warcraft: Forever, retrieve forum posts and articles that answer it\nQuery:"

// candidates is how many passages the reranker orders.
const candidates = 50

type CorpusSearchIn struct {
	Query     string `json:"query" jsonschema:"a question or description of what to find, in plain English"`
	Limit     int    `json:"limit,omitempty" jsonschema:"how many passages to return (default 10, max 25)"`
	Source    string `json:"source,omitempty" jsonschema:"forums-us (the official forum's General Discussion), forums-us-bugs (its Bug Report category: Blizzard's hotfix notes and players' unconfirmed bug reports, which only this value returns), forums-us-ptr (the test realm: not live) or tavern (Warcraft Tavern articles); default all but the players' bug reports"`
	Since     string `json:"since,omitempty" jsonschema:"only passages published on or after this date (YYYY-MM-DD)"`
	StaffOnly bool   `json:"staff_only,omitempty" jsonschema:"only passages holding a Blizzard post"`
}

type CorpusHit struct {
	Score     float64 `json:"score" jsonschema:"the reranker's relevance, 0 to 1"`
	Title     string  `json:"title"`
	URL       string  `json:"url" jsonschema:"the first post of the passage, or the article"`
	Source    string  `json:"source"`
	Published string  `json:"published,omitempty" jsonschema:"when its first post was published (UTC)"`
	Blizzard  bool    `json:"blizzard" jsonschema:"it holds a post by Blizzard staff"`
	Caveat    string  `json:"caveat,omitempty" jsonschema:"why not to take the passage as fact: an unconfirmed bug report, or a test realm change that is not live"`
	Text      string  `json:"text" jsonschema:"the passage: the topic title, then its posts headed #<post number>, (Blizzard) for staff"`
}

type CorpusSearchOut struct {
	Query   string      `json:"query"`
	Results []CorpusHit `json:"results"`
	Note    string      `json:"note,omitempty"`
}

// corpusSources are the sources of packages/wow-corpus.
var corpusSources = []string{"forums-us", "forums-us-bugs", "forums-us-ptr", "tavern"}

// caveat says why a passage of source is not to be taken as fact.
func caveat(source string, blizzard bool) string {
	switch {
	case source == "forums-us-ptr":
		return "About the public test realm: not live, and may change or never ship."
	case source == "forums-us-bugs" && !blizzard:
		return "Players' bug report, not confirmed by Blizzard: it may be wrong, a misunderstanding, or since fixed."
	case source == "forums-us-bugs":
		return "From the bug report forum: only the posts marked (Blizzard) are confirmed."
	}
	return ""
}

// filters are the SQL conditions of a search and their arguments, from $2 on
// ($1 is the question's vector). Players' bug reports are left out unless
// the search names their source.
func (in CorpusSearchIn) filters() (where []string, args []any, err error) {
	where = []string{"embedding IS NOT NULL"}
	if in.Source != "" {
		if !slices.Contains(corpusSources, in.Source) {
			return nil, nil, fmt.Errorf("source: one of %s", strings.Join(corpusSources, ", "))
		}
		args = append(args, in.Source)
		where = append(where, "source = $"+strconv.Itoa(len(args)+1))
	} else {
		where = append(where, "(source <> 'forums-us-bugs' OR 'staff' = ANY(roles))")
	}
	if in.Since != "" {
		t, err := time.Parse("2006-01-02", in.Since)
		if err != nil {
			return nil, nil, fmt.Errorf("since: a date as YYYY-MM-DD")
		}
		args = append(args, t)
		where = append(where, "published >= $"+strconv.Itoa(len(args)+1))
	}
	if in.StaffOnly {
		where = append(where, "'staff' = ANY(roles)")
	}
	return where, args, nil
}

// Search answers search_corpus.
func (c *Corpus) Search(ctx context.Context, in CorpusSearchIn) (CorpusSearchOut, error) {
	out := CorpusSearchOut{Query: in.Query, Results: []CorpusHit{}}
	q := strings.TrimSpace(in.Query)
	if len(q) < 3 {
		return out, fmt.Errorf("query: give a question or a few words")
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 10
	}
	limit = min(limit, 25)
	where, args, err := in.filters()
	if err != nil {
		return out, err
	}

	vec, err := c.embed(ctx, queryPrefix+q)
	if err != nil {
		return out, err
	}
	type cand struct {
		title, url, source, text string
		published                *time.Time
		roles                    []string
	}
	var cands []cand
	err = pgx.BeginFunc(ctx, c.DB, func(tx pgx.Tx) error {
		// ef_search 100 brought back 99 of the exact top 100 in the bake-off;
		// with a filter the scan keeps going until it has enough rows.
		if _, err := tx.Exec(ctx, `SET LOCAL hnsw.ef_search = 100`); err != nil {
			return err
		}
		if len(where) > 1 {
			if _, err := tx.Exec(ctx, `SET LOCAL hnsw.iterative_scan = relaxed_order`); err != nil {
				return err
			}
		}
		sql := `SELECT title, url, source, text, published, roles FROM chunks WHERE ` + strings.Join(where, " AND ") +
			fmt.Sprintf(` ORDER BY embedding <=> $1::halfvec(2560) LIMIT %d`, candidates)
		rows, err := tx.Query(ctx, sql, append([]any{vec}, args...)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x cand
			if err := rows.Scan(&x.title, &x.url, &x.source, &x.text, &x.published, &x.roles); err != nil {
				return err
			}
			cands = append(cands, x)
		}
		return rows.Err()
	})
	if err != nil {
		return out, fmt.Errorf("corpus: %w", err)
	}
	if len(cands) == 0 {
		out.Note = "no passages match"
		return out, nil
	}
	texts := make([]string, len(cands))
	for i, x := range cands {
		texts[i] = x.text
	}
	ranked, err := c.rerank(ctx, q, texts)
	if err != nil {
		return out, err
	}
	for _, r := range ranked {
		if len(out.Results) == limit {
			break
		}
		x := cands[r.Index]
		h := CorpusHit{Score: r.Score, Title: x.title, URL: x.url, Source: x.source, Text: x.text,
			Blizzard: slices.Contains(x.roles, "staff")}
		h.Caveat = caveat(h.Source, h.Blizzard)
		if x.published != nil {
			h.Published = x.published.UTC().Format(time.RFC3339)
		}
		out.Results = append(out.Results, h)
	}
	return out, nil
}

func (c *Corpus) post(ctx context.Context, path string, body any, out any) error {
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimSuffix(c.LiteLLM, "/")+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.Key)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("litellm %s: %s: %.300s", path, resp.Status, rb)
	}
	return json.Unmarshal(rb, out)
}

func (c *Corpus) embed(ctx context.Context, text string) (string, error) {
	var out struct {
		Data []struct {
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := c.post(ctx, "/v1/embeddings", map[string]any{"model": c.EmbedModel, "input": []string{text}}, &out); err != nil {
		return "", err
	}
	if len(out.Data) != 1 || len(out.Data[0].Embedding) != 2560 {
		return "", fmt.Errorf("litellm embeddings: unexpected answer")
	}
	var sb strings.Builder
	sb.WriteByte('[')
	for i, x := range out.Data[0].Embedding {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(strconv.FormatFloat(float64(x), 'g', 7, 32))
	}
	sb.WriteByte(']')
	return sb.String(), nil
}

type rankedDoc struct {
	Index int     `json:"index"`
	Score float64 `json:"relevance_score"`
}

func (c *Corpus) rerank(ctx context.Context, query string, docs []string) ([]rankedDoc, error) {
	var out struct {
		Results []rankedDoc `json:"results"`
	}
	if err := c.post(ctx, "/rerank", map[string]any{"model": c.RerankModel, "query": query, "documents": docs, "top_n": len(docs)}, &out); err != nil {
		return nil, err
	}
	slices.SortStableFunc(out.Results, func(a, b rankedDoc) int {
		switch {
		case a.Score > b.Score:
			return -1
		case a.Score < b.Score:
			return 1
		}
		return 0
	})
	for _, r := range out.Results {
		if r.Index < 0 || r.Index >= len(docs) {
			return nil, fmt.Errorf("litellm rerank: index %d out of range", r.Index)
		}
	}
	return out.Results, nil
}
