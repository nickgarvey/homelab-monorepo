package main

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

// pick makes a carry-shaped pick of qty units at unit cost, listed at list
// on 116 (15% cut), with a deposit and a chance to sell.
func pick(method string, id, qty int, unit, list, dep int64, p float64) *Pick {
	net := int64(float64(list)*0.85) - unit
	return &Pick{Method: method, ItemID: id, Key: itoa(id), Name: "item " + itoa(id), BuyHouse: 110, SellHouse: 116,
		BuyLimit: unit, Qty: qty, Cost: unit * int64(qty), ListPrice: list, NetUnit: net, TotalNet: net * int64(qty),
		DepositUnit: dep, PSell: p, PSellSource: "market",
		ExpectedUnit: int64(p*float64(net) - (1-p)*float64(dep))}
}

func TestAllocatePlanOrderAndBudget(t *testing.T) {
	noLineMin(t)
	stats := []*MethodStat{
		{Method: "carry", Enabled: true, Gap: 3000},
		{Method: "gear", Enabled: true, Gap: 8000},     // most underweight: first
		{Method: "recipes", Enabled: false, Gap: 9000}, // disabled: never planned
	}
	picks := map[string][]*Pick{
		"carry": {
			pick("carry", 1, 10, 100, 200, 0, 1),   // 70 net on 100: 0.70/gold
			pick("carry", 2, 10, 100, 300, 0, 1),   // 155 on 100: 1.55/gold, first
			pick("carry", 3, 5, 100, 100, 50, 0.1), // loses in expectation: skipped
		},
		"gear": {pick("gear", 9, 1, 6000, 10000, 100, 0.5)},
	}
	plans, left := allocatePlan(stats, picks, 10000, nil)
	if len(plans) != 2 || plans[0].Method != "gear" || plans[1].Method != "carry" {
		t.Fatalf("order: %+v", plans)
	}
	gear, carry := plans[0], plans[1]
	// gear and carry share the 10000 by gap, 8000 : 3000: 7272 and 2727.
	// Neither can use more, so the second pass hands out nothing new and
	// 1900 stays cash.
	if gear.Budget != 7272 || gear.Spent != 6100 || len(gear.Items) != 1 {
		t.Errorf("gear: %+v", gear)
	}
	// carry takes the better pick first, then the other.
	if carry.Budget != 2727 || len(carry.Items) != 2 || carry.Items[0].ItemID != 2 || carry.Items[0].Qty != 10 ||
		carry.Items[1].ItemID != 1 || carry.Items[1].Qty != 10 {
		t.Errorf("carry: %+v", carry)
	}
	if left != 10000-6100-2000 {
		t.Errorf("left %d", left)
	}
}

func TestAllocatePlanEqualGapsSmallCap(t *testing.T) {
	noLineMin(t)
	// A small cap with equal gaps is split evenly, not all to the first method.
	stats := []*MethodStat{
		{Method: "carry", Enabled: true, Gap: 100000},
		{Method: "gear", Enabled: true, Gap: 100000},
		{Method: "recipes", Enabled: true, Gap: 100000},
	}
	picks := map[string][]*Pick{
		"carry":   {pick("carry", 1, 100, 100, 300, 0, 1)},
		"gear":    {pick("gear", 2, 100, 100, 300, 0, 1)},
		"recipes": {pick("recipes", 3, 100, 100, 300, 0, 1)},
	}
	plans, left := allocatePlan(stats, picks, 3000, nil)
	for _, mp := range plans {
		if mp.Spent != 1000 || len(mp.Items) != 1 || mp.Items[0].Qty != 10 {
			t.Errorf("%s: %+v", mp.Method, mp)
		}
	}
	if left != 0 {
		t.Errorf("left %d", left)
	}

	// What one method can't absorb goes to the others by their gaps: gear
	// has a single 2-unit pick (200), so its unused share is spread over
	// carry and recipes.
	picks["gear"] = []*Pick{pick("gear", 2, 2, 100, 300, 0, 1)}
	plans, left = allocatePlan(stats, picks, 3000, nil)
	got := map[string]int64{}
	for _, mp := range plans {
		got[mp.Method] = mp.Spent
	}
	if got["gear"] != 200 || got["carry"] != 1400 || got["recipes"] != 1400 || left != 0 {
		t.Errorf("second pass: %v left %d", got, left)
	}
}

