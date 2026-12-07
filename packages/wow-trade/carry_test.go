package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestWalkLadder(t *testing.T) {
	l := []Level{{100, 5}, {120, 10}, {200, 50}}
	cases := []struct {
		max             int
		maxUnit, budget int64
		qty             int
		cost, limit     int64
	}{
		{8, 1000, 0, 8, 5*100 + 3*120, 120},
		{100, 150, 0, 15, 500 + 1200, 120}, // stops at the unit limit
		{100, 1000, 1000, 9, 500 + 4*120, 120},
		{3, 50, 0, 0, 0, 0},
	}
	for _, c := range cases {
		q, cost, lim := walkLadder(l, c.max, c.maxUnit, c.budget)
		if q != c.qty || cost != c.cost || lim != c.limit {
			t.Errorf("walkLadder(%d, %d, %d) = %d, %d, %d; want %d, %d, %d", c.max, c.maxUnit, c.budget, q, cost, lim, c.qty, c.cost, c.limit)
		}
	}
}

func TestBreakEvenAndDeposit(t *testing.T) {
	if got := breakEven(100, 300); got != 0.25 {
		t.Errorf("breakEven = %v", got)
	}
	if breakEven(0, 10) != 0 || breakEven(5, 0) != 1 {
		t.Error("breakEven edges")
	}
	// White Spider Meat: 1.12s vendor sell, 24h on Blackwater = 3x.
	if d := depositFor(112, HouseBlackwater, 24); d != 336 {
		t.Errorf("deposit = %d", d)
	}
	if d := depositFor(0, HouseBlackwater, 8); d != 1 {
		t.Errorf("minimum deposit = %d", d)
	}
	if d := depositFor(1000, HouseAlliance, 8); d != 200 {
		t.Errorf("faction 8h deposit = %d", d)
	}
}

func TestSizing(t *testing.T) {
	// 386 buys in the window's hours over 40 hourly pairs of an 8h window = 5 days.
	bpi, days := perInterval(386, 40, 8)
	if days != 5 || bpi != 77.2 {
		t.Fatalf("perInterval = %v, %v", bpi, days)
	}
	// Briny Seafood Stew on 2026-12-03: ~18 of the cap already listed.
	capN, size := sizeCap(bpi, 18)
	if capN != 23 || size != 5 {
		t.Errorf("sizeCap = %d, %d", capN, size)
	}
	if h := listingHours(time.Date(2026, 12, 4, 22, 30, 0, 0, time.UTC), 8); len(h) != 8 || h[0] != 22 || h[2] != 0 || h[7] != 5 {
		t.Errorf("listingHours wraps: %v", h)
	}
	if h := listingHours(time.Now(), 24); len(h) != 24 {
		t.Errorf("24h window: %v", h)
	}
}

func TestVendorRule(t *testing.T) {
	heming := Vendor{NPC: "Old Man Heming", Subname: "Fisherman", Spawns: []Spawn{{1434, 274, 772}}}
	if why, _ := vendorVerdict([]Vendor{heming}, HouseBlackwater); !strings.Contains(why, "Booty Bay") {
		t.Errorf("Booty Bay vendor: %q", why)
	}
	reagent := Vendor{NPC: "Kyra Boucher", Subname: "Reagent Vendor", Spawns: []Spawn{{1429, 500, 500}}}
	if why, _ := vendorVerdict([]Vendor{reagent}, HouseBlackwater); !strings.Contains(why, "reagent") {
		t.Errorf("reagent vendor: %q", why)
	}
	graphed := Vendor{NPC: "Mister Graphed, Agent of the Black Market", Subname: "Reagents", Spawns: []Spawn{{1434, 280, 760}}}
	if why, else_ := vendorVerdict([]Vendor{graphed}, HouseBlackwater); why != "" || len(else_) != 0 {
		t.Errorf("Mister Graphed counted: %q %v", why, else_)
	}
	faire := Vendor{NPC: "Lhara", Subname: "Darkmoon Faire Exotic Goods", Spawns: []Spawn{{1429, 400, 800}}}
	why, elsewhere := vendorVerdict([]Vendor{faire}, HouseBlackwater)
	if why != "" || len(elsewhere) != 1 {
		t.Errorf("vendor elsewhere: %q %v", why, elsewhere)
	}
}

