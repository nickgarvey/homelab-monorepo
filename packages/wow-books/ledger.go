package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Beancount does the accounting: bean-check validates the ledger (syntax,
// balancing, lot booking), and bean-query hands back every posting after
// booking, at its weight (units at cost), and every price. This file runs
// them and reads what they print. Amounts are kept as int64 units of 1e-8
// of the operating currency (gold), which every amount the ledger holds is
// exact in.

// e8PerUnit is 1e-8 units per unit of currency.
const e8PerUnit = 100_000_000

const postingsQuery = `SELECT id, date, entry.meta['time'] AS time, payee, narration, account,
  number(weight) AS amount, currency(weight) AS weight_currency, number AS units, currency AS commodity`

const pricesQuery = `SELECT date, currency, number(amount) AS price, currency(amount) AS quote FROM #prices`

// Tools are the Beancount commands.
type Tools struct {
	Check, Query string
}

// Txn is a transaction with its booked postings.
type Txn struct {
	ID        string
	Date      time.Time // the day, at midnight UTC (Beancount dates have no zone)
	Time      string
	Payee     string
	Narration string
	Postings  []Posting
}

// Posting is one leg: its weight in gold, and its units of a commodity.
type Posting struct {
	Account   string
	Amount    int64 // weight, 1e-8 gold
	Units     int64 // whole units of Commodity (items); 0 for gold
	Commodity string
}

// PricePoint is a commodity's price in gold on a day.
type PricePoint struct {
	Date  time.Time
	Price int64 // 1e-8 gold per unit
}

// Ledger is what the Beancount ledger holds.
type Ledger struct {
	Title     string
	Currency  string
	Generated time.Time
	Snapshot  time.Time
	Unvalued  string
	Txns      []Txn
	Prices    map[string][]PricePoint // by commodity, oldest first
	Names     map[string]string       // item names, by commodity
}

var (
	optionRe = regexp.MustCompile(`(?m)^option\s+"(title|operating_currency)"\s+"([^"]*)"`)
	nameRe   = regexp.MustCompile(`(?m)^\S+ commodity (\S+)\n  name: "([^"]*)"`)
	headerRe = regexp.MustCompile(`(?m)^;\s*(generated|snapshot|unvalued):\s*(.*)$`)
)

// loadLedger checks the ledger with bean-check and reads it with
// bean-query. A ledger bean-check finds any error in is refused.
func loadLedger(ctx context.Context, tools Tools, src []byte) (*Ledger, error) {
	// Beancount leaves a cache file beside the ledger, so both get a directory
	// of their own that goes away with them.
	dir, err := os.MkdirTemp("", "books-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "books.beancount")
	if err := os.WriteFile(path, src, 0o600); err != nil {
		return nil, err
	}
	if out, err := run(ctx, tools.Check, path); err != nil {
		return nil, fmt.Errorf("bean-check: %v: %s", err, firstLines(out, 5))
	}
	postings, err := run(ctx, tools.Query, "-q", "-f", "csv", path, postingsQuery)
	if err != nil {
		return nil, fmt.Errorf("bean-query postings: %v: %s", err, firstLines(postings, 5))
	}
	prices, err := run(ctx, tools.Query, "-q", "-f", "csv", path, pricesQuery)
	if err != nil {
		return nil, fmt.Errorf("bean-query prices: %v: %s", err, firstLines(prices, 5))
	}
	return parseLedger(src, postings, prices)
}

func run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	if err != nil {
		return append(errOut.Bytes(), out.Bytes()...), err
	}
	return out.Bytes(), nil
}

func firstLines(b []byte, n int) string {
	lines := strings.SplitN(strings.TrimSpace(string(b)), "\n", n+1)
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, " | ")
}

