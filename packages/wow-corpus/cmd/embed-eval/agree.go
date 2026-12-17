package main

import (
	"context"
	"flag"
	"fmt"
)

// cmdAgree compares two judges on the pairs both graded: the confusion
// matrix and Cohen's kappa, plain and quadratic-weighted.
func cmdAgree(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("agree", flag.ExitOnError)
	a := fs.String("a", "qwen4-35b", "first judge")
	b := fs.String("b", "claude-opus-5-5", "second judge")
	fs.Parse(args)
	db, err := connect(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	rows, err := db.Query(ctx, `SELECT x.grade, y.grade FROM grades x JOIN grades y USING (qid, id) WHERE x.judge = $1 AND y.judge = $2`, *a, *b)
	if err != nil {
		return err
	}
	var m [3][3]float64
	n := 0.0
	for rows.Next() {
		var x, y int
		if err := rows.Scan(&x, &y); err != nil {
			return err
		}
		m[x][y]++
		n++
	}
	rows.Close()
	if n == 0 {
		return fmt.Errorf("no pairs graded by both")
	}
	fmt.Printf("%.0f pairs graded by both; rows %s, columns %s\n", n, *a, *b)
	fmt.Println("      0      1      2")
	for i := 0; i < 3; i++ {
		fmt.Printf("%d %6.0f %6.0f %6.0f\n", i, m[i][0], m[i][1], m[i][2])
	}
	kappa := func(w func(i, j int) float64) float64 {
		var ra, cb [3]float64
		for i := 0; i < 3; i++ {
			for j := 0; j < 3; j++ {
				ra[i] += m[i][j]
				cb[j] += m[i][j]
			}
		}
		po, pe := 0.0, 0.0
		for i := 0; i < 3; i++ {
			for j := 0; j < 3; j++ {
				po += w(i, j) * m[i][j] / n
				pe += w(i, j) * ra[i] * cb[j] / (n * n)
			}
		}
		return (po - pe) / (1 - pe)
	}
	exact := kappa(func(i, j int) float64 {
		if i == j {
			return 1
		}
		return 0
	})
	quad := kappa(func(i, j int) float64 { d := float64(i - j); return 1 - d*d/4 })
	fmt.Printf("exact agreement %.1f%%, kappa %.3f, quadratic-weighted kappa %.3f\n", 100*(m[0][0]+m[1][1]+m[2][2])/n, exact, quad)
	return nil
}
