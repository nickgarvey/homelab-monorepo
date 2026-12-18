package main

import (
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
	// 1.12s vendor sell, 24h on Blackwater: 3x for a single auction, the
	// faction rate for a commodity.
	if d := depositFor(112, HouseBlackwater, 24, true); d != 67 {
		t.Errorf("commodity deposit = %d", d)
	}
	if d := depositFor(112, HouseBlackwater, 24, false); d != 336 {
		t.Errorf("deposit = %d", d)
	}
	if d := depositFor(0, HouseBlackwater, 8, true); d != 1 {
		t.Errorf("minimum deposit = %d", d)
	}
	if d := depositFor(1000, HouseAlliance, 8, false); d != 200 {
		t.Errorf("faction 8h deposit = %d", d)
	}
}

// withDemandShare pins DemandShare for a test whose numbers were worked out
// at that share.
func withDemandShare(t *testing.T, share float64) {
	old := DemandShare
	DemandShare = share
	t.Cleanup(func() { DemandShare = old })
}

func TestSizing(t *testing.T) {
	withDemandShare(t, 0.30)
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
	// At the 0.45 trial share the same stew's cap is 34, 16 more to buy.
	DemandShare = 0.45
	if capN, size := sizeCap(bpi, 18); capN != 34 || size != 16 {
		t.Errorf("sizeCap at 0.45 = %d, %d", capN, size)
	}
	DemandShare = 0.30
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
	withDemandShare(t, 0.30)
	// Goblin Rocket Fuel: 1500 buys over 116 hours, 103 per 8h horizon → cap 31.
	p, d := evalCarry(row(9061, "Goblin Rocket Fuel", 2399, 1400, 0), params, nil, 0)
	if d != nil {
		t.Fatalf("GRF dropped: %s", d.Reason)
	}
	if p.Qty != 31 || p.ListPrice != 2399 || p.BuyLimit != 1853 || p.NetUnit != 2039-(30*1400+1450)/31 {
		t.Errorf("GRF pick: %+v", p)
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

	// Aquadynamic Fish Attractor: Old Man Heming sells it in Booty Bay, and
	// 116 still buys it over his price: a flag, not a drop.
	r = row(6533, "Aquadynamic Fish Attractor", 2000, 500, 0)
	r.Vendors = []Vendor{{NPC: "Old Man Heming", Subname: "Fisherman", Spawns: []Spawn{{1434, 274, 772}}}}
	if p, d := evalCarry(r, params, nil, 0); d != nil || !strings.Contains(strings.Join(p.Flags, "; "), "Booty Bay") {
		t.Errorf("vendor flag: %+v %+v", p, d)
	}

	// Camp Chair: pays only at a price that jumped in the last day.
	r = row(279979, "Camp Chair", 1200, 700, 0)
	r.Days = []DayFloor{{"2026-11-30", 500}, {"2026-12-01", 520}, {"2026-12-02", 511}, {"2026-12-03", 1200}}
	if _, d := evalCarry(r, params, nil, 0); d == nil || !strings.Contains(d.Reason, "jumped") {
		t.Errorf("jump rule: %+v", d)
	}
	// A jumped item that still pays is listed at the earlier floor.
	r.SrcLadder = []Level{{200, 50}}
	if p, d := evalCarry(r, params, nil, 0); d != nil || p.ListPrice != 511 {
		t.Errorf("jumped but paying: %+v %+v", p, d)
	}

	// Swiftstrike Steak: the user sold 18 of 58 (cancels to reprice left
	// out). A poor record doesn't drop it; only one that doesn't sell does.
	own := &OwnStats{HouseKnown: true, Posts: map[int]int{HouseBlackwater: 9}, Sold: map[int]int{HouseBlackwater: 18},
		Expired: map[int]int{HouseBlackwater: 40}, Cancelled: map[int]int{HouseBlackwater: 13}, Listed: map[int]int{}}
	if _, d := evalCarry(row(250072, "Swiftstrike Steak", 2000, 800, 10), params, own, 0); d != nil && strings.Contains(d.Reason, "own sell-through") {
		t.Errorf("poor record dropped: %+v", d)
	}
	// Greater Mystic Essence, 2026-12-14: 0 of 56 sold on 116.
	own.Sold[HouseBlackwater], own.Expired[HouseBlackwater] = 0, 56
	if _, d := evalCarry(row(250072, "Swiftstrike Steak", 2000, 800, 10), params, own, 0); d == nil || !strings.Contains(d.Reason, "0 of 56") {
		t.Errorf("dead record: %+v", d)
	}

	// A big deposit against a thin margin: break-even too high.
	if _, d := evalCarry(row(10560, "Unstable Trigger", 3000, 2000, 5000), params, nil, 0); d == nil || !strings.Contains(d.Reason, "break-even") {
		t.Errorf("break-even rule: %+v", d)
	}

	// A floor that doubled within the settle window.
	r = row(12359, "Thorium Bar", 1843, 900, 0)
	r.SettledMax = 4444
	if _, d := evalCarry(r, params, nil, 0); d == nil || !strings.Contains(d.Reason, "unsettled") {
		t.Errorf("unsettled floor: %+v", d)
	}

	// Thin demand is kept, and flagged.
	r = row(13893, "Large Raw Mightfish", 3000, 1420, 15)
	r.Fills, r.FillHours = 2, 2
	if p, d := evalCarry(r, params, nil, 0); d != nil || !strings.Contains(strings.Join(p.Flags, "; "), "thin demand") {
		t.Errorf("thin demand: %+v %+v", p, d)
	}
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
	withDemandShare(t, 0.30)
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
	if !p.Probe || p.Qty != 5 || p.PSellSource != "market" {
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
	// No fill on the destination over the lookback: no probe (ProbeMinFills).
	r = thin()
	r.Buys, r.Fills, r.FillHours, r.WindowBuys, r.WindowFills = 0, 0, 0, 0, 0
	if _, d := evalCarry(r, params, nil, 0); d == nil || !strings.Contains(d.Reason, "probe: 0 fills") {
		t.Errorf("no-fill probe: %+v", d)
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
	// With a fit at the house, the fit is p; the own record still sizes it.
	hp.Fits = map[int]MarketFit{HouseBlackwater: {OK: true, A: 0.5, B: 0.1}}
	p, d = evalCarry(thin(), hp, good, 0)
	if d != nil || p.Qty != 5 || p.PSellSource != "market fit" || p.Evidence.OwnSellThrough == nil {
		t.Errorf("own-good with fit: %+v %+v", p, d)
	}
	hp.Fits = nil
	// An own record that counts but sells under OwnPoor: no more probes.
	weak := &OwnStats{HouseKnown: true, Posts: map[int]int{HouseBlackwater: 3}, Sold: map[int]int{HouseBlackwater: 1},
		Expired: map[int]int{HouseBlackwater: 4}, Cancelled: map[int]int{}, Listed: map[int]int{}}
	if _, d := evalCarry(thin(), params, weak, 0); d == nil || !strings.Contains(d.Reason, "too few real buys") {
		t.Errorf("own-weak: %+v", d)
	}
}

func TestEvalCarryLimit(t *testing.T) {
	limited := func(maxCount, carried int) CarryRow {
		r := row(18640, "Happy Fun Rock", 2399, 1400, 0)
		r.MaxCount, r.Carried = maxCount, carried
		return r
	}
	if p, d := evalCarry(limited(8, 0), params, nil, 0); d != nil || p.Qty != 8 || !strings.Contains(strings.Join(p.Flags, "; "), "carry limit 8") {
		t.Errorf("capped: %+v %+v", p, d)
	}
	// Units in bags, bank or mail use up the limit.
	if p, d := evalCarry(limited(8, 2), params, nil, 2); d != nil || p.Qty != 6 {
		t.Errorf("capped with 2 held: %+v %+v", p, d)
	}
	if _, d := evalCarry(limited(4, 4), params, nil, 4); d == nil || !strings.Contains(d.Reason, "carry limit 4, 4 already held") {
		t.Errorf("at the limit: %+v", d)
	}
	// A probe neither starts nor grows past the limit.
	probe := func(maxCount int) CarryRow {
		r := limited(maxCount, 0)
		r.Buys, r.Fills, r.FillHours, r.WindowBuys, r.WindowFills = 3, 1, 1, 1, 1
		r.SrcLadder = []Level{{1838, 30}} // needs 18 units to clear 35s
		return r
	}
	if _, d := evalCarry(probe(ProbeUnits-1), params, nil, 0); d == nil || !strings.Contains(d.Reason, "probe: carry limit") {
		t.Errorf("probe over the limit: %+v", d)
	}
	if _, d := evalCarry(probe(10), params, nil, 0); d == nil || !strings.Contains(d.Reason, "probe: 10 units net") {
		t.Errorf("probe grown past the limit: %+v", d)
	}
}

func TestCarriedStock(t *testing.T) {
	ip := func(i int) *int { return &i }
	got := carriedStock([]Holding{
		{Character: BankAlt, Location: "bags", ItemID: ip(1), Count: ip(2)},
		{Character: BankAlt, Location: "mail", ItemID: ip(1), Count: ip(3)},
		{Character: BankAlt, Location: "auction", ItemID: ip(1), Count: ip(4)},
		{Character: "Someone Else", Location: "bags", ItemID: ip(1), Count: ip(5)},
	})
	if got[1] != 5 {
		t.Errorf("carriedStock = %v", got)
	}
}
