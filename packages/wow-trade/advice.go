// `wow-trade advice`: what to do with each item the bank alt holds or has
// listed, for the AuctionatorNeutralHouse addon's bag rings, tooltips and
// post check (docs/wow-forever-auction-house.md, "In-game advice"). One
// line per item: list it on a house at a price, or stop listing it.
//
// The action comes from the flags (stop, move), else the newest plan record
// that bought the item (its sell house and list price), else the house the
// item is listed on. Auctions then follow the step-down rule: the user's
// first price at a house may be high, and after each expiry there the price
// steps down toward what sells, reaching it after StepDownSteps expiries.
// A gear copy whose first price is over StepDownModelCap times the gear
// model's value at the house steps down from that cap instead.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// StepDownSteps is how many expiries the step-down takes to reach the
	// price that sells.
	StepDownSteps = 3
	// StepDownNoTarget is the factor per expiry when nothing says what sells.
	StepDownNoTarget = 0.8
	// StepDownModelCap: a gear run's step-down starts at most this times the
	// gear model's value at the house (the gear screen's peer limit), so a
	// first price set from bad evidence does not take expiries to unwind.
	StepDownModelCap = 1.25
	// TargetQuantile is the share of the key's sales at or below the price
	// that sells.
	TargetQuantile = 0.8
	// PlanAdviceWindow is how far back plan records give advice.
	PlanAdviceWindow = 7 * 24 * time.Hour
	// DefaultIntervalH is the check interval when no plan record names one.
	DefaultIntervalH = 8
)

// Advice is one item's line.
type Advice struct {
	ItemID int    `json:"item_id"`
	Key    string `json:"key"`
	Name   string `json:"name"`
	Action string `json:"action"` // list or stop
	// House is where to list it; for stop, where it is listed (0: nowhere).
	House int `json:"house"`
	// Price is the unit price to list at: the floor for commodities; for
	// auctions the plan's or the flag's price, or after an expiry the
	// step-down's next price. 0: unknown.
	Price int64 `json:"price"`
	// Expiries is the expiry periods of the current price run at House
	// (auctions); the post check judges the price only when it is above 0.
	Expiries int    `json:"expiries"`
	Start    int64  `json:"start"`  // the run's first price
	Target   int64  `json:"target"` // what sells at House; 0: unknown
	Vendor   int64  `json:"vendor"` // vendor sell per unit
	Why      string `json:"why"`
	rank     int    // precedence: lower wins when two keys share an item id
}

// AdviceReport is the output of `wow-trade advice`.
type AdviceReport struct {
	Generated time.Time `json:"generated"`
	IntervalH int       `json:"interval_h"`
	Items     []Advice  `json:"items"`
	Notes     []string  `json:"notes"`
	TSV       string    `json:"tsv,omitempty"` // the file written for the addon
}

// planRecord is a plan record as writePlan writes it.
type planRecord struct {
	Name      string `json:"name"`
	Created   int64  `json:"created"`
	IntervalH int    `json:"interval_h"`
	Items     []struct {
		ItemID    int    `json:"item_id"`
		Key       string `json:"key"`
		Name      string `json:"name"`
		SellHouse int    `json:"sell_house"`
		ListUnit  int64  `json:"list_unit"`
	} `json:"items"`
}

// readPlanRecords reads the plan records in dir, newest first.
func readPlanRecords(dir string) ([]planRecord, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	var out []planRecord
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		var r planRecord
		if err := json.Unmarshal(b, &r); err != nil {
			return nil, fmt.Errorf("%s: %v", p, err)
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Created > out[j].Created })
	return out, nil
}

// adviceInterval is the check interval of the newest plan record, else
// DefaultIntervalH.
func adviceInterval(recs []planRecord) int {
	for _, r := range recs {
		if r.IntervalH > 0 {
			return r.IntervalH
		}
	}
	return DefaultIntervalH
}

// planEntry is a plan's sell house and list price for an item.
type planEntry struct {
	plan      string
	sellHouse int
	listUnit  int64
}

