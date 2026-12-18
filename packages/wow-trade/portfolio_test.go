package main

import (
	"math"
	"strconv"
	"strings"
	"testing"
	"time"
)

func ref[T any](v T) *T { return &v }

var tnow = time.Date(2026, 12, 10, 6, 0, 0, 0, time.UTC)

// lot makes a finished-or-open lot: n units at unit cost, bought days ago,
// last event lastDays ago.
func lot(method string, id int, units int64, unit float64, days, lastDays float64) Lot {
	b := tnow.Add(-time.Duration(days * 24 * float64(time.Hour)))
	return Lot{
		Character: BankAlt, Method: method, Item: "item", ItemID: ref(id), Key: ref(itoa(id)), Bought: b.Unix(),
		Units: units, UnitCost: unit, Cost: int64(unit * float64(units)),
		LastEventUTC: tnow.Add(-time.Duration(lastDays * 24 * float64(time.Hour))).Format(time.RFC3339),
	}
}

func itoa(i int) string { return strconv.Itoa(i) }

// sold makes a lot whose units all sold over listings posts.
func sold(method string, id int, listings int, realised int64, goldDays, days, lastDays float64) Lot {
	l := lot(method, id, int64(listings), 10000, days, lastDays)
	l.Listings, l.Sold, l.Realised, l.GoldDays, l.Status = listings, int64(listings), realised, goldDays, "sold"
	return l
}

func withMethods(t *testing.T, ms []Method) {
	old := methods
	methods = ms
	t.Cleanup(func() { methods = old })
}

func gold(g int64) []Holding {
	c := g * 10000
	return []Holding{{Character: "Bankalt-Gur", Location: "gold", Gold: &c, MailMoney: ref(int64(0))}}
}

func stat(p *Portfolio, id string) *MethodStat {
	for _, s := range p.Methods {
		if s.Method == id {
			return s
		}
	}
	return nil
}

func TestGraduation(t *testing.T) {
	cases := []struct {
		name string
		s    MethodStat
		want bool
	}{
		{"proven", MethodStat{Finished: 20, Days: 3, RealisedAll: 1}, true},
		{"too few listings", MethodStat{Finished: 19, Days: 5, RealisedAll: 1000}, false},
		{"too short", MethodStat{Finished: 40, Days: 2.9, RealisedAll: 1000}, false},
		{"losing", MethodStat{Finished: 40, Days: 5, RealisedAll: 0}, false},
	}
	for _, c := range cases {
		if got := graduated(&c.s); got != c.want {
			t.Errorf("%s: graduated = %v", c.name, got)
		}
	}
}

func TestGraduatedByHand(t *testing.T) {
	withMethods(t, []Method{{ID: "carry", Enabled: true, GraduatedOn: "2026-12-04"}, {ID: "gear", Enabled: true}})
	// carry: 5 finished listings over 1 day, under the rule: graduated by hand.
	p := computePortfolio(PortfolioInput{Now: tnow, Ledger: &Ledger{Lots: []Lot{sold("carry", 1, 5, 10000, 10, 1, 1)}}, Holdings: gold(100), Market: Market{}})
	carry, gear := stat(p, "carry"), stat(p, "gear")
	if carry.State != "graduated" || gear.State != "experimental" || p.NoneGraduated {
		t.Fatalf("states carry %s gear %s", carry.State, gear.State)
	}
	if carry.TargetShare != MethodCap || gear.TargetShare != ExperimentSlice {
		t.Errorf("shares carry %v gear %v", carry.TargetShare, gear.TargetShare)
	}
	if !strings.Contains(strings.Join(p.Notes, "\n"), "graduated by the user on 2026-12-04") {
		t.Errorf("notes: %v", p.Notes)
	}
	// A loss in the last 7 days still demotes it.
	p = computePortfolio(PortfolioInput{Now: tnow, Ledger: &Ledger{Lots: []Lot{sold("carry", 1, 5, -10000, 10, 1, 1)}}, Holdings: gold(100), Market: Market{}})
	if s := stat(p, "carry"); s.State != "demoted" {
		t.Errorf("losing carry state %s", s.State)
	}
}

