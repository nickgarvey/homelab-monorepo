// `wow-trade advice`: what to do with each item the bank alt holds or has
// listed, for the AuctionatorNeutralHouse addon's bag rings, tooltips and
// post check (docs/wow-forever-auction-house.md, "In-game advice"). One
// line per item key (suffixes apart): list it on a house at a price, hold it
// for a later check (over the check's post budget), or stop listing it.
//
// The action comes from the flags (stop, move), else the newest plan record
// that bought the item (its sell house and list price) unless the item was
// posted to the other house after it had been posted to the plan's, else the
// house the item is listed on. Auctions then follow the step-down rule: the
// first price at a house is the user's, and after k expiries there the price
// is the key's expected sale price less StepDownDiscount per expiry, at most
// StepDownSteps of them. The earlier prices of the run play no part.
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
	// StepDownDiscount is the step-down's discount off the expected sale
	// price per expiry of the run (the user's rule, 2026-12-07).
	StepDownDiscount = 0.10
	// StepDownSteps is how many expiries the discount grows for: after that
	// it stays at StepDownSteps × StepDownDiscount.
	StepDownSteps = 3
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
	Action string `json:"action"` // list, hold (over the check's post budget) or stop
	// House is where to list it; for stop, where it is listed (0: nowhere).
	House int `json:"house"`
	// Price is the unit price to list at: the floor for commodities; for
	// auctions the plan's or the flag's price, or after an expiry the
	// step-down's price. 0: unknown.
	Price int64 `json:"price"`
	// Expiries is the expiry periods of the current price run at House
	// (auctions); the post check judges the price only when it is above 0.
	Expiries int   `json:"expiries"`
	Start    int64 `json:"start"`  // the run's first price (shown only)
	Target   int64 `json:"target"` // the expected sale price at House (expectedSale); 0: unknown
	Vendor   int64 `json:"vendor"` // vendor sell per unit
	// Bonus is the key's bonus ids, comma-separated ("" for none): the
	// addon tells two suffixes of one item apart by them.
	Bonus string `json:"bonus"`
	// Probe: a probe still learning its sell-through (adviseItem); the addon
	// marks it.
	Probe bool `json:"probe,omitempty"`
	// Posts is how many posts list what is held (0: nothing held, all
	// listed); PostValue what one of them expects (postValue).
	Posts     int   `json:"posts"`
	PostValue int64 `json:"post_value"`
	// For the post-time price (the addon's PostPrice; the doc's "In-game
	// advice"), an auction listed on House carries what a copy cost (0:
	// unknown), the deposit at the check interval, and the key's sales
	// there: each sale's unit price and the hours of snapshots behind them.
	Cost      int64   `json:"cost"`
	Deposit   int64   `json:"deposit"`
	SaleHours float64 `json:"sale_hours"`
	Sales     []int64 `json:"sales"`
	Why       string  `json:"why"`
	rank      int     // precedence: lower is stronger; orders the lines of one item id
}

// AdviceReport is the output of `wow-trade advice`.
type AdviceReport struct {
	Generated time.Time `json:"generated"`
	IntervalH int       `json:"interval_h"`
	Items     []Advice  `json:"items"`
	// Posts is the posts the listed lines take, of PostBudget.
	Posts      int      `json:"posts"`
	PostBudget int      `json:"post_budget"`
	Notes      []string `json:"notes"`
	TSV        string   `json:"tsv,omitempty"` // the file written for the addon
	// Cancels: the live auctions to cancel and post again (cancel.go), then
	// the ones left as they are and why.
	Cancels []CancelAdvice `json:"cancels"`
}

