package main

import (
	"context"
	"flag"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"slices"
	"sort"
	"text/tabwriter"
)

// cmdScore prints each run's scores against the judge's grades, alone and
// fused with the fts run by reciprocal rank fusion.
func cmdScore(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("score", flag.ExitOnError)
	judge := fs.String("judge", "", "whose grades (default: the only judge)")
	kinds := fs.Bool("kinds", true, "also score each kind of question")
	fs.Parse(args)
	db, err := connect(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	if *judge == "" {
		if err := db.QueryRow(ctx, `SELECT min(judge) FROM grades`).Scan(judge); err != nil {
			return err
		}
	}
	qs, err := loadQuestions(ctx, db)
	if err != nil {
		return err
	}
	grades := map[string]map[string]int{}
	rows, err := db.Query(ctx, `SELECT qid, id, grade FROM grades WHERE judge = $1`, *judge)
	if err != nil {
		return err
	}
	for rows.Next() {
		var qid, id string
		var g int
		rows.Scan(&qid, &id, &g)
		if grades[qid] == nil {
			grades[qid] = map[string]int{}
		}
		grades[qid][id] = g
	}
	rows.Close()
	runs := map[string]map[string][]string{}
	rows, err = db.Query(ctx, `SELECT run, qid, id FROM runs ORDER BY run, qid, rank`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var run, qid, id string
		rows.Scan(&run, &qid, &id)
		if runs[run] == nil {
			runs[run] = map[string][]string{}
		}
		runs[run][qid] = append(runs[run][qid], id)
	}
	rows.Close()
	var names []string
	for r := range runs {
		names = append(names, r)
	}
	sort.Strings(names)
	if fts, ok := runs["fts"]; ok {
		for _, r := range names {
			if r == "fts" {
				continue
			}
			fused := map[string][]string{}
			for qid, ids := range runs[r] {
				fused[qid] = rrf(ids, fts[qid], 20)
			}
			runs[r+"+fts"] = fused
		}
	}
	names = names[:0]
	for r := range runs {
		names = append(names, r)
	}

	groups := []struct {
		label string
		qs    []question
	}{{"all", qs}}
	if *kinds {
		byKind := map[string][]question{}
		for _, q := range qs {
			byKind[q.kind] = append(byKind[q.kind], q)
		}
		for _, k := range []string{"user", "forum", "change"} {
			if len(byKind[k]) > 0 {
				groups = append(groups, struct {
					label string
					qs    []question
				}{k, byKind[k]})
			}
		}
	}
	for _, g := range groups {
		type row struct {
			run          string
			ndcg, lo, hi float64
			recall, mrr  float64
		}
		var out []row
		for _, r := range names {
			var nd, rc, rr []float64
			for _, q := range g.qs {
				n, rec, m := metrics(runs[r][q.qid], grades[q.qid])
				nd, rc, rr = append(nd, n), append(rc, rec), append(rr, m)
			}
			lo, hi := bootstrap(nd)
			out = append(out, row{r, mean(nd), lo, hi, mean(rc), mean(rr)})
		}
		slices.SortFunc(out, func(a, b row) int {
			if a.ndcg > b.ndcg {
				return -1
			}
			if a.ndcg < b.ndcg {
				return 1
			}
			return 0
		})
		fmt.Printf("\n%s questions (%d), judge %s\n", g.label, len(g.qs), *judge)
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', tabwriter.AlignRight)
		fmt.Fprintln(tw, "run\tnDCG@10\t95% CI\tRecall@20\tMRR\t")
		for _, o := range out {
			fmt.Fprintf(tw, "%s\t%.3f\t%.3f–%.3f\t%.3f\t%.3f\t\n", o.run, o.ndcg, o.lo, o.hi, o.recall, o.mrr)
		}
		tw.Flush()
	}
	return nil
}

// metrics: nDCG@10 with gain 2^g-1 against the ideal order of every graded
// chunk, Recall@20 of the chunks graded 1 or 2, and the reciprocal rank of
// the first such chunk.
func metrics(ids []string, g map[string]int) (ndcg, recall, mrr float64) {
	var all []int
	rel := 0
	for _, x := range g {
		all = append(all, x)
		if x > 0 {
			rel++
		}
	}
	sort.Sort(sort.Reverse(sort.IntSlice(all)))
	dcg := func(gs []int) float64 {
		s := 0.0
		for i, x := range gs {
			if i >= 10 {
				break
			}
			s += (math.Pow(2, float64(x)) - 1) / math.Log2(float64(i+2))
		}
		return s
	}
	var got []int
	found := 0
	for i, id := range ids {
		x := g[id]
		got = append(got, x)
		if x > 0 && i < 20 {
			found++
			if mrr == 0 {
				mrr = 1 / float64(i+1)
			}
		}
	}
	if ideal := dcg(all); ideal > 0 {
		ndcg = dcg(got) / ideal
	}
	if rel > 0 {
		recall = float64(found) / float64(rel)
	}
	return
}

// rrf fuses two rankings by reciprocal rank (k = 60).
func rrf(a, b []string, n int) []string {
	score := map[string]float64{}
	for i, id := range a {
		score[id] += 1 / float64(60+i+1)
	}
	for i, id := range b {
		score[id] += 1 / float64(60+i+1)
	}
	var ids []string
	for id := range score {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if score[ids[i]] != score[ids[j]] {
			return score[ids[i]] > score[ids[j]]
		}
		return ids[i] < ids[j]
	})
	if len(ids) > n {
		ids = ids[:n]
	}
	return ids
}

func mean(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := 0.0
	for _, x := range xs {
		s += x
	}
	return s / float64(len(xs))
}

// bootstrap gives a 95% interval for the mean by resampling questions.
func bootstrap(xs []float64) (lo, hi float64) {
	if len(xs) == 0 {
		return 0, 0
	}
	r := rand.New(rand.NewPCG(1, 2))
	means := make([]float64, 2000)
	for i := range means {
		s := 0.0
		for range xs {
			s += xs[r.IntN(len(xs))]
		}
		means[i] = s / float64(len(xs))
	}
	sort.Float64s(means)
	return means[50], means[1949]
}