func TestExperimentSliceWeights(t *testing.T) {
	withMethods(t, []Method{{ID: "carry", Enabled: true, GraduatedOn: "2026-12-04"},
		{ID: "gear", Enabled: true, SliceWeight: 2}, {ID: "highend", Enabled: false}, {ID: "recipes", Enabled: true}})
	p := computePortfolio(PortfolioInput{Now: tnow, Ledger: &Ledger{Lots: []Lot{sold("carry", 1, 5, 10000, 10, 1, 1)}}, Holdings: gold(100), Market: Market{}})
	gear, high, rec := stat(p, "gear"), stat(p, "highend"), stat(p, "recipes")
	// The 30% slice splits 2:1 between gear and recipes; disabled highend gets nothing.
	if math.Abs(gear.TargetShare-ExperimentSlice*2/3) > 0.001 || math.Abs(rec.TargetShare-ExperimentSlice/3) > 0.001 || high.TargetShare != 0 {
		t.Errorf("shares gear %v highend %v recipes %v", gear.TargetShare, high.TargetShare, rec.TargetShare)
	}
}

func TestPortfolioNoneGraduated(t *testing.T) {
	withMethods(t, []Method{{ID: "carry", Enabled: true}, {ID: "gear", Enabled: true}})
	// 100g free; carry holds 10 units at 1g listed with 1s of deposits out.
	open := lot("carry", 1, 10, 10000, 1, 0.5)
	open.Listed, open.DepositsOut, open.Listings = 10, 100, 1
	p := computePortfolio(PortfolioInput{Now: tnow, Ledger: &Ledger{Lots: []Lot{open}}, Holdings: gold(100), Market: Market{}})
	if !p.NoneGraduated {
		t.Fatal("expected none graduated")
	}
	// The buffer is 25% of the bankroll (1,100,100c), not of the free gold.
	if *p.Deployable != 1000000-275025 || p.Buffer != 275025 {
		t.Errorf("buffer %d deployable %d", p.Buffer, *p.Deployable)
	}
	carry, gear := stat(p, "carry"), stat(p, "gear")
	if carry.AtCost["auction"] != 100000 || carry.Current != 100100 {
		t.Errorf("carry at cost %+v current %d", carry.AtCost, carry.Current)
	}
	if p.Bankroll != 1000000+100100 {
		t.Errorf("bankroll %d", p.Bankroll)
	}
	// Two enabled methods, even split: 50% each, held to the cap.
	if carry.TargetShare != MethodCap || gear.TargetShare != MethodCap {
		t.Errorf("shares carry %v gear %v", carry.TargetShare, gear.TargetShare)
	}
	if carry.Gap != carry.Target-carry.Current || gear.Gap != gear.Target {
		t.Errorf("gaps carry %d gear %d", carry.Gap, gear.Gap)
	}

	// One enabled method alone is still held to the cap; the rest is cash.
	withMethods(t, []Method{{ID: "carry", Enabled: true}})
	p = computePortfolio(PortfolioInput{Now: tnow, Ledger: &Ledger{}, Holdings: gold(100), Market: Market{}})
	if s := stat(p, "carry"); s.TargetShare != MethodCap || s.Target != int64(MethodCap*1000000) {
		t.Errorf("lone method: %v %d", s.TargetShare, s.Target)
	}
	if !strings.Contains(strings.Join(p.Notes, "\n"), "stays cash") {
		t.Errorf("notes: %v", p.Notes)
	}
}

