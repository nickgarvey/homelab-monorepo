package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"
)

type question struct{ qid, kind, text string }

func loadQuestions(ctx context.Context, db *pgxpool.Pool) ([]question, error) {
	rows, err := db.Query(ctx, `SELECT qid, kind, text FROM questions ORDER BY qid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var qs []question
	for rows.Next() {
		var q question
		if err := rows.Scan(&q.qid, &q.kind, &q.text); err != nil {
			return nil, err
		}
		qs = append(qs, q)
	}
	return qs, rows.Err()
}

// cmdSearch stores each question's top k chunks of the eval set as run
// <name>: by exact cosine distance to the question's embedding, or, with
// -fts, by Postgres full-text rank (any of the question's words).
func cmdSearch(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("search", flag.ExitOnError)
	ef := addEmbedderFlags(fs)
	fts := fs.Bool("fts", false, "rank by full text (run name fts) instead of a model")
	k := fs.Int("k", 20, "results per question")
	runName := fs.String("run", "", "store the results under this run name (default: the model name, or fts)")
	set := fs.String("set", "eval", "eval or all")
	fs.Parse(args)
	db, err := connect(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	qs, err := loadQuestions(ctx, db)
	if err != nil {
		return err
	}
	join := map[string]string{"eval": "JOIN eval_set USING (id)", "all": ""}[*set]
	run := "fts"
	var e *embedder
	var prefix string
	var qextra map[string]any
	if !*fts {
		if run, err = ident(*ef.name); err != nil {
			return err
		}
		if e, err = ef.embedder(); err != nil {
			return err
		}
		prefix = unescape(*ef.queryPrefix)
		if prefix == "" {
			_ = db.QueryRow(ctx, `SELECT query_prefix FROM models WHERE name = $1`, run).Scan(&prefix)
		}
		if *ef.queryExtra != "" {
			if err := json.Unmarshal([]byte(*ef.queryExtra), &qextra); err != nil {
				return fmt.Errorf("-query-extra: %w", err)
			}
		}
	}
	table := run
	if *runName != "" {
		if run, err = ident(*runName); err != nil {
			return err
		}
	}
	if _, err := db.Exec(ctx, `DELETE FROM runs WHERE run = $1`, run); err != nil {
		return err
	}
	for _, q := range qs {
		var ids []string
		if *fts {
			rows, err := db.Query(ctx, fmt.Sprintf(`
				WITH q AS (SELECT to_tsquery('english', replace(plainto_tsquery('english', $1)::text, '&', '|')) AS q)
				SELECT id FROM chunks c %s, q WHERE c.tsv @@ q.q ORDER BY ts_rank_cd(c.tsv, q.q) DESC, id LIMIT $2`, join), q.text, *k)
			if err != nil {
				return err
			}
			for rows.Next() {
				var id string
				rows.Scan(&id)
				ids = append(ids, id)
			}
			rows.Close()
		} else {
			vecs, _, err := e.embed(ctx, []string{prefix + q.text}, qextra)
			if err != nil {
				return fmt.Errorf("%s: %w", q.qid, err)
			}
			rows, err := db.Query(ctx, fmt.Sprintf(`SELECT id FROM emb_%s c %s ORDER BY embedding <=> $1::text::vector, id LIMIT $2`, table, join), vecText(vecs[0]), *k)
			if err != nil {
				return err
			}
			for rows.Next() {
				var id string
				rows.Scan(&id)
				ids = append(ids, id)
			}
			rows.Close()
		}
		for i, id := range ids {
			if _, err := db.Exec(ctx, `INSERT INTO runs (run, qid, rank, id) VALUES ($1, $2, $3, $4)`, run, q.qid, i+1, id); err != nil {
				return err
			}
		}
	}
	slog.Info("searched", "run", run, "questions", len(qs))
	return nil
}