// planRecord is a plan record as writePlan writes it.
type planRecord struct {
	Name      string `json:"name"`
	Created   int64  `json:"created"`
	IntervalH int    `json:"interval_h"`
	HorizonH  int    `json:"horizon_h"`
	Items     []struct {
		ItemID    int       `json:"item_id"`
		Key       string    `json:"key"`
		Name      string    `json:"name"`
		Method    string    `json:"method"`
		SellHouse int       `json:"sell_house"`
		MaxUnit   int64     `json:"max_unit"`
		ListUnit  int64     `json:"list_unit"`
		Probe     bool      `json:"probe"`
		Evidence  *Evidence `json:"evidence"`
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
	probe     bool  // bought as a probe (Pick.Probe) under ProbeWindow ago
	created   int64 // unix
	sellHouse int
	listUnit  int64
}

// movedAway is whether the item, now at here, was posted to the plan's sell
// house after the plan and then to another house: the user moved it (on a
// move flag), so the plan's house no longer holds. A first post to the wrong
// house is a mistake the plan corrects.
func (p planEntry) movedAway(here int, post *postInfo) bool {
	return post != nil && here != 0 && here != p.sellHouse && post.lastHouse == here &&
		post.lastPost[p.sellHouse] >= p.created && post.lastPost[p.sellHouse] > 0
}

// probing is whether the item lists as a probe: bought as one under
// ProbeWindow ago (planEntries clears probe after it), sold on one of our
// houses, and not moved away by the user. The stop and move rules don't
// apply to it then (the user's rules, 2026-12-07 and 2026-12-08).
func (p *planEntry) probing(here int, post *postInfo) bool {
	return p != nil && p.probe && (p.sellHouse == HouseAlliance || p.sellHouse == HouseBlackwater) &&
		!p.movedAway(here, post)
}

// planFor is the plan entry for an item: its exact key's, else its item
// id's; nil with neither.
func planFor(plans map[string]planEntry, it FlagItem) *planEntry {
	if p, ok := plans[it.Key]; ok {
		return &p
	}
	if p, ok := plans[strconv.Itoa(it.ItemID)]; ok {
		return &p
	}
	return nil
}

// planEntries maps item keys to the newest plan (within the window) that
// names them.
func planEntries(recs []planRecord, now time.Time) map[string]planEntry {
	out := map[string]planEntry{}
	since := now.Add(-PlanAdviceWindow).Unix()
	probeSince := now.Add(-ProbeWindow).Unix()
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
				out[k] = planEntry{plan: r.Name, created: r.Created, sellHouse: it.SellHouse, listUnit: it.ListUnit, probe: it.Probe && r.Created >= probeSince}
			}
		}
	}
	return out
}

// expectedSalePrice is what an auction key is expected to sell for: the
// median of its recent sales, at most the gear model's value (what similar
// gear sells for); the model's value alone with no recent sale; 0 with
// neither. The one definition the bargain table's list price and the
// advice's step-down share (model 0: no model value).
func expectedSalePrice(recent []int64, model int64) int64 {
	med := medianOf(recent)
	switch {
	case med <= 0:
		return max(model, 0)
	case model > 0:
		return min(med, model)
	}
	return med
}

// expectedSale is expectedSalePrice for an auction key on a house: its
// sales of the last 48h (at least the latest 3; RecentPrices) when the week
// has AuctionMinSales of them, and the gear model's value there. 0 for a
// commodity.
func expectedSale(m MarketRow, model int64) int64 {
	if m.Kind != "auction" {
		return 0
	}
	var recent []int64
	if len(m.SalePrices) >= AuctionMinSales {
		recent = m.RecentPrices
		if len(recent) == 0 {
			recent = m.SalePrices
		}
	}
	return expectedSalePrice(recent, model)
}

// medianOf is the median of the prices (the middle two averaged, as
// DuckDB's median); 0 with none.
func medianOf(prices []int64) int64 {
	ps := append([]int64(nil), prices...)
	if len(ps) == 0 {
		return 0
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i] < ps[j] })
	n := len(ps)
	if n%2 == 1 {
		return ps[n/2]
	}
	return (ps[n/2-1] + ps[n/2]) / 2
}