func TestAllocatePlanCutsToFit(t *testing.T) {
	noLineMin(t)
	stats := []*MethodStat{{Method: "carry", Enabled: true, Gap: 1_000_000}}
	p := pick("carry", 1, 10, 100, 300, 10, 0.9)
	p.ladder = []Level{{100, 4}, {120, 20}}
	p.Cost, p.BuyLimit = 4*100+6*120, 120
	plans, left := allocatePlan(stats, map[string][]*Pick{"carry": {p}}, 690, nil)
	it := plans[0].Items
	// 5 units: 4 at 1s + 1 at 1s 20c = 520, deposits 50 → 570 ≤ 690; 6 would be 640 + 60.
	if len(it) != 1 || it[0].Qty != 5 || it[0].Cost != 520 || it[0].Deposits != 50 || !it[0].ReducedByCap || it[0].MaxUnit != 120 {
		t.Fatalf("items: %+v", it)
	}
	if left != 690-570 || !strings.Contains(plans[0].Note, "stays cash") {
		t.Errorf("left %d note %q", left, plans[0].Note)
	}
}

func TestAllocatePlanCapsAndGaps(t *testing.T) {
	noLineMin(t)
	// A method at or over its target gets nothing; an item goes to one method.
	stats := []*MethodStat{
		{Method: "carry", Enabled: true, Gap: 5000},
		{Method: "gear", Enabled: true, Gap: -10},
		{Method: "recipes", Enabled: true, Gap: 4000},
	}
	picks := map[string][]*Pick{
		"carry":   {pick("carry", 1, 10, 100, 300, 0, 1)},
		"gear":    {pick("gear", 2, 1, 100, 300, 0, 1)},
		"recipes": {pick("recipes", 1, 10, 100, 300, 0, 1), pick("recipes", 3, 2, 100, 300, 0, 1)},
	}
	plans, _ := allocatePlan(stats, picks, 100000, nil)
	byID := map[string]*MethodPlan{}
	for _, mp := range plans {
		byID[mp.Method] = mp
	}
	if len(byID["gear"].Items) != 0 || byID["gear"].Note != "at or over its target" {
		t.Errorf("gear: %+v", byID["gear"])
	}
	if r := byID["recipes"]; len(r.Items) != 1 || r.Items[0].ItemID != 3 {
		t.Errorf("recipes should skip item 1 taken by carry: %+v", r)
	}
	// A pick is never bought beyond its size cap, even with gold to spare.
	if c := byID["carry"]; c.Items[0].Qty != 10 || c.Spent != 1000 {
		t.Errorf("carry: %+v", c)
	}
}

func TestAllocatePlanNoLimit(t *testing.T) {
	noLineMin(t)
	stats := []*MethodStat{{Method: "carry", Enabled: true, Gap: 1 << 50}}
	plans, left := allocatePlan(stats, map[string][]*Pick{"carry": {pick("carry", 1, 10, 100, 300, 5, 1)}}, -1, nil)
	if plans[0].Budget != -1 || plans[0].Items[0].Qty != 10 || left != -1 {
		t.Errorf("%+v left %d", plans[0], left)
	}
}

func TestPlanName(t *testing.T) {
	now := time.Date(2026, 12, 4, 6, 45, 0, 0, time.UTC) // 10:45pm PST on Dec 3
	if got := planName(now); got != "Plan: Dec 3, 22:45" {
		t.Errorf("planName = %q", got)
	}
	morning := time.Date(2026, 12, 4, 17, 5, 0, 0, time.UTC) // 9:05am PST
	if got := planName(morning); got != "Plan: Dec 4, 09:05" {
		t.Errorf("planName (morning) = %q, want a zero-padded hour", got)
	}
}