// parseLedger reads the ledger's header and bean-query's CSV.
func parseLedger(src, postingsCSV, pricesCSV []byte) (*Ledger, error) {
	l := &Ledger{Title: "Financial statements", Currency: "GOLD", Prices: map[string][]PricePoint{}, Names: map[string]string{}}
	for _, m := range nameRe.FindAllSubmatch(src, -1) {
		l.Names[string(m[1])] = string(m[2])
	}
	for _, m := range optionRe.FindAllSubmatch(src, -1) {
		switch string(m[1]) {
		case "title":
			l.Title = string(m[2])
		case "operating_currency":
			l.Currency = string(m[2])
		}
	}
	for _, m := range headerRe.FindAllSubmatch(src, -1) {
		v := strings.TrimSpace(string(m[2]))
		switch string(m[1]) {
		case "generated":
			l.Generated, _ = time.Parse(time.RFC3339, v)
		case "snapshot":
			l.Snapshot, _ = time.Parse(time.RFC3339, v)
		case "unvalued":
			l.Unvalued = v
		}
	}

	rows, err := readCSV(postingsCSV, "id", "date", "time", "payee", "narration", "account", "amount", "weight_currency", "units", "commodity")
	if err != nil {
		return nil, fmt.Errorf("postings: %w", err)
	}
	byID := map[string]int{}
	for _, r := range rows {
		if r["weight_currency"] != l.Currency {
			return nil, fmt.Errorf("posting to %s weighs %s, not %s", r["account"], r["weight_currency"], l.Currency)
		}
		amt, err := parseE8(r["amount"])
		if err != nil {
			return nil, fmt.Errorf("posting to %s: amount: %w", r["account"], err)
		}
		p := Posting{Account: r["account"], Amount: amt, Commodity: r["commodity"]}
		if p.Commodity != l.Currency {
			u, err := parseE8(r["units"])
			if err != nil || u%e8PerUnit != 0 {
				return nil, fmt.Errorf("posting to %s: units %q are not whole", r["account"], r["units"])
			}
			p.Units = u / e8PerUnit
		}
		i, ok := byID[r["id"]]
		if !ok {
			d, err := time.Parse("2006-01-02", r["date"])
			if err != nil {
				return nil, fmt.Errorf("date %q: %w", r["date"], err)
			}
			l.Txns = append(l.Txns, Txn{ID: r["id"], Date: d, Time: r["time"], Payee: r["payee"], Narration: r["narration"]})
			i = len(l.Txns) - 1
			byID[r["id"]] = i
		}
		l.Txns[i].Postings = append(l.Txns[i].Postings, p)
	}
	if len(l.Txns) == 0 {
		return nil, fmt.Errorf("the ledger has no transactions")
	}
	sort.SliceStable(l.Txns, func(i, j int) bool {
		if !l.Txns[i].Date.Equal(l.Txns[j].Date) {
			return l.Txns[i].Date.Before(l.Txns[j].Date)
		}
		return l.Txns[i].Time < l.Txns[j].Time
	})

	prices, err := readCSV(pricesCSV, "date", "currency", "price", "quote")
	if err != nil {
		return nil, fmt.Errorf("prices: %w", err)
	}
	for _, r := range prices {
		if r["quote"] != l.Currency {
			continue
		}
		d, err := time.Parse("2006-01-02", r["date"])
		if err != nil {
			return nil, fmt.Errorf("price date %q: %w", r["date"], err)
		}
		v, err := parseE8(r["price"])
		if err != nil {
			return nil, fmt.Errorf("price of %s: %w", r["currency"], err)
		}
		l.Prices[r["currency"]] = append(l.Prices[r["currency"]], PricePoint{d, v})
	}
	for _, ps := range l.Prices {
		sort.Slice(ps, func(i, j int) bool { return ps[i].Date.Before(ps[j].Date) })
	}
	return l, nil
}

// readCSV reads CSV with a header, checking it has the columns wanted;
// fields are trimmed (bean-query pads numbers).
func readCSV(b []byte, want ...string) ([]map[string]string, error) {
	recs, err := csv.NewReader(bytes.NewReader(b)).ReadAll()
	if err != nil {
		return nil, err
	}
	if len(recs) == 0 {
		return nil, fmt.Errorf("no header")
	}
	idx := map[string]int{}
	for i, h := range recs[0] {
		idx[strings.TrimSpace(h)] = i
	}
	for _, w := range want {
		if _, ok := idx[w]; !ok {
			return nil, fmt.Errorf("no column %q in %v", w, recs[0])
		}
	}
	var out []map[string]string
	for _, rec := range recs[1:] {
		m := make(map[string]string, len(want))
		for _, w := range want {
			if i := idx[w]; i < len(rec) {
				m[w] = strings.TrimSpace(rec[i])
			}
		}
		out = append(out, m)
	}
	return out, nil
}

// parseE8 parses a decimal ("164.8547", "-8E-8") into exact 1e-8 units.
func parseE8(s string) (int64, error) {
	r, ok := new(big.Rat).SetString(strings.TrimSpace(s))
	if !ok {
		return 0, fmt.Errorf("not a number: %q", s)
	}
	r.Mul(r, big.NewRat(e8PerUnit, 1))
	if !r.IsInt() {
		return 0, fmt.Errorf("%q has more than 8 decimals", s)
	}
	if !r.Num().IsInt64() {
		return 0, fmt.Errorf("%q is too large", s)
	}
	return r.Num().Int64(), nil
}

// priceOn is the commodity's latest price on or before the day, as
// Beancount prices it.
func (l *Ledger) priceOn(commodity string, day time.Time) (int64, bool) {
	ps := l.Prices[commodity]
	i := sort.Search(len(ps), func(i int) bool { return ps[i].Date.After(day) })
	if i == 0 {
		return 0, false
	}
	return ps[i-1].Price, true
}