// recentMedian is the median of the recent sales, else the week's
// SaleMedian.
func recentMedian(m MarketRow) int64 {
	if len(m.RecentPrices) == 0 {
		return m.SaleMedian
	}
	return medianOf(m.RecentPrices)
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
		return nil, fmt.Sprintf("no gear model values (%v): expected sale prices from sales alone", err)
	}
	defer f.Close()
	rows, err := parseValues(f)
	if err != nil {
		return nil, fmt.Sprintf("gear model values unreadable (%v): expected sale prices from sales alone", err)
	}
	return modelValuesFrom(rows), ""
}

// stepDown is the price after n expiries of a run: the expected sale price
// less StepDownDiscount per expiry, for at most StepDownSteps expiries.
// 0 when there is no expected sale price.
func stepDown(expected int64, n int) int64 {
	if expected <= 0 {
		return 0
	}
	k := min(max(n, 0), StepDownSteps)
	return int64(math.Round(float64(expected) * (1 - StepDownDiscount*float64(k))))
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
	// A probe (Pick.Probe) is bought to learn whether it sells: for
	// ProbeWindow after its plan it lists on the plan's house at the plan's
	// price whatever its own record and the stop and move rules say, since
	// its low market p is why it was probed (the user's rules, 2026-12-07 and
	// 2026-12-08). planEntries clears probe once the window has passed.
	probing := plan.probing(it.Here, post)
	switch {
	case probing:
		a.Action, a.rank, a.House, a.Price, a.Probe = "list", 2, plan.sellHouse, plan.listUnit, true
		a.Why = fmt.Sprintf("probe of %s: listed to learn its sell-through on %d", plan.plan, plan.sellHouse)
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
	case plan != nil && (plan.sellHouse == HouseAlliance || plan.sellHouse == HouseBlackwater) && !plan.movedAway(it.Here, post):
		a.Action, a.rank, a.House, a.Price, a.Why = "list", 2, plan.sellHouse, plan.listUnit, plan.plan
	case it.Here != 0:
		a.Action, a.rank, a.Price, a.Why = "list", 3, it.ListPrice, "listed there"
		if plan != nil && plan.movedAway(it.Here, post) {
			a.Why = fmt.Sprintf("listed there, moved from %s's %d", plan.plan, plan.sellHouse)
		}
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
		} else if p := soldOutPrice(m); p > 0 {
			a.Price = p
		}
	case "auction":
		a.Target = expectedSale(m, model.at(it.Key, a.House))
		a.Cost, a.Deposit = it.UnitCost, depositFor(it.VendorSell, a.House, intervalH, false)
		if m.Hours > 0 {
			a.SaleHours, a.Sales = round1(m.Hours), m.SalePrices
		}
		if post != nil {
			if r := post.runs[a.House]; r != nil {
				a.Start = r.start
				if r.fails > 0 {
					a.Expiries = r.fails
					a.Price = stepDown(a.Target, r.fails)
					if a.Price > 0 {
						a.Why += fmt.Sprintf("; expired %d×: %.0f%% under the expected sale %s", r.fails,
							100*StepDownDiscount*float64(min(r.fails, StepDownSteps)), money(a.Target))
					} else {
						a.Why += "; expired, and no expected sale price (too few sales, no gear model value): price it by hand"
					}
				}
			}
		}
	}
	held := it.Units - it.Listed
	a.Posts = postsFor(m.Kind, held)
	valued := false
	o := outlook(it, a.House, intervalH)
	if o.Known && o.House != 0 {
		a.PostValue, valued = postValue(o, m.Kind, held), true
	} else if a.Price > 0 && held > 0 {
		// Unjudged (too few sales of the key): ranked at UnknownPostP.
		dep := depositFor(it.VendorSell, a.House, intervalH, m.Kind == "commodity")
		net := int64(float64(a.Price)*(1-cut(a.House))) - it.vendorValue()
		o = HouseOutlook{House: a.House, PSell: UnknownPostP, NetUnit: net, DepositUnit: dep}
		a.PostValue, valued = postValue(o, m.Kind, held), true
	}
	units := postUnits(m.Kind, held)
	p := postChance(o.PSell, units)
	day := dayValue(o.PSell, units, o.NetUnit, o.DepositUnit, intervalH)
	if short := postShortfall(p, day); valued && a.Posts > 0 && short != "" && !a.Probe {
		// The flags stop such an item on the house they judge; this catches
		// the advice's own house (a plan's) and an item they can't judge.
		a.Action, a.rank = "stop", 0
		a.Why = fmt.Sprintf("stop listing: a post on %d at %s relisted for %dh expects %s (sells with p %.2f), %s; %s (was: %s)",
			a.House, money(a.Price), PostRuleH, money(day), p, short, stopAlt(it), a.Why)
	}
	return a
}