func TestPriorFloor(t *testing.T) {
	days := []DayFloor{{"2026-11-29", 3390}, {"2026-11-30", 2278}, {"2026-12-01", 1949}, {"2026-12-02", 3027}, {"2026-12-03", 2545}}
	p, n := priorFloor(days, time.Date(2026, 12, 3, 5, 0, 0, 0, time.UTC))
	if n != 4 || p != (2278+3027)/2 {
		t.Errorf("priorFloor = %d, %d", p, n)
	}
	if _, n := priorFloor(days[:1], time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)); n != 0 {
		t.Error("no earlier days")
	}
}

// row builds a carry row from tonight's (2026-12-03 evening) shapes: a
// steady floor with real buys in the listing window, cheap on 110.
func row(id int, name string, floor, src int64, vendorSell int64) CarryRow {
	return CarryRow{
		ItemID: id, Name: name, VendorSell: vendorSell,
		SettledMin: floor, SettledMax: floor * 11 / 10, NowFloor: floor, SettledHours: 24,
		Buys: 1500, Fills: 66, FillHours: 66, WindowBuys: 386, WindowFills: 19, Pairs: 116, WindowPairs: 40,
		Days:      []DayFloor{{"2026-11-30", floor}, {"2026-12-01", floor}, {"2026-12-02", floor}, {"2026-12-03", floor}},
		SrcLadder: []Level{{src, 30}, {src + 50, 100}},
		DstLadder: []Level{{floor, 40}},
	}
}

var params = CarryParams{Src: HouseAlliance, Dst: HouseBlackwater, IntervalH: 8, HorizonH: 8,
	SettleStart: time.Date(2026, 12, 3, 5, 0, 0, 0, time.UTC), Hours: listingHours(time.Date(2026, 12, 4, 6, 0, 0, 0, time.UTC), 8)}

