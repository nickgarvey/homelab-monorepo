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
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const judgePrompt = `You grade search results for a question about World of Warcraft: Forever, a 2026 game built on Classic-era content with its own changes. The passages are posts from the official WoW Forever forum or Warcraft Tavern articles.

Grade each passage for the question:
2 = it answers the question, or gives the specific information the question asks for.
1 = it is about what the question asks and gives some useful information, but not the answer.
0 = it does not help answer the question (another topic, or only mentions the same words).

Judge only what the passage says; do not use your own knowledge of the game.
Reply with JSON only: {"grades": [{"n": <passage number>, "grade": <0, 1 or 2>}, ...]} with one entry per passage.`

// cmdJudge grades, for every question, the union of every run's top
// -depth results that this judge has not graded yet.
func cmdJudge(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("judge", flag.ExitOnError)
	url := fs.String("url", "", "OpenAI-compatible base URL of the judge LLM")
	model := fs.String("model", "", "judge model")
	keyEnv := fs.String("key-env", "", "environment variable holding the API key")
	name := fs.String("judge", "", "name recorded with the grades (default: the model)")
	extra := fs.String("extra", "", "JSON object merged into each chat request")
	depth := fs.Int("depth", 20, "pool each run's top N")
	per := fs.Int("per", 8, "passages per request")
	workers := fs.Int("workers", 2, "requests in flight")
	fs.Parse(args)
	if *name == "" {
		*name = *model
	}
	var ex map[string]any
	if *extra != "" {
		if err := json.Unmarshal([]byte(*extra), &ex); err != nil {
			return err
		}
	}
	key := ""
	if *keyEnv != "" {
		key = os.Getenv(*keyEnv)
	}
	db, err := connect(ctx)
	if err != nil {
		return err
	}
	defer db.Close()

	rows, err := db.Query(ctx, `
		SELECT DISTINCT r.qid, q.text, r.id, c.text
		FROM runs r JOIN questions q USING (qid) JOIN chunks c ON c.id = r.id
		WHERE r.rank <= $1 AND NOT EXISTS (SELECT 1 FROM grades g WHERE g.qid = r.qid AND g.id = r.id AND g.judge = $2)
		ORDER BY r.qid, r.id`, *depth, *name)
	if err != nil {
		return err
	}
	type pair struct{ qid, q, id, text string }
	byQ := map[string][]pair{}
	var order []string
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.qid, &p.q, &p.id, &p.text); err != nil {
			return err
		}
		if _, ok := byQ[p.qid]; !ok {
			order = append(order, p.qid)
		}
		byQ[p.qid] = append(byQ[p.qid], p)
	}
	rows.Close()
	var jobs [][]pair
	total := 0
	for _, qid := range order {
		ps := byQ[qid]
		total += len(ps)
		for i := 0; i < len(ps); i += *per {
			jobs = append(jobs, ps[i:min(i+*per, len(ps))])
		}
	}
	slog.Info("to grade", "pairs", total, "requests", len(jobs))

	client := &http.Client{Timeout: 15 * time.Minute}
	ch := make(chan []pair)
	var done, failed atomic.Int64
	var wg sync.WaitGroup
	start := time.Now()
	for w := 0; w < *workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for b := range ch {
				var sb strings.Builder
				fmt.Fprintf(&sb, "Question: %s\n\n", b[0].q)
				for i, p := range b {
					fmt.Fprintf(&sb, "Passage %d:\n%s\n\n", i+1, p.text)
				}
				grades, err := chatGrades(ctx, client, *url, key, *model, ex, sb.String(), len(b))
				if err != nil {
					failed.Add(1)
					slog.Warn("judge", "qid", b[0].qid, "error", err)
					continue
				}
				for i, p := range b {
					if _, err := db.Exec(ctx, `INSERT INTO grades (qid, id, grade, judge) VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`, p.qid, p.id, grades[i], *name); err != nil {
						slog.Warn("store", "error", err)
					}
				}
				d := done.Add(int64(len(b)))
				if d%200 < int64(len(b)) {
					slog.Info("progress", "graded", d, "of", total, "per min", int(float64(d)/time.Since(start).Minutes()))
				}
			}
		}()
	}
	for _, j := range jobs {
		ch <- j
	}
	close(ch)
	wg.Wait()
	slog.Info("judged", "graded", done.Load(), "failed requests", failed.Load())
	if failed.Load() > 0 {
		return fmt.Errorf("%d requests failed; run again to retry them", failed.Load())
	}
	return nil
}

func chatGrades(ctx context.Context, client *http.Client, url, key, model string, extra map[string]any, user string, n int) ([]int, error) {
	body := map[string]any{
		"model":       model,
		"temperature": 0,
		"messages":    []map[string]string{{"role": "system", "content": judgePrompt}, {"role": "user", "content": user}},
	}
	for k, v := range extra {
		body[k] = v
	}
	b, _ := json.Marshal(body)
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(2<<attempt) * time.Second)
		}
		req, _ := http.NewRequestWithContext(ctx, "POST", strings.TrimSuffix(url, "/")+"/chat/completions", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		rb, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			lastErr = fmt.Errorf("%s: %s", resp.Status, truncate(string(rb), 300))
			continue
		}
		var out struct {
			Choices []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		}
		if err := json.Unmarshal(rb, &out); err != nil || len(out.Choices) == 0 {
			lastErr = fmt.Errorf("bad response: %s", truncate(string(rb), 300))
			continue
		}
		grades, err := parseGrades(out.Choices[0].Message.Content, n)
		if err != nil {
			lastErr = err
			continue
		}
		return grades, nil
	}
	return nil, lastErr
}

// parseGrades reads the judge's JSON, which may sit after a reasoning block.
func parseGrades(s string, n int) ([]int, error) {
	if i := strings.LastIndex(s, "</think>"); i >= 0 {
		s = s[i+len("</think>"):]
	}
	i, j := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if i < 0 || j < i {
		return nil, fmt.Errorf("no JSON in %q", truncate(s, 200))
	}
	var out struct {
		Grades []struct {
			N     int `json:"n"`
			Grade int `json:"grade"`
		} `json:"grades"`
	}
	if err := json.Unmarshal([]byte(s[i:j+1]), &out); err != nil {
		return nil, err
	}
	grades := make([]int, n)
	seen := make([]bool, n)
	for _, g := range out.Grades {
		if g.N < 1 || g.N > n || g.Grade < 0 || g.Grade > 2 {
			return nil, fmt.Errorf("bad grade %+v", g)
		}
		grades[g.N-1], seen[g.N-1] = g.Grade, true
	}
	for i, ok := range seen {
		if !ok {
			return nil, fmt.Errorf("no grade for passage %d", i+1)
		}
	}
	return grades, nil
}