// Lines go by expected profit whatever the method, a merged item's lines
// summed: item 1 (carry, 40+50), 4 (70+10), 2 (70), then 3 (a probe at a loss).
func TestBuyListTSV(t *testing.T) {
	got := buyListTSV([]PlanItem{
		{ItemID: 1, Key: "1", Name: `Odd "name"; x`, Method: "carry", Qty: 2, MaxUnit: 100, ListUnit: 300, Expected: 40, SellHouse: 116, BuyHouse: 110},
		{ItemID: 2, Key: "2:12745", Name: "B", Method: "gear", Qty: 1, MaxUnit: 50, ListUnit: 90, Expected: 70, SellHouse: 110, BuyHouse: 116},
		{ItemID: 1, Key: "1", Name: "A", Method: "carry", Qty: 3, MaxUnit: 120, ListUnit: 300, Expected: 50, SellHouse: 116, BuyHouse: 110},
		{ItemID: 3, Key: "3", Name: "C", Method: "recipes", Qty: 1, MaxUnit: 20, ListUnit: 99, Expected: -5, SellHouse: 116, BuyHouse: 110},
		{ItemID: 4, Key: "4:5", Name: "D of the Eagle", Method: "gear", Qty: 1, MaxUnit: 30, ListUnit: 60, Expected: 70, SellHouse: 116, BuyHouse: 110},
		{ItemID: 4, Key: "4:12", Name: "D of the Tiger", Method: "gear", Qty: 1, MaxUnit: 40, ListUnit: 70, Expected: 10, SellHouse: 116, BuyHouse: 110},
	})
	want := "# item id\tname\tqty\tmax buy\tlist (copper)\tsell house\tbuy house\tkey\n1\tOdd name, x\t5\t120\t300\t116\t110\t1\n4\tD of the Eagle\t2\t40\t60\t116\t110\t\n2\tB\t1\t50\t90\t110\t116\t2:12745\n3\tC\t1\t20\t99\t116\t110\t3\n"
	if got != want {
		t.Errorf("got %q", got)
	}
}

// The carry screen section lists every pick with its evidence, marks probes,
// and lists the drops; a plan item keeps its pick's flags and evidence for
// the plan record.
func TestPlanCarryScreen(t *testing.T) {
	a, _ := evalCarry(row(1, "A", 2399, 1400, 0), params, nil, 0)
	b := row(2, "B", 5000, 1000, 0)
	b.Fills, b.FillHours = 2, 2
	bp, _ := evalCarry(b, params, nil, 0)
	bp.Probe = true
	screen := &MethodReport{Method: "carry", Picks: []*Pick{a, bp},
		Dropped: []Dropped{{ItemID: 9, Name: "Z", Reason: "too few real buys", WindowBuys: 3}}}
	r := &PlanReport{Name: "Plan: Dec 3, 10:45pm", IntervalH: 8, Budget: 100000,
		Methods: []*MethodPlan{{Method: "carry", Screen: screen}}}
	var out strings.Builder
	writePlanMarkdown(&out, r)
	s := out.String()
	for _, want := range []string{"## Carry screen", "| A (1) |", "| B *probe* (2) |", "fills in", "- Z (9): too few real buys"} {
		if !strings.Contains(s, want) {
			t.Errorf("no %q in:\n%s", want, s)
		}
	}
	if strings.Contains(strings.ToLower(s), "tier") {
		t.Errorf("tiers in:\n%s", s)
	}
	it := planItemFromPick(bp, bp.Qty)
	if it.Evidence == nil || it.Evidence.Fills != 2 || !strings.Contains(strings.Join(it.Flags, "; "), "thin demand") {
		t.Errorf("plan item lost the evidence: %+v %+v", it.Evidence, it.Flags)
	}
}

// noLineMin turns the 35s line rule off for tests on copper-sized fixtures.
func noLineMin(t *testing.T) {
	old := MinLineNet
	MinLineNet = 0
	t.Cleanup(func() { MinLineNet = old })
}