// planEntries maps item keys to the newest plan (within the window) that
// names them.
func planEntries(recs []planRecord, now time.Time) map[string]planEntry {
	out := map[string]planEntry{}
	since := now.Add(-PlanAdviceWindow).Unix()
	for _, r := range recs { // newest first: the first entry for a key wins
		if r.Created < since {
			continue
		}
		for _, it := range r.Items {
			k := normKey(it.Key)
			if k == "" {
				k = strconv.Itoa(it.ItemID)
			}
			if _, ok := out[k]; !ok {
				out[k] = planEntry{plan: r.Name, sellHouse: it.SellHouse, listUnit: it.ListUnit}
			}
		}
	}
	return out
}

// saleTarget is what sells of an auction key on a house: the TargetQuantile
// of its recent sales, 0 with fewer than AuctionMinSales sales in the week.
func saleTarget(m MarketRow) int64 {
	ps := recentSales(m)
	if m.Kind != "auction" || len(m.SalePrices) < AuctionMinSales || len(ps) == 0 {
		return 0
	}
	return quantile(ps, TargetQuantile)
}

// recentSales is what an auction key sells for now: the sales of the last
// 48h (at least the latest 3; RecentPrices), else the week's.
func recentSales(m MarketRow) []int64 {
	if len(m.RecentPrices) > 0 {
		return m.RecentPrices
	}
	return m.SalePrices
}

// recentMedian is the median of the recent sales (the middle two averaged,
// as DuckDB's median), else the week's SaleMedian.
func recentMedian(m MarketRow) int64 {
	ps := append([]int64(nil), m.RecentPrices...)
	if len(ps) == 0 {
		return m.SaleMedian
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i] < ps[j] })
	n := len(ps)
	if n%2 == 1 {
		return ps[n/2]
	}
	return (ps[n/2-1] + ps[n/2]) / 2
}

// quantile is the q-th of the prices (nearest rank); 0 with none.
func quantile(prices []int64, q float64) int64 {
	if len(prices) == 0 {
		return 0
	}
	ps := append([]int64(nil), prices...)
	sort.Slice(ps, func(i, j int) bool { return ps[i] < ps[j] })
	return ps[int(math.Round(q*float64(len(ps)-1)))]
}

// modelValues is the gear model's value per key and sell house: values.csv's
// list price, what similar gear sells for there.
type modelValues map[string]int64

func modelValueKey(key string, house int) string { return normKey(key) + "@" + strconv.Itoa(house) }

// at is the model's value of key at house; 0 when the model has none.
func (m modelValues) at(key string, house int) int64 { return m[modelValueKey(key, house)] }

// modelValuesFrom indexes values.csv's rows by key and sell house.
func modelValuesFrom(rows []ValueRow) modelValues {
	out := modelValues{}
	for _, v := range rows {
		if v.List <= 0 {
			continue
		}
		_, sell := gearRoute(v.Route)
		key := strconv.Itoa(v.ItemID)
		if v.Bonus != 0 {
			key += ":" + strconv.Itoa(v.Bonus)
		}
		k := modelValueKey(key, sell)
		if _, ok := out[k]; !ok {
			out[k] = int64(math.Round(v.List))
		}
	}
	return out
}

// readModelValues reads the gear model's latest values.csv (the hourly
// bargain-table timer keeps it current); nil and a note when there is none.
func readModelValues() (modelValues, string) {
	f, err := os.Open(filepath.Join(gearDir(), "out", "values.csv"))
	if err != nil {
		return nil, fmt.Sprintf("no gear model values (%v): gear step-downs start at the first price", err)
	}
	defer f.Close()
	rows, err := parseValues(f)
	if err != nil {
		return nil, fmt.Sprintf("gear model values unreadable (%v): gear step-downs start at the first price", err)
	}
	return modelValuesFrom(rows), ""
}

// stepDown is the price after n expiries of a run that started at start:
// a straight line to target over StepDownSteps expiries, never below it;
// with no target, StepDownNoTarget per expiry; a start at or below the
// target stays.
func stepDown(start, target int64, n int) int64 {
	switch {
	case n <= 0 || start <= 0:
		return start
	case target <= 0:
		return int64(math.Round(float64(start) * math.Pow(StepDownNoTarget, float64(n))))
	case start <= target:
		return start
	}
	return max(target, start-(start-target)*int64(n)/StepDownSteps)
}