func TestPortfolioGraduatedSplit(t *testing.T) {
	withMethods(t, []Method{{ID: "carry", Enabled: true}, {ID: "gear", Enabled: true}, {ID: "recipes", Enabled: true}})
	var lots []Lot
	// carry: 25 finished listings over 5 days, +10g on 100 gold-days (0.1/day), recent.
	lots = append(lots, sold("carry", 1, 25, 100000, 100, 5, 1))
	// gear: proven, +3g on 100 gold-days (0.03/day).
	lots = append(lots, sold("gear", 2, 30, 30000, 100, 6, 2))
	// recipes: proven, but lost money in the last 7 days → demoted.
	lots = append(lots, sold("recipes", 3, 30, 50000, 50, 20, 15)) // old profit, outside the window
	lots = append(lots, sold("recipes", 4, 5, -20000, 10, 2, 1))   // recent loss
	p := computePortfolio(PortfolioInput{Now: tnow, Ledger: &Ledger{Lots: lots}, Holdings: gold(1000), Market: Market{}})
	if p.NoneGraduated {
		t.Fatal("carry and gear graduated")
	}
	carry, gear, rec := stat(p, "carry"), stat(p, "gear"), stat(p, "recipes")
	if carry.State != "graduated" || gear.State != "graduated" || rec.State != "demoted" {
		t.Fatalf("states %s %s %s", carry.State, gear.State, rec.State)
	}
	if rec.Return7d == nil || *rec.Return7d >= 0 {
		t.Errorf("recipes 7-day return %v", rec.Return7d)
	}
	// The experiment slice goes to recipes (demoted) alone.
	if rec.TargetShare != ExperimentSlice {
		t.Errorf("experiment share %v", rec.TargetShare)
	}
	// The proven slice (what the buffer and the experiments leave) splits by
	// return 0.1 : 0.03, under the cap.
	if math.Abs(carry.TargetShare-ProvenSlice*0.1/0.13) > 0.001 || math.Abs(gear.TargetShare-ProvenSlice*0.03/0.13) > 0.001 {
		t.Errorf("proven shares carry %v gear %v", carry.TargetShare, gear.TargetShare)
	}
}

func TestWaterFill(t *testing.T) {
	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }
	got := waterFill([]float64{1, 1, 1}, 0.85, 0.5)
	for _, g := range got {
		if !near(g, 0.85/3) {
			t.Errorf("even: %v", got)
		}
	}
	got = waterFill([]float64{0.9, 0.1}, 0.85, 0.5)
	if !near(got[0], 0.5) || !near(got[1], 0.35) {
		t.Errorf("capped: %v", got)
	}
	// One proven method: capped, the rest is cash.
	got = waterFill([]float64{0.2}, 0.85, 0.5)
	if !near(got[0], 0.5) {
		t.Errorf("single: %v", got)
	}
	got = waterFill([]float64{0, 0}, 0.85, 0.5)
	if !near(got[0], 0.425) || !near(got[1], 0.425) {
		t.Errorf("zero weights split evenly: %v", got)
	}
}

func TestPortfolioLocationsAndUnmanaged(t *testing.T) {
	withMethods(t, []Method{{ID: "carry", Enabled: true}})
	// carry bought 10 at 50c: 4 listed, 6 held. The snapshot has 3 in bags,
	// 2 in the bank, 4 listed, and 5 more in mail no lot accounts for, plus
	// an own-stock lot valued at the floor.
	l := lot("carry", 7, 10, 50, 1, 0.1)
	l.Listed, l.Held, l.Listings = 4, 6, 1
	own := lot(unmanaged, 8, 2, 0, 1, 0.1)
	own.OwnStock, own.Held, own.Realised, own.Sold, own.Listings = true, 2, 500, 1, 1
	hs := gold(10)
	add := func(loc string, id, n int, house *int) {
		hs = append(hs, Holding{Character: BankAlt, Location: loc, ItemID: ref(id), Key: ref(itoa(id) + ":"), Count: ref(n), House: house, Status: ref("active")})
	}
	add("bags", 7, 3, nil)
	add("bank", 7, 2, nil)
	add("auction", 7, 4, ref(116))
	add("mail", 7, 5, nil)
	add("bags", 8, 2, nil)
	mkt := Market{"7": {116: {Floor: 80}}, "8": {110: {Floor: 300}, 116: {Floor: 200}}}
	p := computePortfolio(PortfolioInput{Now: tnow, Ledger: &Ledger{Lots: []Lot{l, own}}, Holdings: hs, Market: mkt})
	c := stat(p, "carry")
	want := map[string]int64{"auction": 200, "bags": 150, "bank": 100, "mail": 50}
	for k, v := range want {
		if c.AtCost[k] != v {
			t.Errorf("carry %s = %d, want %d (%+v)", k, c.AtCost[k], v, c.AtCost)
		}
	}
	u := p.Unmanaged
	// Own stock: 2 at the lower floor 200; the 4 mail units left over at 80.
	if u.AtCost["bags"] != 400 || u.AtCost["mail"] != 4*80 || u.ValuedAtMkt != 400+320 {
		t.Errorf("unmanaged %+v (market %d)", u.AtCost, u.ValuedAtMkt)
	}
	// Own stock has no cost basis: no return figure from it.
	if u.Return7d != nil || u.ReturnAll != nil || u.OwnStockLots != 1 || u.RealisedAll != 0 || retText(u) != "n/a (own stock, no cost basis)" {
		t.Errorf("own-stock return: %v %v %d %q", u.Return7d, u.ReturnAll, u.OwnStockLots, retText(u))
	}
}