func TestAllocatePlanLineMin(t *testing.T) {
	stats := []*MethodStat{{Method: "carry", Enabled: true, Gap: 1_000_000}}
	small := pick("carry", 1, 2, 1000, 3000, 1, 1) // 2 × 15s 50c = 31s: dropped
	big := pick("carry", 2, 25, 1000, 1500, 1, 1)  // 25 × 2s 75c = 68s 75c: kept
	plans, _ := allocatePlan(stats, map[string][]*Pick{"carry": {small, big}}, 1_000_000, nil)
	if it := plans[0].Items; len(it) != 1 || it[0].ItemID != 2 {
		t.Errorf("items: %+v", it)
	}
	// Cut down to fit a small budget, a line under 35s is skipped too.
	plans, _ = allocatePlan(stats, map[string][]*Pick{"carry": {big}}, 10_000, nil)
	if it := plans[0].Items; len(it) != 0 {
		t.Errorf("cut-down line kept: %+v", it)
	}
}

func TestAllocatePlanMaxGear(t *testing.T) {
	defer func(n int) { MaxGearPicks = n }(MaxGearPicks)
	MaxGearPicks = 1
	stats := []*MethodStat{{Method: "gear", Enabled: true, Gap: 1_000_000}}
	a := pick("gear", 1, 1, 1000, 10000, 1, 1)
	b := pick("gear", 2, 1, 1000, 20000, 1, 1) // better per gold
	plans, _ := allocatePlan(stats, map[string][]*Pick{"gear": {a, b}}, 1_000_000, nil)
	if it := plans[0].Items; len(it) != 1 || it[0].ItemID != 2 {
		t.Errorf("items: %+v", it)
	}
}

func TestAllocatePlanItemCap(t *testing.T) {
	noLineMin(t)
	stats := []*MethodStat{{Method: "carry", Enabled: true, Gap: 1_000_000}}
	// 10 units at 1000c with 10c deposits: 10,100c at full size.
	picks := map[string][]*Pick{"carry": {pick("carry", 1, 10, 1000, 3000, 10, 1), pick("carry", 2, 10, 1000, 3000, 10, 1)}}
	// Item 1 may take 5,000c more (4 units at 1,010c); item 2 nothing (already held to the cap).
	room := func(id int) int64 {
		if id == 1 {
			return 5000
		}
		return 0
	}
	plans, _ := allocatePlan(stats, picks, 1_000_000, room)
	it := plans[0].Items
	if len(it) != 1 || it[0].ItemID != 1 || it[0].Qty != 4 {
		t.Errorf("items: %+v", it)
	}
	// With no budget limit the cap still holds.
	plans, _ = allocatePlan(stats, picks, -1, room)
	if it := plans[0].Items; len(it) != 1 || it[0].Qty != 4 {
		t.Errorf("no budget: %+v", it)
	}
}

func TestPlanItemWait(t *testing.T) {
	p := pick("gear", 1, 1, 1000, 3000, 10, 0.5)
	now := planItemFromPick(p, 1)
	p.WaitH = HorizonH / 3 // 8h of a 24h horizon
	later := planItemFromPick(p, 1)
	if later.Expected != now.Expected || math.Abs(later.PerGold-now.PerGold*0.75) > 0.002 {
		t.Errorf("wait: per gold %v vs %v, expected %d vs %d", later.PerGold, now.PerGold, later.Expected, now.Expected)
	}
}

