package main

import (
	"context"
	"flag"
	"fmt"
	"hash/fnv"
	"log/slog"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/jackc/pgx/v5/pgxpool"
)

// gradesSchema is the structured output the Claude judge must return.
var gradesSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"grades": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"n":     map[string]any{"type": "integer"},
					"grade": map[string]any{"type": "integer", "enum": []int{0, 1, 2}},
				},
				"required":             []string{"n", "grade"},
				"additionalProperties": false,
			},
		},
	},
	"required":             []string{"grades"},
	"additionalProperties": false,
}

// poolItem is one question with its pooled, ungraded passages in the order
// the judge sees them.
type poolItem struct {
	qid, question string
	ids, texts    []string
}

// ungradedPool gathers, per question, the union of every run's top depth
// chunks that judge has not graded, shuffled by a seed taken from the qid.
func ungradedPool(ctx context.Context, db *pgxpool.Pool, judge string, depth, limit int) ([]poolItem, error) {
	rows, err := db.Query(ctx, `
		SELECT DISTINCT r.qid, q.text, r.id, c.text
		FROM runs r JOIN questions q USING (qid) JOIN chunks c ON c.id = r.id
		WHERE r.rank <= $1 AND NOT EXISTS (SELECT 1 FROM grades g WHERE g.qid = r.qid AND g.id = r.id AND g.judge = $2)
		ORDER BY r.qid, r.id`, depth, judge)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []poolItem
	for rows.Next() {
		var qid, q, id, text string
		if err := rows.Scan(&qid, &q, &id, &text); err != nil {
			return nil, err
		}
		if len(items) == 0 || items[len(items)-1].qid != qid {
			if limit > 0 && len(items) == limit {
				break
			}
			items = append(items, poolItem{qid: qid, question: q})
		}
		it := &items[len(items)-1]
		it.ids = append(it.ids, id)
		it.texts = append(it.texts, text)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range items {
		h := fnv.New64a()
		h.Write([]byte(items[i].qid))
		r := rand.New(rand.NewPCG(h.Sum64(), 7))
		it := &items[i]
		r.Shuffle(len(it.ids), func(a, b int) {
			it.ids[a], it.ids[b] = it.ids[b], it.ids[a]
			it.texts[a], it.texts[b] = it.texts[b], it.texts[a]
		})
	}
	return items, nil
}

func (it poolItem) prompt() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Question: %s\n\nThere are %d passages. Grade every one of them.\n\n", it.question, len(it.ids))
	for i, t := range it.texts {
		fmt.Fprintf(&sb, "<passage n=\"%d\">\n%s\n</passage>\n\n", i+1, t)
	}
	return sb.String()
}

// cmdJudgeClaude grades the pool with Claude, one request per question:
// -direct sends them now (for a dry run), -submit sends them as a Message
// Batch, -collect reads a batch's results. ANTHROPIC_API_KEY must be set.
func cmdJudgeClaude(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("judge-claude", flag.ExitOnError)
	model := fs.String("model", "claude-opus-5-5", "Claude model")
	judge := fs.String("judge", "", "name recorded with the grades (default: the model)")
	effort := fs.String("effort", "high", "low, medium, high, xhigh or max")
	depth := fs.Int("depth", 20, "pool each run's top N")
	limit := fs.Int("limit", 0, "only this many questions (0: all)")
	direct := fs.Bool("direct", false, "send the requests one by one now")
	submit := fs.Bool("submit", false, "send the requests as a Message Batch")
	collect := fs.String("collect", "", "read the results of this batch id")
	fs.Parse(args)
	if *judge == "" {
		*judge = *model
	}
	db, err := connect(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Exec(ctx, `CREATE TABLE IF NOT EXISTS judge_items (
		batch text NOT NULL, qid text NOT NULL, n int NOT NULL, id text NOT NULL, judge text NOT NULL,
		PRIMARY KEY (batch, qid, n))`); err != nil {
		return err
	}
	client := anthropic.NewClient()

	if *collect != "" {
		return collectBatch(ctx, db, client, *collect)
	}
	items, err := ungradedPool(ctx, db, *judge, *depth, *limit)
	if err != nil {
		return err
	}
	pairs := 0
	for _, it := range items {
		pairs += len(it.ids)
	}
	slog.Info("to grade", "questions", len(items), "pairs", pairs)
	if len(items) == 0 {
		return nil
	}
	params := func(it poolItem) anthropic.MessageBatchNewParamsRequestParams {
		return anthropic.MessageBatchNewParamsRequestParams{
			Model:     *model,
			MaxTokens: 32000,
			System:    []anthropic.TextBlockParam{{Text: judgePromptClaude}},
			Messages:  []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock(it.prompt()))},
			OutputConfig: anthropic.OutputConfigParam{
				Effort: anthropic.OutputConfigEffort(*effort),
				Format: anthropic.JSONOutputFormatParam{Schema: gradesSchema},
			},
		}
	}

	switch {
	case *direct:
		var in, out int64
		for _, it := range items {
			p := params(it)
			start := time.Now()
			msg, err := client.Messages.New(ctx, anthropic.MessageNewParams{
				Model: p.Model, MaxTokens: 16000, System: p.System, Messages: p.Messages, OutputConfig: p.OutputConfig,
			})
			if err != nil {
				return fmt.Errorf("%s: %w", it.qid, err)
			}
			in += msg.Usage.InputTokens
			out += msg.Usage.OutputTokens
			n, err := storeMessage(ctx, db, *judge, it.qid, it.ids, msg)
			slog.Info("graded", "qid", it.qid, "passages", len(it.ids), "stored", n, "input", msg.Usage.InputTokens,
				"output", msg.Usage.OutputTokens, "seconds", int(time.Since(start).Seconds()), "error", err)
		}
		slog.Info("direct total", "input tokens", in, "output tokens", out)
		return nil
	case *submit:
		var reqs []anthropic.MessageBatchNewParamsRequest
		for _, it := range items {
			reqs = append(reqs, anthropic.MessageBatchNewParamsRequest{CustomID: it.qid, Params: params(it)})
		}
		batch, err := client.Messages.Batches.New(ctx, anthropic.MessageBatchNewParams{Requests: reqs})
		if err != nil {
			return err
		}
		for _, it := range items {
			for i, id := range it.ids {
				if _, err := db.Exec(ctx, `INSERT INTO judge_items (batch, qid, n, id, judge) VALUES ($1, $2, $3, $4, $5)`,
					batch.ID, it.qid, i+1, id, *judge); err != nil {
					return err
				}
			}
		}
		fmt.Println(batch.ID)
		slog.Info("submitted", "batch", batch.ID, "requests", len(reqs))
		return nil
	}
	return fmt.Errorf("give -direct, -submit or -collect <batch>")
}