func TestEvalCarryTonight(t *testing.T) {
	// Goblin Rocket Fuel: 1500 buys over 116 hours, 103 per 8h horizon → cap 31.
	p, d := evalCarry(row(9061, "Goblin Rocket Fuel", 2399, 1400, 0), params, nil, 0)
	if d != nil {
		t.Fatalf("GRF dropped: %s", d.Reason)
	}
	if p.Qty != 31 || p.ListPrice != 2399 || p.BuyLimit != 1853 || p.NetUnit != 2039-(30*1400+1450)/31 {
		t.Errorf("GRF pick: %+v", p)
	}
	if p.Tier != "conservative" {
		t.Errorf("GRF tier %s", p.Tier)
	}
	// The buy limit is the most a unit may cost: 20s 39c net after the cut,
	// 10% ROI → 18s 53c, not the 14s seen.
	// Units held unlisted count against the cap like listed ones.
	if p, _ := evalCarry(row(9061, "Goblin Rocket Fuel", 2399, 1400, 0), params, nil, 15); p == nil || p.Qty != 16 {
		t.Errorf("15 held: %+v", p)
	}
	// With 26 held, 5 more net 31s 95c: under the 35s a line must flow.
	if _, d := evalCarry(row(9061, "Goblin Rocket Fuel", 2399, 1400, 0), params, nil, 26); d == nil || !strings.Contains(d.Reason, "the line nets") {
		t.Errorf("26 held: %+v", d)
	}

	// The same with 31 already listed: nothing more to buy.
	if _, d := evalCarry(row(9061, "Goblin Rocket Fuel", 2399, 1400, 0), params, nil, 31); d == nil || !strings.Contains(d.Reason, "already listed") {
		t.Errorf("listed units not taken off the cap: %+v", d)
	}

	// The same item graded grey is dropped whatever its margin.
	r := row(9061, "Goblin Rocket Fuel", 2399, 1400, 0)
	r.Quality = "POOR"
	if p, d := evalCarry(r, params, nil, 0); p != nil || d == nil || d.Reason != "poor quality" {
		t.Errorf("grey item: %+v %+v", p, d)
	}

	// Aquadynamic Fish Attractor: Old Man Heming sells it in Booty Bay.
	r = row(6533, "Aquadynamic Fish Attractor", 2000, 500, 0)
	r.Vendors = []Vendor{{NPC: "Old Man Heming", Subname: "Fisherman", Spawns: []Spawn{{1434, 274, 772}}}}
	if _, d := evalCarry(r, params, nil, 0); d == nil || !strings.Contains(d.Reason, "Booty Bay") {
		t.Errorf("vendor rule: %+v", d)
	}

	// Camp Chair: pays only at a price that jumped in the last day.
	r = row(279979, "Camp Chair", 1200, 700, 0)
	r.Days = []DayFloor{{"2026-11-30", 500}, {"2026-12-01", 520}, {"2026-12-02", 511}, {"2026-12-03", 1200}}
	if _, d := evalCarry(r, params, nil, 0); d == nil || !strings.Contains(d.Reason, "jumped") {
		t.Errorf("jump rule: %+v", d)
	}
	// A jumped item that still pays is listed at the earlier floor.
	r.SrcLadder = []Level{{200, 50}}
	if p, d := evalCarry(r, params, nil, 0); d != nil || p.ListPrice != 511 || p.Tier == "conservative" {
		t.Errorf("jumped but paying: %+v %+v", p, d)
	}

	// Swiftstrike Steak: the user sold 18 of 58 (cancels to reprice left out).
	own := &OwnStats{HouseKnown: true, Posts: map[int]int{HouseBlackwater: 9}, Sold: map[int]int{HouseBlackwater: 18},
		Expired: map[int]int{HouseBlackwater: 40}, Cancelled: map[int]int{HouseBlackwater: 13}, Listed: map[int]int{}}
	if _, d := evalCarry(row(250072, "Swiftstrike Steak", 2000, 800, 10), params, own, 0); d == nil || !strings.Contains(d.Reason, "18 of 58") {
		t.Errorf("own sell-through: %+v", d)
	}

	// A big deposit against a thin margin: break-even too high.
	if _, d := evalCarry(row(10560, "Unstable Trigger", 3000, 2000, 1000), params, nil, 0); d == nil || !strings.Contains(d.Reason, "break-even") {
		t.Errorf("break-even rule: %+v", d)
	}

	// A floor that doubled within the settle window.
	r = row(12359, "Thorium Bar", 1843, 900, 0)
	r.SettledMax = 4444
	if _, d := evalCarry(r, params, nil, 0); d == nil || !strings.Contains(d.Reason, "unsettled") {
		t.Errorf("unsettled floor: %+v", d)
	}

	// Thin demand goes to the high-risk table only.
	r = row(13893, "Large Raw Mightfish", 3000, 1420, 15)
	r.Fills, r.FillHours = 2, 2
	if p, d := evalCarry(r, params, nil, 0); d != nil || p.Tier != "high" {
		t.Errorf("thin demand: %+v %+v", p, d)
	}
}

// tierPick is a carry pick on 110 → 116 with one price level on the source.
func tierPick(id int, tier string, qty int, buy, list int64, p float64, deposit int64) *Pick {
	return &Pick{Method: "carry", ItemID: id, Name: fmt.Sprint(id), BuyHouse: HouseAlliance, SellHouse: HouseBlackwater,
		BuyLimit: buy, Qty: qty, Cost: buy * int64(qty), ListPrice: list, DepositUnit: deposit, PSell: p, Listings: 12,
		Tier: tier, ladder: []Level{{buy, int64(qty)}}, cut: cut(HouseBlackwater)}
}