func TestAllocatePlanOverflowToGraduated(t *testing.T) {
	noLineMin(t)
	// gear (experimental) has a big gap but one small pick; carry
	// (graduated) is already over its target. What gear leaves goes to carry.
	stats := []*MethodStat{
		{Method: "carry", Enabled: true, State: "graduated", Gap: -500},
		{Method: "gear", Enabled: true, State: "experimental", Gap: 5000},
	}
	picks := map[string][]*Pick{
		"carry": {pick("carry", 1, 20, 100, 300, 0, 1), pick("carry", 2, 20, 100, 250, 0, 1)},
		"gear":  {pick("gear", 9, 1, 1000, 3000, 0, 1)},
	}
	plans, left := allocatePlan(stats, picks, 3000, nil)
	got := map[string]*MethodPlan{}
	for _, mp := range plans {
		got[mp.Method] = mp
	}
	if g := got["gear"]; g.Spent != 1000 || g.Overflow != 0 {
		t.Errorf("gear: %+v", g)
	}
	// carry: item 1 whole (2000), nothing left for item 2.
	if c := got["carry"]; c.Spent != 2000 || c.Overflow != 2000 || !strings.Contains(c.Note, "past its target") {
		t.Errorf("carry: %+v", c)
	}
	if left != 0 {
		t.Errorf("left %d", left)
	}

	// The item cap still holds in overflow: each carry item to 500.
	room := func(int) int64 { return 500 }
	plans, left = allocatePlan(stats, picks, 3000, room)
	for _, mp := range plans {
		got[mp.Method] = mp
	}
	if c := got["carry"]; c.Spent != 1000 || len(c.Items) != 2 {
		t.Errorf("carry with item cap: %+v", c)
	}
	if left != 3000-1000 { // gear's 1000 pick does not fit 500 either
		t.Errorf("left %d with item cap", left)
	}

	// With no graduated method the leftover stays cash.
	stats[0].State = "experimental"
	plans, left = allocatePlan(stats, picks, 3000, nil)
	for _, mp := range plans {
		got[mp.Method] = mp
	}
	if c := got["carry"]; c.Spent != 0 || c.Note != "at or over its target" {
		t.Errorf("experimental carry: %+v", c)
	}
	if left != 2000 {
		t.Errorf("left %d with nothing graduated", left)
	}
}

func TestAllocatePlanProbes(t *testing.T) {
	noLineMin(t)
	stats := []*MethodStat{{Method: "carry", Enabled: true, State: "graduated", Gap: 10000}}
	probe := func(id int, qty int, unit, list int64, buys int64) *Pick {
		p := pick("carry", id, qty, unit, list, 50, 0.05) // expects a loss: bought anyway
		p.Probe, p.Evidence.Buys = true, buys
		return p
	}
	picks := map[string][]*Pick{"carry": {
		pick("carry", 1, 100, 100, 300, 0, 1),
		probe(2, 3, 100, 200, 1), // 300 + 150 = 450: over the 400 epsilon
		probe(3, 3, 50, 200, 9),  // 150 + 150 = 300: most market buys, first
		probe(4, 1, 50, 200, 1),  // 50 + 50 = 100: fits what is left
	}}
	plans, _ := allocatePlan(stats, picks, 10000, nil)
	c := plans[0]
	if c.Epsilon != 400 || c.Probes != 400 {
		t.Errorf("epsilon %d probes %d", c.Epsilon, c.Probes)
	}
	var probes []int
	for _, it := range c.Items {
		if it.Probe {
			probes = append(probes, it.ItemID)
		}
	}
	if fmt.Sprint(probes) != "[3 4]" {
		t.Errorf("probes bought %v", probes)
	}
	// The normal pick takes the rest of the budget.
	if c.Spent != 10000 || c.Items[2].ItemID != 1 || c.Items[2].Qty != 96 {
		t.Errorf("spent %d: %+v", c.Spent, c.Items)
	}
}

