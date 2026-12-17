// embed-eval compares embedding models on the WoW corpus and loads the
// corpus into pgvector (ait nix-vuUmz.13). Everything lives in one Postgres
// with the vector extension: the chunks, one table of vectors per model,
// the questions, each model's results and the judge's grades.
//
//	embed-eval chunk  -docs docs.parquet       cut every document into chunks (table chunks)
//	embed-eval embed  -name n -url u -model m  embed the eval set (or -set all) into emb_<n>
//	embed-eval search -name n ...              each question's top 20 from emb_<n> (or -fts) into runs
//	embed-eval judge  -url u -model m          grade the pooled results of every run into grades
//	embed-eval judge-claude -direct|-submit|-collect id  grade the pool with Claude (ANTHROPIC_API_KEY)
//	embed-eval agree -a j1 -b j2               how two judges agree
//	embed-eval rerank -from r -out r2          rerank a run's top 50 with llama-server /v1/rerank
//	embed-eval score                           nDCG@10, Recall@20 and MRR per run, alone and fused with fts
//
// The database is PGURL, or the local test container: postgres://corpus@127.0.0.1:5433/corpus
// with the password in ~/wow-corpus-rag/pgpass.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: embed-eval chunk|embed|search|judge|score [flags]")
		os.Exit(2)
	}
	cmds := map[string]func(context.Context, []string) error{
		"chunk": cmdChunk, "embed": cmdEmbed, "search": cmdSearch, "judge": cmdJudge, "score": cmdScore,
		"judge-claude": cmdJudgeClaude, "agree": cmdAgree, "rerank": cmdRerank,
	}
	f, ok := cmds[os.Args[1]]
	if !ok {
		fmt.Fprintf(os.Stderr, "unknown command %q\n", os.Args[1])
		os.Exit(2)
	}
	if err := f(context.Background(), os.Args[2:]); err != nil {
		slog.Error("embed-eval", "error", err)
		os.Exit(1)
	}
}

func connect(ctx context.Context) (*pgxpool.Pool, error) {
	url := os.Getenv("PGURL")
	if url == "" {
		home, _ := os.UserHomeDir()
		pw, err := os.ReadFile(filepath.Join(home, "wow-corpus-rag", "pgpass"))
		if err != nil {
			return nil, fmt.Errorf("no PGURL and no ~/wow-corpus-rag/pgpass: %w", err)
		}
		url = fmt.Sprintf("postgres://corpus:%s@127.0.0.1:5433/corpus?sslmode=disable", strings.TrimSpace(string(pw)))
	}
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	_, err = pool.Exec(ctx, schema)
	return pool, err
}

const schema = `
CREATE EXTENSION IF NOT EXISTS vector;
CREATE TABLE IF NOT EXISTS chunks (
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
  tsv tsvector GENERATED ALWAYS AS (to_tsvector('english', text)) STORED
);
CREATE INDEX IF NOT EXISTS chunks_tsv ON chunks USING gin (tsv);
CREATE INDEX IF NOT EXISTS chunks_topic ON chunks (topic_key);
-- The chunks the models are compared on.
CREATE TABLE IF NOT EXISTS eval_set (id text PRIMARY KEY REFERENCES chunks);
CREATE TABLE IF NOT EXISTS questions (
  qid text PRIMARY KEY,
  kind text NOT NULL,       -- user, forum, change
  text text NOT NULL,
  note text NOT NULL DEFAULT ''
);
-- Each run's ranked results: a model, fts, or a fusion is computed at score time.
CREATE TABLE IF NOT EXISTS runs (
  run text NOT NULL,
  qid text NOT NULL REFERENCES questions,
  rank int NOT NULL,
  id text NOT NULL REFERENCES chunks,
  PRIMARY KEY (run, qid, rank)
);
CREATE TABLE IF NOT EXISTS grades (
  qid text NOT NULL REFERENCES questions,
  id text NOT NULL REFERENCES chunks,
  grade int NOT NULL,       -- 0 not relevant, 1 partly, 2 answers it
  judge text NOT NULL,
  PRIMARY KEY (qid, id, judge)
);
-- Model metadata: what each emb_<name> table was made with.
CREATE TABLE IF NOT EXISTS models (
  name text PRIMARY KEY,
  model text NOT NULL,
  dims int NOT NULL,
  query_prefix text NOT NULL,
  tokens bigint NOT NULL DEFAULT 0,
  seconds double precision NOT NULL DEFAULT 0
);
`

// ident checks a name used in a table name.
func ident(s string) (string, error) {
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_') {
			return "", fmt.Errorf("name %q: only a-z, 0-9 and _", s)
		}
	}
	if s == "" {
		return "", fmt.Errorf("empty name")
	}
	return s, nil
}