func TestPortfolioNoHoldings(t *testing.T) {
	withMethods(t, []Method{{ID: "carry", Enabled: true}})
	p := computePortfolio(PortfolioInput{Now: tnow, Ledger: &Ledger{}, Market: Market{}})
	if p.FreeGold != nil || p.Deployable != nil || p.HoldingsKnown {
		t.Errorf("free %v deployable %v", p.FreeGold, p.Deployable)
	}
	if s := stat(p, "carry"); s.TargetShare != MethodCap || s.Target != 0 || s.Gap != 0 {
		t.Errorf("shares without gold: %+v", s)
	}
	// --cap stands in for the gold.
	p = computePortfolio(PortfolioInput{Now: tnow, Ledger: &Ledger{}, Market: Market{}, AssumeDeployable: ref(int64(90000))})
	if p.FreeGold == nil || *p.FreeGold != 120000 || *p.Deployable != 90000 || stat(p, "carry").Gap != 54000 {
		t.Errorf("assumed gold: %+v", p)
	}
}

func TestDeployable(t *testing.T) {
	if b, d := deployable(1000, 20000); b != 5000 || *d != 0 {
		t.Errorf("floor at 0: buffer %d deployable %d", b, *d)
	}
	if b, d := deployable(50000, 100000); b != 25000 || *d != 25000 {
		t.Errorf("buffer %d deployable %d", b, *d)
	}
}

// The bank alt's first day (2026-12-03 05:44 to 12-04 06:07 UTC): lots that
// were cancelled to reprice and relisted. A finished listing is one that
// ended in a sale or expiry, as the ledger counts it; a post wholly
// cancelled is not one. The return per gold-day is realised ÷ gold-days of
// cost: 24.6g on 25.1 gold-days is 98%/day, right for trades that sell
// within hours, and the note says the window is a day long.
func TestStatusFinishedAndShortLedger(t *testing.T) {
	withMethods(t, []Method{{ID: "carry", Enabled: true}})
	// 40 Briny Seafood Stew: posted, all 40 cancelled, reposted, all sold.
	l := lot("carry", 274971, 40, 1150, 1, 0.1)
	l.Listings, l.Sold, l.Cancelled, l.Realised, l.GoldDays, l.Status = 2, 40, 40, 10471, 0.33, "sold"
	p := computePortfolio(PortfolioInput{Now: tnow, Ledger: &Ledger{Lots: []Lot{l}}, Holdings: gold(10), Market: Market{}})
	if s := stat(p, "carry"); s.Finished != 2 {
		t.Errorf("without the ledger's count: %d", s.Finished)
	}
	l.Finished = ref(1)
	p = computePortfolio(PortfolioInput{Now: tnow, Ledger: &Ledger{Lots: []Lot{l}}, Holdings: gold(10), Market: Market{}})
	s := stat(p, "carry")
	if s.Finished != 1 || s.Days != 0.9 {
		t.Errorf("finished %d days %v", s.Finished, s.Days)
	}
	if s.Return7d == nil || *s.Return7d != round3(1.0471/0.33) || !strings.Contains(retText(s), "on 0.3 gold-days") {
		t.Errorf("return %v %q", s.Return7d, retText(s))
	}
	if p.LedgerFrom == nil || !strings.Contains(strings.Join(p.Notes, "\n"), "ledger starts 2026-12-09 06:00 UTC, 1.0 days ago") {
		t.Errorf("notes %v", p.Notes)
	}
}