// The buys get the posts the relists leave: a line not worth listing
// (postShortfall) goes first, then the worst by value per post past the room.
func TestTrimToPosts(t *testing.T) {
	carry := &MethodPlan{Method: "carry", Items: []PlanItem{
		// 20 units listed at 1g, bought at 20s: one post, 20 × (0.5 × (9500 − 2000) − 0.5 × 10).
		{Name: "Stack", Method: "carry", Qty: 20, ListUnit: 10000, Cost: 40000, Deposits: 200, PSell: 0.5, SellHouse: 116},
		// One cheap unit listed at 10s, bought at 5s, selling under half the time:
		// 0.4 × 350 − 0.6 × 5 = 1s 37c a post, under 50s.
		{Name: "Cheap", Method: "carry", Qty: 1, ListUnit: 1000, Cost: 500, Deposits: 5, PSell: 0.4, SellHouse: 116},
	}}
	gear := &MethodPlan{Method: "gear", Items: []PlanItem{
		// Two copies, two posts: 0.4 × (95000 − 20000) − 0.6 × 500 = 2g 97s each.
		{Name: "Boots", Method: "gear", Qty: 2, ListUnit: 100000, Cost: 40000, Deposits: 1000, PSell: 0.4, SellHouse: 110},
		// One copy, 0.3 × (47500 − 20000) − 0.7 × 500 = 79s 50c.
		{Name: "Belt", Method: "gear", Qty: 1, ListUnit: 50000, Cost: 20000, Deposits: 500, PSell: 0.3, SellHouse: 110},
	}}
	dropped := trimToPosts([]*MethodPlan{carry, gear}, 3, 8)
	names := func(mp *MethodPlan) string {
		var s []string
		for _, it := range mp.Items {
			s = append(s, it.Name)
		}
		return strings.Join(s, ",")
	}
	if names(carry) != "Stack" || names(gear) != "Boots" {
		t.Errorf("kept carry %q gear %q, want Stack and Boots", names(carry), names(gear))
	}
	if len(dropped) != 2 || !strings.Contains(strings.Join(dropped, "; "), "Cheap (carry): a post relisted for 24h expects") ||
		!strings.Contains(strings.Join(dropped, "; "), "Belt (gear): over the post budget") {
		t.Errorf("dropped %q", dropped)
	}
	if carry.Spent != 40200 || gear.Spent != 41000 {
		t.Errorf("spent carry %d gear %d", carry.Spent, gear.Spent)
	}
}

// Bag slots: whole stacks, DefaultStack for a stacking item of unknown
// stack, one a unit otherwise; what stays is bags and mail less what the
// advice lists; the buys are held to the room.
func TestBagSlots(t *testing.T) {
	if slotsFor(105, 20, true) != 6 || slotsFor(105, 0, true) != 6 || slotsFor(3, 0, false) != 3 || slotsFor(7, 5, true) != 2 || slotsFor(0, 20, true) != 0 {
		t.Error("slotsFor")
	}
	i := func(n int) *int { return &n }
	s := func(v string) *string { return &v }
	hs := []Holding{
		{Character: BankAlt, Location: "gold", BagSlots: i(64), BagFree: i(20)},
		{Character: BankAlt, Location: "bags", ItemID: i(6948), Key: s("6948:"), Count: i(1), Slots: i(1)},    // hearthstone: stays
		{Character: BankAlt, Location: "bags", ItemID: i(2589), Key: s("2589:"), Count: i(45), Slots: i(3)},   // listed: leaves
		{Character: BankAlt, Location: "mail", ItemID: i(929), Key: s("929:"), Count: i(12)},                  // stays: 12 at 5 = 3
		{Character: BankAlt, Location: "bank", ItemID: i(4306), Key: s("4306:"), Count: i(200)},               // bank: not bags
		{Character: "Fug Gur", Location: "bags", ItemID: i(2589), Key: s("2589:"), Count: i(20), Slots: i(1)}, // another character
	}
	b, ok := bankBags(hs)
	if !ok || b.Slots != 64 || b.Free != 20 {
		t.Errorf("bags %+v %v", b, ok)
	}
	if n := stayingSlots(hs, map[string]bool{"2589": true}, map[int]int{929: 5}); n != 4 {
		t.Errorf("staying %d, want 4 (hearthstone 1 + potions 3)", n)
	}
	carry := &MethodPlan{Method: "carry", Items: []PlanItem{
		{ItemID: 1, Name: "Big", Method: "carry", Qty: 100, ListUnit: 10000, Cost: 200000, Deposits: 1000, PSell: 0.9, SellHouse: 116},
		{ItemID: 2, Name: "Small", Method: "carry", Qty: 20, ListUnit: 10000, Cost: 40000, Deposits: 200, PSell: 0.9, SellHouse: 116},
	}}
	stacks := map[int]int{1: 20, 2: 20}
	dropped := trimToRoom([]*MethodPlan{carry}, 5, 8, func(it PlanItem) int { return it.slots(stacks) }, "bag room")
	if len(carry.Items) != 1 || carry.Items[0].Name != "Big" || len(dropped) != 1 || !strings.Contains(dropped[0], "Small (carry): over the bag room (takes 1") {
		t.Errorf("kept %+v dropped %q", carry.Items, dropped)
	}

	// A probe's low p is why it is probed: the posting rule doesn't drop
	// it, though a non-probe line just like it is dropped.
	thin := PlanItem{ItemID: 3, Name: "Thin", Method: "carry", Qty: 3, ListUnit: 10000, Cost: 15000, Deposits: 300, PSell: 0, SellHouse: 116}
	probe := thin
	probe.ItemID, probe.Name, probe.Probe = 4, "Probe", true
	carry = &MethodPlan{Method: "carry", Items: []PlanItem{thin, probe}}
	dropped = trimToRoom([]*MethodPlan{carry}, 5, 8, func(it PlanItem) int { return it.slots(stacks) }, "bag room")
	if len(carry.Items) != 1 || carry.Items[0].Name != "Probe" || carry.Probes != 15300 || len(dropped) != 1 || !strings.Contains(dropped[0], "Thin (carry): a post relisted") {
		t.Errorf("kept %+v probes %d dropped %q", carry.Items, carry.Probes, dropped)
	}
}

