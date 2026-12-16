package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// testLedger is a small ledger in the shape wow-trade writes: opening
// gold, a buy of 3 ore, a post, a sale of 2 with its cut and a deposit
// partly refunded, 1 ore and 2g mailed to the owner, a flight, and stock
// mailed in by the owner, over two weeks.
const testLedger = `; Bankalt Gur's books, written by wow-trade books from journalator ledger --events.
; generated: 2026-12-13T09:10:18-08:00
; snapshot: 2026-12-13T07:31:25-08:00

option "title" "Bankalt Gur"
option "operating_currency" "GOLD"

2026-12-03 commodity GOLD
2026-12-03 open Assets:Bankalt:Gold GOLD
2026-12-03 open Assets:Bankalt:Inventory
2026-12-03 open Assets:Bankalt:Deposits GOLD
2026-12-03 open Income:AH:Sales GOLD
2026-12-03 open Expenses:AH:Cut GOLD
2026-12-03 open Expenses:COGS GOLD
2026-12-03 open Expenses:Rounding GOLD
2026-12-03 open Expenses:Deposits:NotRefunded GOLD
2026-12-03 open Expenses:Travel GOLD
2026-12-03 open Equity:Opening-Balances GOLD
2026-12-03 open Equity:Owner:Contributions GOLD
2026-12-03 open Equity:Owner:Draws GOLD
2026-12-03 commodity I100
2026-12-03 commodity I200
  name: "Gem"

2026-12-03 * "Opening" "Gold before the first event"
  time: "08:00:00"
  Assets:Bankalt:Gold  10.00 GOLD
  Equity:Opening-Balances  -10.00 GOLD

2026-12-03 * "buy" "Ore x3"
  time: "09:00:00"
  Assets:Bankalt:Inventory  3 I100 {0.03333333 GOLD, "lot-0"}
  Expenses:Rounding  0.00000001 GOLD
  Assets:Bankalt:Gold  -0.10 GOLD

2026-12-03 * "post" "Ore x3"
  time: "09:05:00"
  Assets:Bankalt:Gold  -0.003 GOLD
  Assets:Bankalt:Deposits  0.003 GOLD

2026-12-08 * "sale" "Ore x2"
  time: "10:00:00"
  Assets:Bankalt:Inventory  -2 I100 {"lot-0"}
  Expenses:COGS  0.06666666 GOLD
  Assets:Bankalt:Gold  0.087 GOLD
  Income:AH:Sales  -0.09 GOLD
  Expenses:AH:Cut  0.0045 GOLD
  Assets:Bankalt:Deposits  -0.002 GOLD
  Expenses:Deposits:NotRefunded  0.0005 GOLD

2026-12-08 * "mail out" "1 items"
  time: "11:00:00"
  Assets:Bankalt:Inventory  -1 I100 {"lot-0"}
  Assets:Bankalt:Gold  -2.00 GOLD
  Equity:Owner:Draws  2.03333333 GOLD

2026-12-09 * "taxi" ""
  time: "12:00:00"
  Assets:Bankalt:Gold  -0.063 GOLD
  Expenses:Travel  0.063 GOLD

2026-12-09 * "mail in" ""
  time: "13:00:00"
  Assets:Bankalt:Inventory  4 I200 {0.05 GOLD, "lot-1"}
  Equity:Owner:Contributions  -0.20 GOLD

2026-12-03 price I100 0.04 GOLD
2026-12-09 price I200 0.06 GOLD
`

func beanTools(t *testing.T) Tools {
	t.Helper()
	tools := Tools{"bean-check", "bean-query"}
	for _, c := range []string{tools.Check, tools.Query} {
		if _, err := exec.LookPath(c); err != nil {
			t.Skipf("%s not on PATH", c)
		}
	}
	return tools
}