func hasFlag(f *Flag, name string) bool {
	if f == nil {
		return false
	}
	for _, s := range f.Flags {
		if s == name {
			return true
		}
	}
	return false
}

// adviseItem is the advice for one item; nil when there is nothing to say
// (never listed, no plan, and neither house can be judged, or neither
// expects a gain). Pure, for the tests.
func adviseItem(it FlagItem, f *Flag, plan *planEntry, post *postInfo, model modelValues, intervalH int) *Advice {
	a := &Advice{ItemID: it.ItemID, Key: it.Key, Name: it.Name, Vendor: it.vendorValue(), House: it.Here}
	switch {
	case hasFlag(f, "stop"):
		a.Action, a.rank, a.Why = "stop", 0, f.Action
		return a
	case hasFlag(f, "move"):
		a.Action, a.rank, a.House, a.Why = "list", 1, otherHouse(it.Here), f.Action
		for _, o := range f.Outlook {
			if o.House == a.House {
				a.Price = o.Price
			}
		}
	case plan != nil && (plan.sellHouse == HouseAlliance || plan.sellHouse == HouseBlackwater):
		a.Action, a.rank, a.House, a.Price, a.Why = "list", 2, plan.sellHouse, plan.listUnit, plan.plan
	case it.Here != 0:
		a.Action, a.rank, a.Price, a.Why = "list", 3, it.ListPrice, "listed there"
	default:
		// Held, never listed, no plan, no flag: list on the house that
		// expects more over the horizon (a stop would have been flagged).
		best := HouseOutlook{}
		for _, h := range []int{HouseAlliance, HouseBlackwater} {
			if o := outlook(it, h, intervalH); o.Known && o.Expected > 0 && o.Expected > best.Expected {
				best = o
			}
		}
		if !best.Known {
			return nil
		}
		a.Action, a.rank, a.House, a.Price = "list", 4, best.House, best.Price
		a.Why = fmt.Sprintf("list on %d at %s (expects %s over %dh)", best.House, money(best.Price), money(best.Expected), max(HorizonH, intervalH))
	}
	if hasFlag(f, "draining") {
		a.Why += "; draining: relist only at a price that sells"
	}
	m := it.Market[a.House]
	switch m.Kind {
	case "commodity":
		if m.Floor > 0 {
			a.Price = m.Floor
		}
	case "auction":
		a.Target = saleTarget(m)
		if post != nil {
			if r := post.runs[a.House]; r != nil {
				a.Start = r.start
				if r.fails > 0 {
					a.Expiries = r.fails
					start := r.start
					if v := model.at(it.Key, a.House); v > 0 && float64(start) > StepDownModelCap*float64(v) {
						start = int64(math.Round(StepDownModelCap * float64(v)))
						a.Why += fmt.Sprintf("; first price %s is over %.2fx the gear model's %s: stepping down from %s",
							money(r.start), StepDownModelCap, money(v), money(start))
					}
					a.Price = stepDown(start, a.Target, r.fails)
				}
			}
		}
	}
	return a
}

// advise builds the advice for every item, one line per item id. Pure.
func advise(items []FlagItem, flags []Flag, posts map[string]*postInfo, plans map[string]planEntry, model modelValues, intervalH int) []Advice {
	byKey := map[string]*Flag{}
	for i := range flags {
		byKey[flags[i].Key] = &flags[i]
	}
	byID := map[int]*Advice{}
	for _, it := range items {
		var plan *planEntry
		if p, ok := plans[it.Key]; ok {
			plan = &p
		} else if p, ok := plans[strconv.Itoa(it.ItemID)]; ok {
			plan = &p
		}
		a := adviseItem(it, byKey[it.Key], plan, posts[it.Key], model, intervalH)
		if a == nil || a.ItemID == 0 {
			continue
		}
		if b := byID[a.ItemID]; b == nil || a.rank < b.rank {
			byID[a.ItemID] = a
		}
	}
	out := make([]Advice, 0, len(byID))
	for _, a := range byID {
		out = append(out, *a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ItemID < out[j].ItemID })
	return out
}