// budgetPosts holds the listed lines past budget posts, the lines with the
// best value per post first, and returns the posts the rest take.
func budgetPosts(out []Advice, budget int) int {
	var idx []int
	for i, a := range out {
		if a.Action == "list" && a.Posts > 0 {
			idx = append(idx, i)
		}
	}
	sort.SliceStable(idx, func(i, j int) bool {
		a, b := out[idx[i]], out[idx[j]]
		if a.PostValue != b.PostValue {
			return a.PostValue > b.PostValue
		}
		return a.Key < b.Key
	})
	used := 0
	for _, i := range idx {
		a := &out[i]
		if budget > 0 && used+a.Posts > budget {
			a.Action = "hold"
			a.Why = fmt.Sprintf("hold for a later check: over this check's %d posts (a post expects %s); %s", budget, money(a.PostValue), a.Why)
			continue
		}
		used += a.Posts
	}
	return used
}

// keyBonus is a key's bonus ids, comma-separated: "" for a plain key.
func keyBonus(key string) string {
	_, b, ok := strings.Cut(normKey(key), ":")
	if !ok {
		return ""
	}
	return strings.ReplaceAll(b, ";", ",")
}

// advise builds the advice for every item, one line per item key (two
// suffixes of one item sell at very different prices). Lines of one item id
// go strongest first (stop, move, plan, listed, held), which the addon takes
// when it can't tell an item's suffix. Held lines past budget posts are
// held (budgetPosts); the second value is the posts the rest take. Pure.
func advise(items []FlagItem, flags []Flag, posts map[string]*postInfo, plans map[string]planEntry, model modelValues, intervalH, budget int) ([]Advice, int) {
	byKey := map[string]*Flag{}
	for i := range flags {
		byKey[flags[i].Key] = &flags[i]
	}
	out := []Advice{}
	for _, it := range items {
		plan := planFor(plans, it)
		a := adviseItem(it, byKey[it.Key], plan, posts[it.Key], model, intervalH)
		if a == nil || a.ItemID == 0 {
			continue
		}
		a.Bonus = keyBonus(it.Key)
		out = append(out, *a)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].ItemID != out[j].ItemID {
			return out[i].ItemID < out[j].ItemID
		}
		if out[i].rank != out[j].rank {
			return out[i].rank < out[j].rank
		}
		return out[i].Key < out[j].Key
	})
	used := budgetPosts(out, budget)
	return out, used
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
	r.PostBudget = PostBudget
	r.Items, r.Posts = advise(items, fr.Flags, posts, planEntries(recs, now), model, intervalH, PostBudget)
	if hs, _, err := readHoldings(); err != nil {
		r.Notes = append(r.Notes, "no cancel advice: "+err.Error())
	} else if cs, notes, err := adviseCancels(now, hs, items, r.Items, intervalH); err != nil {
		r.Notes = append(r.Notes, "no cancel advice: "+err.Error())
	} else {
		r.Cancels = cs
		r.Notes = append(r.Notes, notes...)
	}
	if !now.Before(CancelRuleRecheck) {
		r.Notes = append(r.Notes, fmt.Sprintf("cancel advice: the trial of the commodity repost rule (net %s+ a unit, queue %.0fx+ its time left) since 2026-12-18 was due to be judged on %s: replay its reposts since then (doc: \"When to cancel and reprice\")",
			money(CancelMinNetUnit), CancelMinQueueRatio, CancelRuleRecheck.Format("2006-01-02")))
	}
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
	b.WriteString("# item id\tname\taction\thouse\tprice\texpiries\ttarget\tvendor (copper)\tbonus ids\tprobe\tcost\tdeposit\tsale hours\tsale prices\n")
	for _, a := range items {
		probe := 0
		if a.Probe {
			probe = 1
		}
		sales := make([]string, len(a.Sales))
		for i, p := range a.Sales {
			sales[i] = strconv.FormatInt(p, 10)
		}
		fmt.Fprintf(&b, "%d\t%s\t%s\t%d\t%d\t%d\t%d\t%d\t%s\t%d\t%d\t%d\t%s\t%s\n", a.ItemID, tsvName(a.Name, a.ItemID), a.Action, a.House, a.Price, a.Expiries, a.Target, a.Vendor, a.Bonus, probe,
			a.Cost, a.Deposit, strconv.FormatFloat(a.SaleHours, 'f', -1, 64), strings.Join(sales, ","))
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
	cancels := filepath.Join(filepath.Dir(path), "cancel.tsv")
	if err := os.WriteFile(cancels, []byte(cancelTSV(r.Cancels)), 0o644); err != nil {
		return err
	}
	cmd := exec.Command("wow-addons", "advice", path, "--interval", strconv.Itoa(r.IntervalH), "--cancel", cancels)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("wow-addons advice: %v", err)
	}
	if err := logCancels(filepath.Join(filepath.Dir(path), "cancel-log"), r.Generated, r.Cancels); err != nil {
		return fmt.Errorf("cancel log: %v", err)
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
	if r.PostBudget > 0 {
		fmt.Fprintf(w, "- Posts this check: %d of %d (held items listed by value per post; the rest hold).\n", r.Posts, r.PostBudget)
	} else {
		fmt.Fprintf(w, "- Posts this check: %d (no post cap: the bags cap the plan's buys).\n", r.Posts)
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
		fmt.Fprintf(w, "| %s (%s) | %s | %s | %s | %d | %s | %s | %s |\n",
			a.Name, a.Key, a.Action, house, cell(a.Price), a.Expiries, cell(a.Start), cell(a.Target), a.Why)
	}
	fmt.Fprintln(w)
}