func TestPlanTier(t *testing.T) {
	// The shape of 2026-12-04's tables, where high risk netted 8g 54s against
	// balanced's 14g 22s: ranked by total net, Thorium Bar (139 units, no
	// chance of selling) and Vulture Gizzard took 35g of the 37g first.
	thorium := tierPick(1, "high", 139, 1390, 1996, 0, 150)
	gizzard := tierPick(2, "high", 8, 19500, 27840, 1, 1)
	rage := tierPick(3, "high", 8, 64, 999, 0.03, 8)
	stew := tierPick(4, "balanced", 64, 1070, 1650, 0.92, 3)
	weight := tierPick(5, "balanced", 54, 455, 799, 1, 10)
	rack := tierPick(6, "conservative", 21, 945, 1430, 1, 1)
	steak := tierPick(7, "conservative", 18, 2200, 3498, 0.56, 10)
	pricey := tierPick(8, "conservative", 6, 15000, 25000, 1, 1) // over 1g a unit: still conservative
	picks := []*Pick{thorium, gizzard, rage, stew, weight, rack, steak, pricey}
	budget := int64(372523)

	tables := map[string]TierPlan{}
	for _, tier := range []string{"high", "balanced", "conservative"} {
		tp := planTier(picks, tier, budget)
		tables[tier] = tp
		if tp.Investment > budget {
			t.Errorf("%s: invests %d over the budget %d", tier, tp.Investment, budget)
		}
		for i, row := range tp.Rows {
			if row.ItemID == 1 {
				t.Errorf("%s: holds Thorium Bar, which expects a loss", tier)
			}
			if s := row.Cost + int64(row.Qty)*row.pick.DepositUnit; s > int64(float64(budget)*TierMaxShare) {
				t.Errorf("%s: %s spends %d, over %v of the budget", tier, row.Name, s, TierMaxShare)
			}
			if i > 0 {
				prev := tp.Rows[i-1]
				if float64(row.Expected)/float64(row.Cost) > 1.5*float64(prev.Expected)/float64(prev.Cost) {
					t.Errorf("%s: %s ranked after %s, which expects much less per gold", tier, row.Name, prev.Name)
				}
			}
		}
	}
	if !(tables["high"].Expected >= tables["balanced"].Expected && tables["balanced"].Expected >= tables["conservative"].Expected) {
		t.Errorf("a riskier table expects less: high %d, balanced %d, conservative %d",
			tables["high"].Expected, tables["balanced"].Expected, tables["conservative"].Expected)
	}
	for _, row := range tables["conservative"].Rows {
		if row.pick.Tier != "conservative" {
			t.Errorf("conservative table holds %s, a %s pick", row.Name, row.pick.Tier)
		}
	}
	if len(tables["conservative"].Rows) != 3 {
		t.Errorf("conservative rows %s, want 6, 7 and 8 (8 costs over 1g a unit)", rowIDs(tables["conservative"]))
	}

	// No budget: every pick that expects a profit, whole.
	if ids := rowIDs(planTier(picks, "high", 0)); strings.Contains(ids, "1 ") || !strings.Contains(ids, "2") {
		t.Errorf("unbudgeted high rows %s", ids)
	}
}

func rowIDs(tp TierPlan) string {
	var ids []int
	for _, r := range tp.Rows {
		ids = append(ids, r.ItemID)
	}
	return fmt.Sprint(ids)
}

func TestMoney(t *testing.T) {
	for c, want := range map[int64]string{0: "0c", 7: "7c", 1405: "14s 5c", 14400: "1g 44s", -250: "-2s 50c"} {
		if got := money(c); got != want {
			t.Errorf("money(%d) = %q, want %q", c, got, want)
		}
	}
}