const judgePromptClaude = `You grade search results for a question about World of Warcraft: Forever, a 2026 game built on Classic-era content with its own changes. The passages are posts from the official WoW Forever forum (a passage holds several consecutive posts of one topic, each headed by its post number) or Warcraft Tavern articles.

Grade each passage for the question:
2 = it answers the question, or gives the specific information the question asks for.
1 = it is about what the question asks and gives some useful information, but not the answer.
0 = it does not help answer the question (another topic, or only mentions the same words).

Judge only what the passage says; do not use your own knowledge of the game. A passage that states something wrong about WoW Forever but is on point still counts as giving information, as a reader would weigh it. Return one grade for every passage, by its number.`

// storeMessage parses one judge reply and stores its grades.
func storeMessage(ctx context.Context, db *pgxpool.Pool, judge, qid string, ids []string, msg *anthropic.Message) (int, error) {
	switch msg.StopReason {
	case anthropic.StopReasonRefusal:
		return 0, fmt.Errorf("refused: %s", msg.StopDetails.Category)
	case anthropic.StopReasonMaxTokens:
		return 0, fmt.Errorf("hit max_tokens")
	}
	var text string
	for _, b := range msg.Content {
		if t, ok := b.AsAny().(anthropic.TextBlock); ok {
			text += t.Text
		}
	}
	grades, err := parseGrades(text, len(ids))
	if err != nil {
		return 0, err
	}
	for i, id := range ids {
		if _, err := db.Exec(ctx, `INSERT INTO grades (qid, id, grade, judge) VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`, qid, id, grades[i], judge); err != nil {
			return i, err
		}
	}
	return len(ids), nil
}

func collectBatch(ctx context.Context, db *pgxpool.Pool, client anthropic.Client, id string) error {
	for {
		b, err := client.Messages.Batches.Get(ctx, id, anthropic.MessageBatchGetParams{})
		if err != nil {
			return err
		}
		if b.ProcessingStatus == anthropic.MessageBatchProcessingStatusEnded {
			break
		}
		slog.Info("batch", "processing", b.RequestCounts.Processing, "succeeded", b.RequestCounts.Succeeded, "errored", b.RequestCounts.Errored)
		time.Sleep(60 * time.Second)
	}
	type item struct {
		judge string
		ids   []string
	}
	byQ := map[string]*item{}
	rows, err := db.Query(ctx, `SELECT qid, id, judge FROM judge_items WHERE batch = $1 ORDER BY qid, n`, id)
	if err != nil {
		return err
	}
	for rows.Next() {
		var qid, cid, judge string
		if err := rows.Scan(&qid, &cid, &judge); err != nil {
			return err
		}
		if byQ[qid] == nil {
			byQ[qid] = &item{judge: judge}
		}
		byQ[qid].ids = append(byQ[qid].ids, cid)
	}
	rows.Close()
	var in, out int64
	stored, failed := 0, 0
	stream := client.Messages.Batches.ResultsStreaming(ctx, id, anthropic.MessageBatchResultsParams{})
	defer stream.Close()
	for stream.Next() {
		res := stream.Current()
		it := byQ[res.CustomID]
		if it == nil {
			slog.Warn("unknown custom id", "id", res.CustomID)
			continue
		}
		switch r := res.Result.AsAny().(type) {
		case anthropic.MessageBatchSucceededResult:
			in += r.Message.Usage.InputTokens
			out += r.Message.Usage.OutputTokens
			n, err := storeMessage(ctx, db, it.judge, res.CustomID, it.ids, &r.Message)
			stored += n
			if err != nil {
				failed++
				slog.Warn("judge reply", "qid", res.CustomID, "error", err)
			}
		case anthropic.MessageBatchErroredResult:
			failed++
			slog.Warn("errored", "qid", res.CustomID, "type", r.Error.Error.Type, "message", r.Error.Error.Message)
		default:
			failed++
			slog.Warn("not succeeded", "qid", res.CustomID, "type", res.Result.Type)
		}
	}
	if err := stream.Err(); err != nil {
		return err
	}
	slog.Info("collected", "grades", stored, "failed questions", failed, "input tokens", in, "output tokens", out)
	if failed > 0 {
		return fmt.Errorf("%d questions failed; run -submit again to resend them", failed)
	}
	return nil
}