func loadTestBooks(t *testing.T) *Books {
	t.Helper()
	l, err := loadLedger(context.Background(), beanTools(t), []byte(testLedger))
	if err != nil {
		t.Fatal(err)
	}
	b, err := newBooks(l)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func day(s string) time.Time {
	d, err := time.Parse(dateLayout, s)
	if err != nil {
		panic(err)
	}
	return d
}

const g = e8PerUnit // one gold

func TestStatements(t *testing.T) {
	b := loadTestBooks(t)
	if b.Title != "Bankalt Gur" || b.Generated.IsZero() || b.Snapshot.IsZero() {
		t.Errorf("header: %q %v %v", b.Title, b.Generated, b.Snapshot)
	}
	if len(b.Txns) != 7 {
		t.Fatalf("%d transactions, want 7", len(b.Txns))
	}
	ps, truncated := b.Periods(Weekly, time.Monday, day("2026-12-03"), day("2026-12-13"), day("2026-12-13"))
	if truncated || len(ps) != 2 {
		t.Fatalf("%d periods (truncated %v), want 2", len(ps), truncated)
	}
	this, last := ps[0], ps[1] // the latest first
	if this.Label != "Dec 7–13" || last.Label != "Nov 30–Dec 6" {
		t.Errorf("labels %q %q", this.Label, last.Label)
	}
	// Week of Dec 7: sold 2 ore for 0.09, cut 0.0045, cost 0.06666666,
	// 0.0005 of deposit not refunded, a 0.063 flight.
	want := map[Line]int64{
		Sales: 9_000_000, Cut: -450_000, COGS: -6_666_666, DepUnrefund: -50_000, Travel: -6_300_000,
		CashSales: 8_700_000, CashDrawn: -2 * g, CashTravel: -6_300_000,
	}
	for l, v := range want {
		if got := this.Flow[l]; got != v {
			t.Errorf("week of Dec 7: %s = %d, want %d", l, got, v)
		}
	}
	// Rounding of the buy counts as cost of goods sold.
	if got := last.Flow[COGS]; got != -1 {
		t.Errorf("week of Nov 30: COGS = %d, want -1", got)
	}
	// Balance sheet at the end: 10 - 0.1 - 0.003 + 0.087 - 2 - 0.063 gold;
	// 4 gems at 0.05; 0.001 of deposit live.
	c := this.Close
	if c[Gold] != 7_921_000_00 || c[Inventory] != 20_000_000 || c[Deposits] != 100_000 {
		t.Errorf("closing gold %d, inventory %d, deposits %d", c[Gold], c[Inventory], c[Deposits])
	}
	if c.assets() != c.equity() {
		t.Errorf("assets %d, equity %d", c.assets(), c.equity())
	}
	// Market: 4 gems at 0.06.
	if this.Market != 24_000_000 || this.MarketCost {
		t.Errorf("market = %d (at cost %v)", this.Market, this.MarketCost)
	}
	for _, p := range ps {
		// The direct and indirect cash flows agree.
		direct := cashOps(p)
		indirect := netIncome(p) - ((p.Close[Inventory] - p.Open[Inventory]) - p.Flow[OwnerStock]) -
			(p.Close[Deposits] - p.Open[Deposits])
		if direct != indirect {
			t.Errorf("%s: operating cash %d direct, %d indirect", p.Label, direct, indirect)
		}
		if p.Close[Gold]-p.Open[Gold] != cashOps(p)+cashFin(p) {
			t.Errorf("%s: change in gold does not match the cash flows", p.Label)
		}
	}

	d := b.Detail(Sales, day("2026-12-07"), day("2026-12-13"))
	if len(d) != 1 || d[0].Amount != 9_000_000 || d[0].Narration != "Ore x2" {
		t.Errorf("detail = %+v", d)
	}
}

func TestBadLedgerRefused(t *testing.T) {
	tools := beanTools(t)
	bad := strings.Replace(testLedger, "Assets:Bankalt:Gold  -0.10 GOLD", "Assets:Bankalt:Gold  -0.20 GOLD", 1)
	if _, err := loadLedger(context.Background(), tools, []byte(bad)); err == nil || !strings.Contains(err.Error(), "bean-check") {
		t.Errorf("unbalanced ledger: err = %v", err)
	}
}

func TestServer(t *testing.T) {
	tools := beanTools(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "books.beancount")
	if err := os.WriteFile(path, []byte(testLedger), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := newServer(fileSource(path), tools, time.UTC, func() time.Time { return day("2026-12-13").Add(12 * time.Hour) })
	if err != nil {
		t.Fatal(err)
	}
	s.refresh(context.Background())
	ts := httptest.NewServer(s.routes())
	defer ts.Close()
	get := func(path string) (int, string) {
		res, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	code, body := get("/?interval=week")
	if code != 200 {
		t.Fatalf("statements: %d %s", code, body)
	}
	for _, s := range []string{"Bankalt Gur", "Income Statement", "Balance Sheet", "Statement of Cash Flows",
		"Dec 7–13", "Net income", "0.09", "(0.07)", "7.92", "Total liabilities and owner&#39;s equity",
		`href="detail?from=2026-12-07&amp;line=sales&amp;to=2026-12-13"`} {
		if !strings.Contains(body, s) {
			t.Errorf("statements page lacks %q", s)
		}
	}
	if code, body := get("/detail?line=sales&from=2026-12-07&to=2026-12-13"); code != 200 || !strings.Contains(body, "Ore x2") {
		t.Errorf("detail: %d", code)
	}
	// The owner's lines split each amount into gold and items.
	if code, body := get("/detail?line=drawn&from=2026-12-07&to=2026-12-13"); code != 200 ||
		!strings.Contains(body, "Items, at cost") || !strings.Contains(body, "<td>0.03</td><td>–</td>") || !strings.Contains(body, "Gold mailed out") {
		t.Errorf("draws detail: %d %s", code, body)
	}
	// Items mailed in are named, with the price each was valued at and no gold.
	_, contrib := get("/detail?line=contributed&from=2026-12-07&to=2026-12-13")
	for _, s := range []string{"Item mailed in", "Gem", "<td>4</td><td>0.0500</td>", "<td>0.20</td><td>–</td>", "Priced at, each", "no gold was paid"} {
		if !strings.Contains(contrib, s) {
			t.Errorf("contributions detail lacks %q", s)
		}
	}
	if code, body := get("/detail?line=sales&from=2026-12-07&to=2026-12-13"); code != 200 || strings.Contains(body, "Items, at cost") {
		t.Errorf("sales detail has the split columns: %d", code)
	}
	if code, _ := get("/detail?line=nope&from=2026-12-07&to=2026-12-13"); code != 400 {
		t.Errorf("bad detail: %d", code)
	}
	if code, _ := get("/readyz"); code != 200 {
		t.Errorf("readyz: %d", code)
	}

	// A bad ledger keeps the last good books and says so.
	bad := strings.Replace(testLedger, "-0.10 GOLD", "-0.20 GOLD", 1)
	if err := os.WriteFile(path, []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	os.Chtimes(path, time.Now().Add(time.Minute), time.Now().Add(time.Minute))
	post := func(path string) (int, string) {
		res, err := http.Post(ts.URL+path, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if code, body := post("/refresh"); code != 500 || !strings.Contains(body, "bean-check") {
		t.Errorf("refresh with a bad ledger: %d %s", code, body)
	}
	code, body = get("/")
	if code != 200 || !strings.Contains(body, "could not be loaded") || !strings.Contains(body, "Net income") {
		t.Errorf("after a bad ledger: %d, notice %v", code, strings.Contains(body, "could not be loaded"))
	}

	// POST /refresh picks up a fixed ledger at once.
	if err := os.WriteFile(path, []byte(testLedger), 0o644); err != nil {
		t.Fatal(err)
	}
	os.Chtimes(path, time.Now().Add(2*time.Minute), time.Now().Add(2*time.Minute))
	if code, body := post("/refresh"); code != 200 || !strings.Contains(body, "loaded the ledger") {
		t.Errorf("refresh: %d %s", code, body)
	}
	if _, body := get("/"); strings.Contains(body, "could not be loaded") {
		t.Errorf("refresh did not load the fixed ledger")
	}
	if code, _ := get("/refresh"); code != 405 {
		t.Errorf("GET /refresh: %d", code)
	}
}

func TestAmount(t *testing.T) {
	for v, want := range map[int64]string{0: "–", 1: "0.00", 12_345_000_000: "123.45", -123_456_789_000_00: "(123,456.79)", 5 * 1e5: "0.01"} {
		if got := amount(v); got != want {
			t.Errorf("amount(%d) = %q, want %q", v, got, want)
		}
	}
}

func TestParseE8(t *testing.T) {
	for s, want := range map[string]int64{"164.8547": 16_485_470_000, "-8E-8": -8, " 20 ": 2_000_000_000, "0.00000001": 1} {
		if got, err := parseE8(s); err != nil || got != want {
			t.Errorf("parseE8(%q) = %d, %v; want %d", s, got, err, want)
		}
	}
	if _, err := parseE8("0.000000001"); err == nil {
		t.Error("9 decimals accepted")
	}
}

func TestSettings(t *testing.T) {
	first, last, today := day("2026-11-29"), day("2026-12-13"), day("2026-12-13")
	s := parseSettings(map[string][]string{"interval": {"day"}, "range": {"7d"}}, first, last, today)
	if s.Interval != Daily || !s.From.Equal(day("2026-12-07")) || !s.To.Equal(today) || s.Range != "7d" || s.WeekStart != time.Monday {
		t.Errorf("7d: %+v", s)
	}
	s = parseSettings(map[string][]string{"range": {"custom"}, "from": {"2020-01-01"}, "to": {"2026-12-05"},
		"week_start": {"sun"}, "order": {"oldest"}}, first, last, today)
	if s.Interval != Weekly || !s.From.Equal(first) || !s.To.Equal(day("2026-12-05")) || s.Range != "custom" ||
		s.WeekStart != time.Sunday || !s.Oldest {
		t.Errorf("custom: %+v", s)
	}
	// A preset ignores the dates the form also sends.
	s = parseSettings(map[string][]string{"range": {"month"}, "from": {"2026-11-30"}}, first, last, today)
	if !s.From.Equal(day("2026-12-01")) || s.Range != "month" {
		t.Errorf("month: %+v", s)
	}
}

func TestWeekStart(t *testing.T) {
	// Sun Dec 13 2026: its week starts Mon Dec 7, or Sun Dec 13, or Sat Dec 12.
	for ws, want := range map[time.Weekday]string{time.Monday: "2026-12-07", time.Sunday: "2026-12-13", time.Saturday: "2026-12-12"} {
		if got := Weekly.start(day("2026-12-13"), ws).Format(dateLayout); got != want {
			t.Errorf("week starting %s: %s, want %s", ws, got, want)
		}
	}
}

// The public statements say nothing about where items are bought and sold:
// no house names, and the cut only within the fees (its rate alone gives the
// house away).
func TestPublicPageHidesHouses(t *testing.T) {
	tools := beanTools(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "books.beancount")
	if err := os.WriteFile(path, []byte(testLedger), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := newServer(fileSource(path), tools, time.UTC, func() time.Time { return day("2026-12-13").Add(12 * time.Hour) })
	if err != nil {
		t.Fatal(err)
	}
	s.refresh(context.Background())
	ts := httptest.NewServer(s.routes())
	defer ts.Close()
	res, err := http.Get(ts.URL + "/?interval=week")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	page := strings.ToLower(string(b))
	for _, w := range []string{"blackwater", "booty bay", "alliance", "faction", "commodit", "auction house cut", "neutral"} {
		if strings.Contains(page, w) {
			t.Errorf("public page says %q", w)
		}
	}
	for _, w := range []string{"key ratios", "return on average owner", "inventory turnover", "days of inventory on hand", "auction sales", "total revenue", "auction house fees"} {
		if !strings.Contains(page, w) {
			t.Errorf("public page lacks %q", w)
		}
	}
}

// The fees line is the cut and the deposits not returned, and its drill-down
// adds up to it.
func TestFees(t *testing.T) {
	b := loadTestBooks(t)
	from, to := day("2026-12-07"), day("2026-12-13")
	ps, _ := b.Periods(Weekly, time.Monday, day("2026-12-03"), to, to)
	var got int64
	for _, r := range b.Detail(Fees, from, to) {
		got += r.Amount
	}
	if want := flow(feeLines...)(ps[0]); got != want || want != -500_000 {
		t.Errorf("fees detail %d, line %d, want -500000", got, want)
	}
}

func TestRatios(t *testing.T) {
	b := loadTestBooks(t)
	ps, _ := b.Periods(Weekly, time.Monday, day("2026-12-03"), day("2026-12-13"), day("2026-12-13"))
	this := ps[0]
	if this.Days != 7 || ps[1].Days != 4 { // Dec 7-13; Dec 3-6 (the books start Dec 3)
		t.Errorf("days %d, %d", this.Days, ps[1].Days)
	}
	spec := ratiosSpec()
	get := func(label string) (float64, bool) {
		for _, s := range spec {
			if s.label == label {
				return s.ratio(this)
			}
		}
		t.Fatalf("no ratio %q", label)
		return 0, false
	}
	// Revenue 0.09, before the cut; gross profit 0.09 - 0.06666666.
	if v, ok := get("Gross margin"); !ok || v < 25.9 || v > 26.0 {
		t.Errorf("gross margin %v", v)
	}
	// Turnover: cost 0.06666666 over average inventory (0.09999999 at the
	// start, 0.2 at the end, 2 ore drawn and 4 gems contributed between).
	if v, ok := get("Inventory turnover"); !ok || v < 0.44 || v > 0.45 {
		t.Errorf("turnover %v", v)
	}
	if v, ok := get("Owner draws as a share of net income"); ok {
		t.Errorf("draws share with a loss-making week: %v", v) // net income is negative here
	}
}

// A period with no trading shows dashes for its returns and turnover, and
// the ratios say what they are in, not "Amounts in gold".
func TestQuietPeriodRatios(t *testing.T) {
	b := loadTestBooks(t)
	// Nov 30-Dec 6 holds the books' first days; Nov 23-29 none.
	ps, _ := b.Periods(Weekly, time.Monday, day("2026-11-23"), day("2026-12-13"), day("2026-12-13"))
	sts := statements(ps, nil)
	r := sts[3]
	if r.ID != "ratios" || r.Units != "Percentages, times and days" || sts[0].Units != "Amounts in gold" {
		t.Fatalf("units: %q / %q", r.Units, sts[0].Units)
	}
	quiet := len(ps) - 1 // the earliest column
	for _, row := range r.Rows {
		switch row.Label {
		case "Return on average owner's equity", "Return on average total assets", "Inventory turnover":
			if got := row.Cells[quiet].Text; got != "–" {
				t.Errorf("%s in a quiet week: %q", row.Label, got)
			}
		}
	}
}

// Beancount leaves a cache file beside a ledger that is slow to load; none of
// it may stay in the temporary directory.
func TestLoadLeavesNoFiles(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	tool := filepath.Join(t.TempDir(), "bean")
	script := "#!/bin/sh\nfor f; do case $f in *.beancount) : > \"$(dirname \"$f\")/.$(basename \"$f\").picklecache\";; esac; done\n"
	if err := os.WriteFile(tool, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	// The stub gives no postings, so the result does not matter here.
	_, _ = loadLedger(context.Background(), Tools{tool, tool}, []byte(testLedger))
	left, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		t.Errorf("left in the temporary directory: %v", left)
	}
}