// runAdvice is `wow-trade advice`. intervalH 0: the newest plan record's.
func runAdvice(now time.Time, intervalH int) (*AdviceReport, error) {
	syncBargains() // a bargain bought in the game lists where its list says
	recs, err := readPlanRecords(plansDir())
	if err != nil {
		return nil, err
	}
	if intervalH == 0 {
		intervalH = adviceInterval(recs)
	}
	fr, items, posts, err := runFlagsWith(now, intervalH)
	if err != nil {
		return nil, err
	}
	r := &AdviceReport{Generated: now.UTC(), IntervalH: intervalH, Notes: fr.Notes}
	model, note := readModelValues()
	if note != "" {
		r.Notes = append(r.Notes, note)
	}
	r.Items = advise(items, fr.Flags, posts, planEntries(recs, now), model, intervalH)
	return r, nil
}

// tsvName is an item name safe for the addons' TSV files, which refuse an
// empty name: an item our data has no name for is "item <id>".
func tsvName(s string, id int) string {
	s = strings.TrimSpace(strings.NewReplacer("\t", " ", "\"", "", "\\", "", ";", ",", "^", "").Replace(s))
	if s == "" {
		return fmt.Sprintf("item %d", id)
	}
	return s
}

// adviceTSV is the file `wow-addons advice` reads.
func adviceTSV(items []Advice) string {
	var b strings.Builder
	b.WriteString("# item id\tname\taction\thouse\tprice\texpiries\ttarget\tvendor (copper)\n")
	for _, a := range items {
		fmt.Fprintf(&b, "%d\t%s\t%s\t%d\t%d\t%d\t%d\t%d\n", a.ItemID, tsvName(a.Name, a.ItemID), a.Action, a.House, a.Price, a.Expiries, a.Target, a.Vendor)
	}
	return b.String()
}

// writeAdvice writes the TSV beside the plan records and loads it into the
// addon through `wow-addons advice`.
func writeAdvice(r *AdviceReport) error {
	path := filepath.Join(filepath.Dir(plansDir()), "advice.tsv")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(adviceTSV(r.Items)), 0o644); err != nil {
		return err
	}
	r.TSV = path
	cmd := exec.Command("wow-addons", "advice", path, "--interval", strconv.Itoa(r.IntervalH))
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("wow-addons advice: %v", err)
	}
	return nil
}

// refreshAdvice rebuilds and writes the advice after plan or flags; a
// failure is reported, never fatal.
func refreshAdvice(now time.Time, intervalH int, w io.Writer) {
	r, err := runAdvice(now, intervalH)
	if err == nil {
		err = writeAdvice(r)
	}
	if err != nil {
		fmt.Fprintf(w, "advice not written: %v\n", err)
	}
}

func writeAdviceMarkdown(w io.Writer, r *AdviceReport) {
	fmt.Fprintf(w, "## In-game advice (%dh check interval)\n\n", r.IntervalH)
	for _, n := range r.Notes {
		fmt.Fprintf(w, "- %s\n", n)
	}
	if r.TSV != "" {
		fmt.Fprintf(w, "- Written to %s and the AuctionatorNeutralHouse_Advice addon (/reload to load it).\n", r.TSV)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| Item | Action | House | Price | Expiries | First price | Sells at | Why |")
	fmt.Fprintln(w, "|---|---|---|---|---|---|---|---|")
	for _, a := range r.Items {
		house := "-"
		if a.House != 0 {
			house = strconv.Itoa(a.House)
		}
		cell := func(c int64) string {
			if c <= 0 {
				return "-"
			}
			return money(c)
		}
		fmt.Fprintf(w, "| %s (%d) | %s | %s | %s | %d | %s | %s | %s |\n",
			a.Name, a.ItemID, a.Action, house, cell(a.Price), a.Expiries, cell(a.Start), cell(a.Target), a.Why)
	}
	fmt.Fprintln(w)
}