func TestEvalCarryFactionAndNearJump(t *testing.T) {
	// Tough Condor Meat: needed by Chef Breanna's Alliance quest and the
	// Redridge Goulash recipe, which only an Alliance vendor and that quest
	// give. Alliance buyers have 110, so it sells poorly on 116.
	r := row(1080, "Tough Condor Meat", 1599, 1084, 0)
	r.DemandSide, r.UsesN = ref(1), 2
	r.Uses = []Use{{"quest", "Redridge Goulash", 1}, {"recipe", "Redridge Goulash", 1}}
	if _, d := evalCarry(r, params, nil, 0); d == nil || d.Reason != "demand is Alliance-only (quest Redridge Goulash, recipe Redridge Goulash)" {
		t.Errorf("faction-only: %+v", d)
	}
	// Lesser Bloodstone Ore: Favor for Krazek is given by a Booty Bay goblin
	// both factions can talk to.
	r = row(4278, "Lesser Bloodstone Ore", 2000, 800, 0)
	r.DemandSide, r.UsesN, r.Uses = ref(3), 1, []Use{{"quest", "Favor for Krazek", 3}}
	if _, d := evalCarry(r, params, nil, 0); d != nil {
		t.Errorf("neutral demand dropped: %s", d.Reason)
	}

	// Waylaid Crate: Journeyman Ingots: settled at 65s against 49s 50c
	// before, 1.31x, under the 1.35x jump limit but within 10% of it. The
	// buy limit comes from the earlier floor: 49s 50c x 0.85 - 1s 50c = 40s 57c.
	r = row(248706, "Waylaid Crate: Journeyman Ingots", 6500, 2600, 0)
	r.Days = []DayFloor{{"2026-11-30", 4950}, {"2026-12-01", 4950}, {"2026-12-02", 4950}, {"2026-12-03", 6500}}
	r.SrcLadder = []Level{{2600, 6}, {4200, 50}}
	p, d := evalCarry(r, params, nil, 0)
	if d != nil || p.BuyLimit != 4057 || p.Qty != 6 || p.ListPrice != 6500 || !strings.Contains(strings.Join(p.Flags, ","), "near the jump limit (1.31x)") {
		t.Fatalf("near jump: %+v %+v", p, d)
	}
	// Units at 42s pay at 65s but not at 49s 50c: dropped.
	r.SrcLadder = []Level{{4200, 50}}
	if _, d := evalCarry(r, params, nil, 0); d == nil || !strings.Contains(d.Reason, "pays only above its earlier floor") {
		t.Errorf("near jump, paying only now: %+v", d)
	}
	// Further from the limit (1.2x) the earlier floor is not asked.
	r.Days[3].Floor = 5940
	r.SettledMin, r.SettledMax, r.NowFloor = 5940, 5940, 5940
	if p, d := evalCarry(r, params, nil, 0); d != nil || p.BuyLimit != 4590 {
		t.Errorf("1.2x: %+v %+v", p, d)
	}
}

func TestHeldStock(t *testing.T) {
	i := func(n int) *int { return &n }
	b := func(v bool) *bool { return &v }
	active := "active"
	hs := []Holding{
		{Character: "Bankalt-Gur", Location: "auction", House: i(116), ItemID: i(9061), Count: i(5), Status: &active},
		{Character: "Bankalt-Gur", Location: "bags", ItemID: i(9061), Count: i(10)},
		{Character: "Bankalt-Gur", Location: "mail", ItemID: i(9061), Count: i(2)},
		{Character: "Bankalt-Gur", Location: "bags", ItemID: i(6948), Count: i(1), Bound: b(true)},
		{Character: "Fug-Gur", Location: "bags", ItemID: i(9061), Count: i(50)},
	}
	held := heldStock(hs)
	if held[[2]int{9061, 116}] != 17 || held[[2]int{9061, 110}] != 12 || held[[2]int{6948, 116}] != 0 {
		t.Errorf("%v", held)
	}
}

func TestCarryHorizon(t *testing.T) {
	// A 2h listing sized to a 24h horizon: 1500 buys over 116 hours is 310
	// a day, so the cap is 93, not 30% of the 2h window's buys; each unit
	// gets 12 listings.
	p2 := params
	p2.IntervalH, p2.HorizonH = 2, 24
	p2.Hours = listingHours(time.Date(2026, 12, 4, 6, 0, 0, 0, time.UTC), 2)
	r := row(9061, "Goblin Rocket Fuel", 2399, 1400, 0)
	r.SrcLadder = []Level{{1400, 200}}
	p, d := evalCarry(r, p2, nil, 0)
	if d != nil {
		t.Fatalf("dropped: %s", d.Reason)
	}
	if p.Evidence.Cap != 93 || p.Qty != 93 || p.Listings != 12 {
		t.Errorf("cap %d qty %d listings %d", p.Evidence.Cap, p.Qty, p.Listings)
	}
	// A horizon shorter than the interval is the interval.
	p2.HorizonH = 0
	if p, _ := evalCarry(r, p2, nil, 0); p == nil || p.Listings != 1 {
		t.Errorf("horizon under the interval: %+v", p)
	}
}