// A plan at Booty Bay buys only what is bought there; at 110 or an unknown
// house, everything.
func TestAtHouse(t *testing.T) {
	ps := []*Pick{{ItemID: 1, BuyHouse: HouseAlliance}, {ItemID: 2, BuyHouse: HouseBlackwater}}
	if got := atHouse(ps, HouseBlackwater); len(got) != 1 || got[0].ItemID != 2 {
		t.Errorf("at 116: %+v, want only item 2", got)
	}
	for _, h := range []int{HouseAlliance, 0} {
		if got := atHouse(ps, h); len(got) != 2 {
			t.Errorf("at %d: %d picks, want 2", h, len(got))
		}
	}
	hs := []Holding{
		{Character: "Bankalt-Gur", Location: "auction", House: ptr(110), Updated: i64(100)},
		{Character: "Bankalt-Gur", Location: "auction_house", House: ptr(116), Updated: i64(200)},
		{Character: "Fug-Gur", Location: "auction_house", House: ptr(110), Updated: i64(300)},
	}
	if h := lastVisitedHouse(hs); h != 116 {
		t.Errorf("lastVisitedHouse = %d, want 116 (the bank alt's newest visit)", h)
	}
}

// autoplan plans for the bank alt's newest scan of 110, once, while fresh.
func TestAutoPlanDue(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	scans := []ScanRecord{
		{Time: 999_000, House: 110, Character: "Bankalt Gur"},
		{Time: 999_500, House: 116, Character: "Bankalt Gur"},
		{Time: 999_600, House: 110, Character: "Fug Gur"},
	}
	if s, due, why := autoPlanDue(scans, 0, now); !due || s.Time != 999_000 {
		t.Errorf("fresh scan of 110: due %v (%s), scan %d; want due for 999000", due, why, s.Time)
	}
	if _, due, _ := autoPlanDue(scans, 999_000, now); due {
		t.Error("a handled scan is not planned again")
	}
	if _, due, _ := autoPlanDue(scans, 0, now.Add(time.Hour)); due {
		t.Error("a scan over 30 minutes old starts no plan")
	}
	if _, due, _ := autoPlanDue(scans[1:], 0, now); due {
		t.Error("a scan of 116, or another character's, starts no plan")
	}
}

// A plan report decoded from JSON (the auto-plan's path) still renders its
// gear and recipe screens.
func TestDetailAsAfterJSON(t *testing.T) {
	price := int64(500)
	in := map[string]any{"g": &GearDetail{Suffix: "of the Tiger", ScanPrice: &price}, "r": &RecipeDetail{Kind: "writ", Sales: 4}}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if g := detailAs[GearDetail](out["g"]); g.Suffix != "of the Tiger" || g.ScanPrice == nil || *g.ScanPrice != 500 {
		t.Errorf("gear detail = %+v", g)
	}
	if r := detailAs[RecipeDetail](out["r"]); r.Kind != "writ" || r.Sales != 4 {
		t.Errorf("recipe detail = %+v", r)
	}
	if g := detailAs[GearDetail](in["g"]); g != in["g"] {
		t.Error("a typed detail is not returned as is")
	}
}
