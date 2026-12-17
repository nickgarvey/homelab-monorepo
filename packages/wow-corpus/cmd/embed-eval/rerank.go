package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"
)

// cmdRerank re-orders another run's top -k per question with a reranker
// behind llama-server's /v1/rerank, and stores the new top 20 as run -out.
func cmdRerank(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("rerank", flag.ExitOnError)
	from := fs.String("from", "", "the run whose results are reranked")
	out := fs.String("out", "", "the new run's name")
	k := fs.Int("k", 50, "rerank this many of -from's results")
	keep := fs.Int("keep", 20, "store this many")
	rest := fs.Bool("rest", false, "after the reranked top k, keep -from's order (a cascade)")
	url := fs.String("url", "http://127.0.0.1:8090/v1", "llama-server base URL")
	model := fs.String("model", "reranker", "model name sent")
	fs.Parse(args)
	name, err := ident(*out)
	if err != nil {
		return err
	}
	db, err := connect(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	qs, err := loadQuestions(ctx, db)
	if err != nil {
		return err
	}
	if _, err := db.Exec(ctx, `DELETE FROM runs WHERE run = $1`, name); err != nil {
		return err
	}
	client := &http.Client{Timeout: 10 * time.Minute}
	start := time.Now()
	for _, q := range qs {
		rows, err := db.Query(ctx, `SELECT r.id, c.text FROM runs r JOIN chunks c ON c.id = r.id WHERE r.run = $1 AND r.qid = $2 AND r.rank <= $3 ORDER BY r.rank`, *from, q.qid, *k)
		if err != nil {
			return err
		}
		var ids, texts []string
		for rows.Next() {
			var id, t string
			rows.Scan(&id, &t)
			ids, texts = append(ids, id), append(texts, t)
		}
		rows.Close()
		if len(ids) == 0 {
			return fmt.Errorf("run %s has nothing for %s", *from, q.qid)
		}
		body, _ := json.Marshal(map[string]any{"model": *model, "query": q.text, "documents": texts, "top_n": len(texts)})
		req, _ := http.NewRequestWithContext(ctx, "POST", strings.TrimSuffix(*url, "/")+"/rerank", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		rb, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			return fmt.Errorf("%s: %s", resp.Status, truncate(string(rb), 300))
		}
		var res struct {
			Results []struct {
				Index int     `json:"index"`
				Score float64 `json:"relevance_score"`
			} `json:"results"`
		}
		if err := json.Unmarshal(rb, &res); err != nil {
			return err
		}
		sort.SliceStable(res.Results, func(a, b int) bool { return res.Results[a].Score > res.Results[b].Score })
		order := make([]string, 0, *keep)
		for _, r := range res.Results {
			order = append(order, ids[r.Index])
		}
		if *rest {
			// A cascade: the run's order below its top k follows the reranked ones.
			rows, err := db.Query(ctx, `SELECT id FROM runs WHERE run = $1 AND qid = $2 AND rank > $3 ORDER BY rank`, *from, q.qid, *k)
			if err != nil {
				return err
			}
			for rows.Next() {
				var id string
				rows.Scan(&id)
				order = append(order, id)
			}
			rows.Close()
		}
		for i, id := range order {
			if i >= *keep {
				break
			}
			if _, err := db.Exec(ctx, `INSERT INTO runs (run, qid, rank, id) VALUES ($1, $2, $3, $4)`, name, q.qid, i+1, id); err != nil {
				return err
			}
		}
	}
	slog.Info("reranked", "run", name, "from", *from, "questions", len(qs), "seconds", int(time.Since(start).Seconds()))
	return nil
}