func TestHorizonOutcome(t *testing.T) {
	// p 50% over 2 listings: sells within them 75%; expires 0.5 + 0.25 times.
	if s, f := horizonOutcome(0.5, 2); s != 0.75 || f != 0.75 {
		t.Errorf("horizonOutcome(0.5, 2) = %v, %v", s, f)
	}
	// One listing is the old rule: p × net − (1 − p) × deposit.
	if e := expectedUnit(0.5, 1, 100, 10); e != 45 {
		t.Errorf("one listing: %v", e)
	}
	// Never sells: every listing loses its deposit.
	if e := expectedUnit(0, 12, 100, 10); e != -120 {
		t.Errorf("never sells: %v", e)
	}
}

func TestEvalCarryProbe(t *testing.T) {
	// Thin market demand, every price rule passed, no own record: a probe
	// of ProbeUnits or more: 7s 39c net a unit clears 35s at 5 units.
	thin := func() CarryRow {
		r := row(13442, "Mighty Rage Potion", 2399, 1300, 0)
		r.Buys, r.Fills, r.FillHours, r.WindowBuys, r.WindowFills = 3, 1, 1, 1, 1
		return r
	}
	p, d := evalCarry(thin(), params, nil, 0)
	if d != nil {
		t.Fatalf("dropped: %s", d.Reason)
	}
	if !p.Probe || p.Tier != "probe" || p.Qty != 5 || p.PSellSource != "market" {
		t.Errorf("probe: %+v", p)
	}
	// A thin margin grows the probe to clear 35s: 2s net a unit → 18 units.
	r := thin()
	r.SrcLadder = []Level{{1838, 30}}
	if p, d := evalCarry(r, params, nil, 0); d != nil || p.Qty != 18 || p.TotalNet < MinLineNet {
		t.Errorf("grown probe: %+v %+v", p, d)
	}
	// Under 35s even at ProbeMaxUnits (1s 50c net a unit, 30s at 20): dropped.
	r = thin()
	r.SettledMin, r.SettledMax, r.NowFloor, r.DstLadder = 500, 550, 500, []Level{{500, 40}}
	r.Days = []DayFloor{{"2026-11-30", 500}, {"2026-12-01", 500}, {"2026-12-02", 500}, {"2026-12-03", 500}}
	r.SrcLadder = []Level{{275, 30}}
	if _, d := evalCarry(r, params, nil, 0); d == nil || !strings.Contains(d.Reason, "probe") {
		t.Errorf("tiny probe: %+v", d)
	}
	// Already held or listed: the probe is still out, no new one.
	if _, d := evalCarry(thin(), params, nil, 2); d == nil || !strings.Contains(d.Reason, "too few real buys") {
		t.Errorf("held: %+v", d)
	}
	// Too few buys over the horizon alone (fills fine) is a probe too.
	r = thin()
	r.Fills, r.FillHours = 5, 5
	if p, d := evalCarry(r, params, nil, 0); d != nil || !p.Probe {
		t.Errorf("horizon-thin probe: %+v %+v", p, d)
	}

	// An own record that counts and sells: the demand rules give way, sized
	// from own sales (35 sold in 7 days → 5 per 24h), p own.
	good := &OwnStats{HouseKnown: true, Posts: map[int]int{HouseBlackwater: 4}, Sold: map[int]int{HouseBlackwater: 35},
		Expired: map[int]int{HouseBlackwater: 2}, Cancelled: map[int]int{}, Listed: map[int]int{}}
	hp := params
	hp.HorizonH = 24
	p, d = evalCarry(thin(), hp, good, 0)
	if d != nil {
		t.Fatalf("own-good dropped: %s", d.Reason)
	}
	if p.Probe || p.Qty != 5 || p.PSellSource != "own" {
		t.Errorf("own-good: %+v", p)
	}
	// An own record that counts but sells under OwnPoor: no more probes.
	weak := &OwnStats{HouseKnown: true, Posts: map[int]int{HouseBlackwater: 3}, Sold: map[int]int{HouseBlackwater: 1},
		Expired: map[int]int{HouseBlackwater: 4}, Cancelled: map[int]int{}, Listed: map[int]int{}}
	if _, d := evalCarry(thin(), params, weak, 0); d == nil || !strings.Contains(d.Reason, "too few real buys") {
		t.Errorf("own-weak: %+v", d)
	}
}