// writeCancelMarkdown is the cancel advice: what the Cancelling tab highlights,
// then the live auctions left as they are and why.
func writeCancelMarkdown(w io.Writer, cs []CancelAdvice) {
	fmt.Fprintln(w, "## Cancel and post again")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Highlighted in Auctionator's Cancelling tab (/reload to load it); a click on the row cancels. A cancel forfeits the deposit, as an expiry does, so it costs only in the chance the listing would have sold where it stands.")
	fmt.Fprintln(w)
	var n int
	for _, c := range cs {
		if c.Action != "keep" {
			n++
		}
	}
	if n == 0 {
		fmt.Fprintln(w, "Nothing to cancel.")
		fmt.Fprintln(w)
	}
	for _, keep := range []bool{false, true} {
		header := false
		for _, c := range cs {
			if (c.Action == "keep") != keep {
				continue
			}
			if !header {
				if keep {
					fmt.Fprintln(w, "Left as they are:")
					fmt.Fprintln(w)
				}
				fmt.Fprintln(w, "| Item | House | Units | Our price | Left | Action | New price | Gain | Why |")
				fmt.Fprintln(w, "|---|---|---|---|---|---|---|---|---|")
				header = true
			}
			newPrice, gain := "-", "-"
			if c.NewPrice > 0 {
				newPrice = money(c.NewPrice)
				if c.NewHouse != c.House {
					newPrice += fmt.Sprintf(" on %d", c.NewHouse)
				}
			}
			if c.Gain != 0 {
				gain = money(c.Gain)
			}
			fmt.Fprintf(w, "| %s (%s) | %d | %d | %s | %.1fh | %s | %s | %s | %s |\n",
				c.Name, c.Key, c.House, c.Units, money(c.Price), c.LeftH, c.Action, newPrice, gain, c.Why)
		}
		if header {
			fmt.Fprintln(w)
		}
	}
}
