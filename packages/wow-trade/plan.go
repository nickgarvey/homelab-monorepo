// `wow-trade plan`: spend the deployable gold on the methods' picks, most
// underweight method first and its best expected profit per gold first,
// then write the plan record (read by `journalator ledger`) and the buy list.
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
	"strings"
	"time"
)

// plansDir holds the plan records: $WOW_TRADE_PLANS, else
// ~/.local/share/wow-trade/plans (journalator ledger's default too).
func plansDir() string {
	return envOr("WOW_TRADE_PLANS", filepath.Join(home(), ".local/share/wow-trade/plans"))
}

// PlanItem is one buy of the plan. The first nine fields are the plan
// record's item (epic nix-g01HJ, "Shared formats").
type PlanItem struct {
	ItemID    int    `json:"item_id"`
	Key       string `json:"key"`
	Name      string `json:"name"`
	Method    string `json:"method"`
	BuyHouse  int    `json:"buy_house"`
	SellHouse int    `json:"sell_house"`
	Qty       int    `json:"qty"`
	MaxUnit   int64  `json:"max_unit"`
	ListUnit  int64  `json:"list_unit"`

	Cost         int64     `json:"cost"`
	Deposits     int64     `json:"deposits"`        // at the interval, for every unit
	TotalNet     int64     `json:"total_net"`       // if every unit sells
	Expected     int64     `json:"expected_profit"` // qty × expectedUnit over the pick's listings
	PerGold      float64   `json:"expected_per_gold"`
	PSell        float64   `json:"p_sell"`
	PSellSource  string    `json:"p_sell_source"`
	Listings     int       `json:"listings,omitempty"`       // carries: listings in the selling horizon
	PSellHorizon float64   `json:"p_sell_horizon,omitempty"` // carries: chance a unit sells within them
	Flags        []string  `json:"flags,omitempty"`
	Evidence     *Evidence `json:"evidence,omitempty"` // the screen's evidence for the pick, kept in the plan record
	FullQty      int       `json:"full_qty"`           // the pick's size cap
	ReducedByCap bool      `json:"reduced,omitempty"`
	Probe        bool      `json:"probe,omitempty"` // bought from the epsilon (Pick.Probe)
}

func (it PlanItem) spend() int64 { return it.Cost + it.Deposits }

// MethodPlan is one method's part of the plan.
type MethodPlan struct {
	Method   string     `json:"method"`
	State    string     `json:"state"`
	Target   int64      `json:"target"`
	Current  int64      `json:"current"`
	Gap      int64      `json:"gap"`
	Budget   int64      `json:"budget"`             // what the method was offered; -1: no limit
	Overflow int64      `json:"overflow,omitempty"` // graduated: spent past its target from gold the others left undeployed
	Epsilon  int64      `json:"epsilon,omitempty"`  // the most its probes may take (EpsilonShare of its budget); -1: no limit
	Probes   int64      `json:"probe_spent,omitempty"`
	Spent    int64      `json:"spent"` // buys plus deposits
	Expected int64      `json:"expected_profit"`
	Picks    int        `json:"picks"` // candidates the screen returned
	Items    []PlanItem `json:"items"`
	Note     string     `json:"note,omitempty"`
	// Screen is the method's whole screen: every pick with its evidence
	// and details, and what the rules dropped and why.
	Screen *MethodReport `json:"screen,omitempty"`
}

// PlanReport is the output of `wow-trade plan`.
type PlanReport struct {
	Generated time.Time `json:"generated"`
	Name      string    `json:"name"`
	IntervalH int       `json:"interval_h"`
	HorizonH  int       `json:"horizon_h"` // carry selling horizon (--horizon)
	DryRun    bool      `json:"dry_run"`
	// At is the house the plan buys at (--at, else the house of the bank
	// alt's last auctioneer visit): at 116 only the 116→110 gear, the
	// "(Booty Bay)" list; at 110 (or unknown) everything.
	At            int           `json:"at"`
	Forced        bool          `json:"forced"`
	GateProblems  []string      `json:"gate_problems"`
	FreeGold      *int64        `json:"free_gold"`
	Deployable    *int64        `json:"deployable"`
	Cap           int64         `json:"cap"`    // --cap; 0: none
	Budget        int64         `json:"budget"` // what the plan may spend; -1: no limit
	NoneGraduated bool          `json:"none_graduated"`
	Methods       []*MethodPlan `json:"methods"`
	Spent         int64         `json:"spent"`
	Cost          int64         `json:"cost"`
	Deposits      int64         `json:"deposits"`
	Expected      int64         `json:"expected_profit"`
	TotalNet      int64         `json:"total_net"`
	Unspent       int64         `json:"unspent"` // left as cash; -1 with no limit
	Posts         PlanPosts     `json:"posts"`
	Notes         []string      `json:"notes"`
	Record        string        `json:"record,omitempty"`
	BuyList       string        `json:"buy_list,omitempty"`
}

// planItemFromPick sizes a pick to qty units (cheapest first on its ladder
// when it has one) and works out its money.
func planItemFromPick(p *Pick, qty int) PlanItem {
	cost, limit := p.Cost, p.BuyLimit
	if qty < p.Qty {
		if p.ladder != nil {
			var q int
			q, cost, _ = walkLadder(p.ladder, qty, p.BuyLimit, 0)
			qty = q
		} else {
			cost = p.Cost * int64(qty) / int64(p.Qty)
		}
	}
	it := PlanItem{
		ItemID: p.ItemID, Key: p.Key, Name: p.Name, Method: p.Method, BuyHouse: p.BuyHouse, SellHouse: p.SellHouse,
		Qty: qty, MaxUnit: limit, ListUnit: p.ListPrice, Cost: cost, Deposits: int64(qty) * p.DepositUnit,
		PSell: p.PSell, PSellSource: p.PSellSource, Listings: p.Listings, PSellHorizon: p.PSellHorizon, Flags: p.Flags, Evidence: &p.Evidence, FullQty: p.Qty, ReducedByCap: qty < p.Qty,
		Probe: p.Probe,
	}
	if qty > 0 {
		c := cut(p.SellHouse)
		net := int64(float64(p.ListPrice)*(1-c)) - cost/int64(qty)
		it.TotalNet = net * int64(qty)
		it.Expected = int64(math.Round(float64(qty) * expectedUnit(p.PSell, p.Listings, net, p.DepositUnit)))
		if s := it.spend(); s > 0 {
			// Gold that waits before its first listing (WaitH) is tied up that much
			// longer for the same profit: rank it per gold over the whole time.
			h := float64(max(HorizonH, 1))
			it.PerGold = round3(float64(it.Expected) / float64(s) * h / (h + float64(p.WaitH)))
		}
	}
	return it
}

// posts is how many posts a plan line takes: one for a carry (a commodity
// stack), one per unit of anything else.
func (it PlanItem) posts() int {
	if it.Method == "carry" {
		return 1
	}
	return it.Qty
}

// postValue is what one of the line's posts expects for its first listing:
// p × net − (1 − p) × deposit per unit, net after what was paid, for the
// units one post lists.
func (it PlanItem) postValue() int64 {
	if it.Qty <= 0 {
		return 0
	}
	q := int64(it.Qty)
	net := int64(float64(it.ListUnit)*(1-cut(it.SellHouse))) - it.Cost/q
	units := int64(1)
	if it.Method == "carry" {
		units = q
	}
	return int64(math.Round(float64(units) * expectedUnit(it.PSell, 1, net, it.Deposits/q)))
}

// postRule is the line's post chance (postChance) and what relisting a post
// every intervalH for PostRuleH hours expects (dayValue), for postShortfall.
func (it PlanItem) postRule(intervalH int) (float64, int64) {
	if it.Qty <= 0 {
		return 0, 0
	}
	q := int64(it.Qty)
	net := int64(float64(it.ListUnit)*(1-cut(it.SellHouse))) - it.Cost/q
	units := int64(1)
	if it.Method == "carry" {
		units = q
	}
	return postChance(it.PSell, units), dayValue(it.PSell, units, net, it.Deposits/q, intervalH)
}

// PlanPosts is the check's work and room: the relists the advice lists, the
// plan's buys in posts and in bag slots, and the cap they were held to (Cap
// "bag slots": the bags less BagBuffer less what stays in them; "posts":
// --posts, or the bags unknown).
type PlanPosts struct {
	Relists  int    `json:"relists"`
	Buys     int    `json:"buys"`
	Budget   int    `json:"budget"` // posts, when Cap is "posts"
	Cap      string `json:"cap"`
	Bags     int    `json:"bag_slots,omitempty"`
	Staying  int    `json:"staying_slots,omitempty"`
	Room     int    `json:"room_slots,omitempty"`
	BuySlots int    `json:"buy_slots"`
}

// trimToPosts is trimToRoom counting posts. Pure.
func trimToPosts(mps []*MethodPlan, room, intervalH int) []string {
	return trimToRoom(mps, room, intervalH, func(it PlanItem) int { return it.posts() }, "post budget")
}

// allocatePlan spends budget (−1: no limit) on the picks, spreading it over
// the methods with a positive gap so one method's mistake can't take the
// whole run. Each such method is offered a share of the gold proportional to
// its gap (never more than the gap); gold a method can't absorb goes to the
// others in a further pass, again by their remaining gaps. What is still
// undeployed then goes to the graduated methods past their targets (and past
// MethodCap), in proportion to what their picks could still take; what nobody
// absorbs stays cash. Within a method picks go by expected profit per gold,
// each at most its size cap and cut down to fit. An item is bought for one
// method only, and its line's spend is held to itemRoom(item id) when that
// is not nil (ItemMaxShare of the bankroll less what is held of it). Pure,
// for the tests.
func allocatePlan(stats []*MethodStat, picks map[string][]*Pick, budget int64, itemRoom func(int) int64) ([]*MethodPlan, int64) {
	type mstate struct {
		s     *MethodStat
		mp    *MethodPlan
		cands []PlanItem
		// probes are bought first, up to EpsilonShare of the method's
		// budget, whole or not at all, whatever their expected profit.
		probes []PlanItem
		picks  map[string]*Pick
		alloc  int64
	}
	var order []*MethodStat
	for _, s := range stats {
		if s.Enabled {
			order = append(order, s)
		}
	}
	sort.SliceStable(order, func(i, j int) bool { return order[i].Gap > order[j].Gap })
	owner := map[int]string{} // item id → the method that bought it
	var out []*MethodPlan
	var live []*mstate
	for _, s := range order {
		mp := &MethodPlan{Method: s.Method, State: s.State, Target: s.Target, Current: s.Current, Gap: s.Gap,
			Picks: len(picks[s.Method]), Items: []PlanItem{}}
		out = append(out, mp)
		st := &mstate{s: s, mp: mp, picks: map[string]*Pick{}}
		// Probes go by the market's buys over the lookback (some sign of demand),
		// then cheapest first, so the epsilon learns about the most likely items.
		marketBuys := map[int]int64{}
		for _, p := range picks[s.Method] {
			if p.Qty <= 0 || (p.ExpectedUnit <= 0 && !p.Probe) {
				continue
			}
			it := planItemFromPick(p, p.Qty)
			if it.TotalNet < MinLineNet {
				continue
			}
			if p.Probe {
				st.probes = append(st.probes, it)
				marketBuys[p.ItemID] = p.Evidence.Buys
			} else {
				st.cands = append(st.cands, it)
			}
			st.picks[fmt.Sprintf("%d/%d", p.ItemID, p.BuyHouse)] = p
		}
		sort.SliceStable(st.probes, func(i, j int) bool {
			a, b := st.probes[i], st.probes[j]
			if marketBuys[a.ItemID] != marketBuys[b.ItemID] {
				return marketBuys[a.ItemID] > marketBuys[b.ItemID]
			}
			return a.spend() < b.spend()
		})
		sort.SliceStable(st.cands, func(i, j int) bool {
			if st.cands[i].PerGold != st.cands[j].PerGold {
				return st.cands[i].PerGold > st.cands[j].PerGold
			}
			return st.cands[i].Expected > st.cands[j].Expected
		})
		if s.Method == "gear" && MaxGearPicks > 0 && len(st.cands) > MaxGearPicks {
			st.cands = st.cands[:MaxGearPicks]
		}
		switch {
		case len(picks[s.Method]) == 0:
			mp.Note = "no picks"
		case s.Gap <= 0 && budget >= 0 && s.State != "graduated":
			mp.Note = "at or over its target"
		case len(st.cands) == 0 && len(st.probes) == 0:
			mp.Note = "no pick expects a profit"
		default:
			live = append(live, st)
		}
		if budget >= 0 {
			mp.Budget = 0
		} else {
			mp.Budget = -1
		}
	}

	// fill rebuilds a method's buys for a budget (−1: none), best picks
	// first, skipping items another method bought.
	fill := func(st *mstate, mb int64) {
		for _, it := range st.mp.Items {
			delete(owner, it.ItemID)
		}
		st.mp.Items, st.mp.Spent, st.mp.Expected, st.mp.Probes = []PlanItem{}, 0, 0, 0
		if len(st.probes) > 0 {
			st.mp.Epsilon = -1
			if mb >= 0 {
				st.mp.Epsilon = int64(EpsilonShare * float64(mb))
			}
		}
		for _, c := range st.probes {
			if _, ok := owner[c.ItemID]; ok {
				continue
			}
			if st.mp.Epsilon >= 0 && st.mp.Probes+c.spend() > st.mp.Epsilon {
				continue
			}
			if itemRoom != nil && c.spend() > itemRoom(c.ItemID) {
				continue
			}
			owner[c.ItemID] = st.s.Method
			st.mp.Items = append(st.mp.Items, c)
			st.mp.Probes += c.spend()
			st.mp.Spent += c.spend()
			st.mp.Expected += c.Expected
		}
		for _, c := range st.cands {
			if _, ok := owner[c.ItemID]; ok {
				continue
			}
			it := c
			room := int64(-1)
			if mb >= 0 {
				room = mb - st.mp.Spent
				if room <= 0 {
					break
				}
			}
			if itemRoom != nil {
				ir := max(0, itemRoom(c.ItemID))
				if room < 0 || ir < room {
					room = ir
				}
			}
			if room >= 0 {
				if it.spend() > room {
					p := st.picks[fmt.Sprintf("%d/%d", c.ItemID, c.BuyHouse)]
					it = PlanItem{}
					for q := c.Qty - 1; q > 0; q-- {
						if cand := planItemFromPick(p, q); cand.spend() <= room {
							it = cand
							break
						}
					}
					if it.Qty == 0 || it.Expected <= 0 || it.TotalNet < MinLineNet {
						continue
					}
				}
			}
			owner[it.ItemID] = st.s.Method
			st.mp.Items = append(st.mp.Items, it)
			st.mp.Spent += it.spend()
			st.mp.Expected += it.Expected
		}
	}
	// capacity is what a method could spend with no limit: its picks (probes
	// too) at full
	// size, less those another method bought.
	capacity := func(st *mstate) int64 {
		var n int64
		for _, c := range append(st.cands[:len(st.cands):len(st.cands)], st.probes...) {
			if o, ok := owner[c.ItemID]; !ok || o == st.s.Method {
				n += c.spend()
			}
		}
		return n
	}
	spent := func() int64 {
		var n int64
		for _, st := range live {
			n += st.mp.Spent
		}
		return n
	}

	if budget < 0 {
		for _, st := range live {
			fill(st, -1)
		}
		return out, -1
	}
	for pass := 0; pass < 50; pass++ {
		before := spent()
		pool := budget - before
		var want []*mstate
		var wsum int64
		for _, st := range live {
			if r := st.s.Gap - st.mp.Spent; r > 0 && capacity(st) > st.mp.Spent {
				want = append(want, st)
				wsum += r
			}
		}
		if pool <= 0 || wsum == 0 {
			break
		}
		for _, st := range want {
			r := st.s.Gap - st.mp.Spent
			share := min(r, int64(float64(pool)*float64(r)/float64(wsum)))
			st.alloc = st.mp.Spent + share
			fill(st, st.alloc)
			st.mp.Budget = max(st.mp.Budget, st.alloc)
		}
		if spent() <= before {
			break
		}
	}
	// Overflow: gold the gaps left undeployed goes to the graduated methods,
	// past their targets, by what their picks could still take.
	for pass := 0; pass < 50; pass++ {
		before := spent()
		pool := budget - before
		var want []*mstate
		var wsum int64
		for _, st := range live {
			if st.s.State != "graduated" {
				continue
			}
			if r := capacity(st) - st.mp.Spent; r > 0 {
				want = append(want, st)
				wsum += r
			}
		}
		if pool <= 0 || wsum == 0 {
			break
		}
		for _, st := range want {
			r := capacity(st) - st.mp.Spent
			share := min(r, int64(float64(pool)*float64(r)/float64(wsum)))
			st.alloc = st.mp.Spent + share
			fill(st, st.alloc)
			st.mp.Budget = max(st.mp.Budget, st.alloc)
		}
		if spent() <= before {
			break
		}
	}
	for _, st := range live {
		if st.s.State == "graduated" {
			st.mp.Overflow = max(0, st.mp.Spent-max(st.s.Gap, 0))
		}
		switch {
		case st.mp.Overflow > 0:
			st.mp.Note = fmt.Sprintf("took %s past its target from gold the other methods left undeployed", money(st.mp.Overflow))
		case st.mp.Spent == 0 && st.s.Gap <= 0:
			st.mp.Note = "at or over its target"
		case st.mp.Spent < st.mp.Budget:
			st.mp.Note = fmt.Sprintf("absorbed %s of up to %s offered; the rest went to the other methods or stays cash",
				money(st.mp.Spent), money(st.mp.Budget))
		}
	}
	return out, budget - spent()
}

// planName is the buy list's name: "Plan: Dec 3, 22:45" in Pacific time,
// on a zero-padded 24-hour clock so the day's lists sort by time in game.
func planName(now time.Time) string {
	t := now.In(pacific)
	return "Plan: " + t.Format("Jan 2, 15:04")
}

// atHouse is the picks a plan at house buys: at 116 only those bought
// there (the user's rule, 2026-12-14: a plan covers the house the user is
// at); at 110 or unknown every pick, since the Stormwind plan also writes
// the "(Booty Bay)" list bought at the end of the loop.
func atHouse(ps []*Pick, house int) []*Pick {
	if house != HouseBlackwater {
		return ps
	}
	var out []*Pick
	for _, p := range ps {
		if p.BuyHouse == HouseBlackwater {
			out = append(out, p)
		}
	}
	return out
}

// PlanOpts are the plan command's flags.
type PlanOpts struct {
	Cap    int64 // --cap in copper; 0: none
	Dry    bool
	Force  bool
	NoGear bool
	At     int // --at: the house the user is at; 0: the last-visited house
}

// runPlan gathers everything, allocates and (unless dry) writes the record
// and the buy list. The second value is the exit code: 1 when the
// freshness gate (or, for a written plan, the buy check) stops the plan.
func runPlan(now time.Time, intervalH int, o PlanOpts) (*PlanReport, int, error) {
	capGold, dry, force, noGear := o.Cap, o.Dry, o.Force, o.NoGear
	r := &PlanReport{Generated: now.UTC(), Name: planName(now), IntervalH: intervalH, HorizonH: max(HorizonH, intervalH), DryRun: dry, Forced: force,
		Cap: capGold, GateProblems: []string{}, Notes: []string{}, Methods: []*MethodPlan{}}
	in, err := gatherFresh(now, intervalH, false)
	if err != nil {
		return nil, 2, err
	}
	for _, c := range freshChecks(in) {
		if !c.OK {
			r.GateProblems = append(r.GateProblems, c.Name+": "+c.Detail)
		}
	}
	if len(r.GateProblems) > 0 && !force {
		r.Notes = append(r.Notes, "the freshness gate failed: refresh what it lists (or pass --force to plan on stale data)")
		return r, 1, nil
	}
	if len(r.GateProblems) > 0 {
		r.Notes = append(r.Notes, "planned on stale data (--force)")
	}
	r.At = o.At
	if r.At == 0 {
		r.At = lastVisitedHouse(in.Holdings)
	}
	if r.At == HouseBlackwater {
		r.Notes = append(r.Notes, "at Booty Bay (116): only the gear bought there for 110, the \"(Booty Bay)\" list; the Stormwind plan buys the rest")
	}

	// With no holdings snapshot, --cap stands in for the deployable gold.
	var assume *int64
	if capGold > 0 {
		assume = &capGold
	}
	port, _, hs, _, err := gatherPortfolio(now, intervalH, assume)
	if err != nil {
		return nil, 2, err
	}
	r.FreeGold, r.Deployable, r.NoneGraduated = port.FreeGold, port.Deployable, port.NoneGraduated
	r.Notes = append(r.Notes, port.Notes...)
	switch {
	case port.Deployable != nil && capGold > 0:
		r.Budget = min(*port.Deployable, capGold)
	case port.Deployable != nil:
		r.Budget = *port.Deployable
	default:
		r.Budget = -1
		r.Notes = append(r.Notes, "free gold unknown and no --cap: no gold limit, every pick at its full size (targets need the bankroll, so they are not applied)")
	}
	r.Budget = max(r.Budget, -1)

	picks := map[string][]*Pick{}
	out := &ScreenOut{Reports: map[string]*MethodReport{}}
	for _, m := range methods {
		if !m.Enabled || m.Screen == nil {
			continue
		}
		ps, notes, err := m.Screen(ScreenCtx{Now: now, IntervalH: intervalH, NoGear: noGear, Out: out})
		if err != nil {
			// One method failing leaves it without picks; the others still plan.
			r.Notes = append(r.Notes, fmt.Sprintf("%s: screen failed, no picks: %v", m.ID, err))
			continue
		}
		for _, n := range notes {
			r.Notes = append(r.Notes, m.ID+": "+n)
		}
		picks[m.ID] = atHouse(ps, r.At)
	}

	stats := port.Methods
	if r.Budget < 0 {
		// No bankroll: offer every enabled method everything.
		for _, s := range stats {
			s.Gap = math.MaxInt64 / 4
		}
	}
	if !time.Now().Before(DemandShareRecheck) {
		r.Notes = append(r.Notes, fmt.Sprintf("carry: the trial of DemandShare %.2f since 2026-12-13 was due to be judged on %s: back to 0.30 if carry's 7-day return is under 0.54 per gold-day or its share of units sold per listing under 47%% (doc: \"Allocation\", Sizing)",
			DemandShare, DemandShareRecheck.Format("2006-01-02")))
	}
	if !time.Now().Before(GearOwnCopyRecheck) {
		r.Notes = append(r.Notes, fmt.Sprintf("gear: the own-copy factor (%.2gx the model's sell chance) was measured on 2026-12-08 and was due again on %s: re-measure it (ait nix-KXA5Q.8)",
			GearOwnCopyFactor, GearOwnCopyRecheck.Format("2006-01-02")))
	}
	var itemRoom func(int) int64
	if port.Bankroll > 0 {
		itemMax := int64(ItemMaxShare * float64(port.Bankroll))
		itemRoom = func(id int) int64 { return itemMax - port.ItemAtCost[id] }
		r.Notes = append(r.Notes, fmt.Sprintf("each item is held to %s (%.0f%% of the bankroll), less what is already held of it at cost",
			money(itemMax), ItemMaxShare*100))
	}
	r.Methods, r.Unspent = allocatePlan(stats, picks, r.Budget, itemRoom)
	for _, mp := range r.Methods {
		mp.Screen = out.Reports[mp.Method]
	}
	if r.Budget < 0 {
		for _, mp := range r.Methods {
			mp.Gap, mp.Budget = 0, -1
		}
	}
	// The buys must fit the bags (less BagBuffer and what stays in them), or
	// with --posts (or the bags unknown) the posts the relists leave.
	listed := map[string]bool{}
	if ar, err := runAdvice(now, intervalH); err != nil {
		r.Notes = append(r.Notes, fmt.Sprintf("advice unknown (%v): relists and what stays in the bags not counted", err))
	} else {
		r.Posts.Relists = ar.Posts
		for _, a := range ar.Items {
			if a.Action == "list" {
				listed[normKey(a.Key)] = true
			}
		}
	}
	var ids []int
	for _, mp := range r.Methods {
		for _, it := range mp.Items {
			ids = append(ids, it.ItemID)
		}
	}
	for _, h := range hs {
		if h.ItemID != nil && sameCharacter(h.Character, BankAlt) && h.Location == "mail" {
			ids = append(ids, *h.ItemID)
		}
	}
	stacks, note := stackSizes(hs, ids)
	if note != "" {
		r.Notes = append(r.Notes, note)
	}
	bags, bagsKnown := bankBags(hs)
	var dropped []string
	switch {
	case PostBudget <= 0 && bagsKnown:
		r.Posts.Cap, r.Posts.Bags = "bag slots", bags.Slots
		r.Posts.Staying = stayingSlots(hs, listed, stacks)
		r.Posts.Room = max(0, bags.Slots-BagBuffer-r.Posts.Staying)
		dropped = trimToRoom(r.Methods, r.Posts.Room, intervalH, func(it PlanItem) int { return it.slots(stacks) }, "bag room")
	default:
		budget := PostBudget
		if budget <= 0 {
			budget = DefaultPostBudget
			r.Notes = append(r.Notes, fmt.Sprintf("bag slots unknown (the holdings predate the addon recording them: /reload in game): held to %d posts instead", budget))
		}
		r.Posts.Cap, r.Posts.Budget = "posts", budget
		dropped = trimToPosts(r.Methods, max(0, budget-r.Posts.Relists), intervalH)
	}
	if len(dropped) > 0 {
		r.Notes = append(r.Notes, fmt.Sprintf("%d lines dropped (post not worth it, or no room), their gold left as cash: %s", len(dropped), strings.Join(dropped, "; ")))
	}
	unknown := 0
	for _, mp := range r.Methods {
		for _, it := range mp.Items {
			if it.Method == "carry" && stacks[it.ItemID] == 0 {
				unknown++
			}
		}
	}
	if unknown > 0 && r.Posts.Cap == "bag slots" {
		r.Notes = append(r.Notes, fmt.Sprintf("%d carry lines have no known stack size yet (a full scan records them): counted at %d a slot", unknown, DefaultStack))
	}
	var items []PlanItem
	for _, mp := range r.Methods {
		for _, it := range mp.Items {
			items = append(items, it)
			r.Spent += it.spend()
			r.Cost += it.Cost
			r.Deposits += it.Deposits
			r.Expected += it.Expected
			r.TotalNet += it.TotalNet
			r.Posts.Buys += it.posts()
			r.Posts.BuySlots += it.slots(stacks)
		}
	}
	if r.Budget >= 0 {
		r.Unspent = r.Budget - r.Spent
	}
	if r.Budget >= 0 && r.Unspent > 0 {
		r.Notes = append(r.Notes, fmt.Sprintf("%s of the %s budget is not absorbed by any method's picks and stays cash", money(r.Unspent), money(r.Budget)))
	}
	if len(items) == 0 {
		r.Notes = append(r.Notes, "nothing to buy")
		return r, 0, nil
	}
	buyNotes(r, items)
	if dry {
		return r, 0, nil
	}
	if err := writePlan(r, items, now); err != nil {
		return nil, 2, err
	}
	return r, 0, nil
}

// writePlan writes the plan record, the buy list TSV beside it, and the
// buy list addon through `wow-addons buy-list`, then sends a desktop
// notification.
func writePlan(r *PlanReport, items []PlanItem, now time.Time) error {
	dir := plansDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	stamp := now.UTC().Format("20060102T150405Z")
	type recItem struct {
		ItemID    int    `json:"item_id"`
		Key       string `json:"key"`
		Name      string `json:"name"`
		Method    string `json:"method"`
		BuyHouse  int    `json:"buy_house"`
		SellHouse int    `json:"sell_house"`
		Qty       int    `json:"qty"`
		MaxUnit   int64  `json:"max_unit"`
		ListUnit  int64  `json:"list_unit"`
		Probe     bool   `json:"probe,omitempty"`
		// What the pick rested on when it was bought, so outcomes can be
		// checked against it later: the chance to sell per listing and
		// where it came from, the listings counted, the deposit, the
		// expected profit, the screen's flags and evidence.
		PSell        float64   `json:"p_sell"`
		PSellSource  string    `json:"p_sell_source"`
		Listings     int       `json:"listings,omitempty"`
		PSellHorizon float64   `json:"p_sell_horizon,omitempty"`
		Deposits     int64     `json:"deposits"`
		Expected     int64     `json:"expected_profit"`
		Flags        []string  `json:"flags,omitempty"`
		Evidence     *Evidence `json:"evidence,omitempty"`
	}
	rec := struct {
		Name      string    `json:"name"`
		Created   int64     `json:"created"`
		IntervalH int       `json:"interval_h"`
		HorizonH  int       `json:"horizon_h"`
		Items     []recItem `json:"items"`
	}{Name: r.Name, Created: now.Unix(), IntervalH: r.IntervalH, HorizonH: r.HorizonH}
	for _, it := range items {
		rec.Items = append(rec.Items, recItem{it.ItemID, it.Key, it.Name, it.Method, it.BuyHouse, it.SellHouse, it.Qty, it.MaxUnit, it.ListUnit, it.Probe,
			it.PSell, it.PSellSource, it.Listings, it.PSellHorizon, it.Deposits, it.Expected, it.Flags, it.Evidence})
	}
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	r.Record = filepath.Join(dir, stamp+".json")
	if err := os.WriteFile(r.Record, append(b, '\n'), 0o644); err != nil {
		return err
	}
	tsv := buyListTSV(items)
	r.BuyList = filepath.Join(dir, stamp+".buylist.tsv")
	if err := os.WriteFile(r.BuyList, []byte(tsv), 0o644); err != nil {
		return err
	}
	cmd := exec.Command("wow-addons", "buy-list", r.BuyList, "--name", r.Name)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("wow-addons buy-list: %v (the plan record is written: %s)", err, r.Record)
	}
	notifyPlan(r, len(items))
	pushPlans()
	return nil
}

// notifyPlan sends a desktop notification that the plan is written, so the
// user can /reload in game without watching the terminal. Best effort: with
// no notification daemon it warns and the plan stands.
func notifyPlan(r *PlanReport, n int) {
	body := fmt.Sprintf("%d items, %s to spend. /reload to load the buy list.", n, money(r.Spent))
	cmd := exec.Command("notify-send", "--app-name=wow-trade", "WoW plan written: "+r.Name, body)
	if out, err := cmd.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "notify-send: %v %s\n", err, strings.TrimSpace(string(out)))
	}
}

// buyListTSV is the buy list: item id, name, quantity, max buy per unit, list
// price per unit, the house to list on, the house to buy on and the key
// ("<id>" or "<id>:<suffix bonus id>", which the plan bar buys exactly; empty
// when the plan holds two keys of the item), one line per item id (the addon
// keys by id). Lines go by expected profit, highest first, whatever their
// method, so buying from the top and stopping early leaves the least profit
// behind; ties keep plan order. Auctionator's shopping list and the plan bar
// keep this order.
func buyListTSV(items []PlanItem) string {
	type line struct {
		id         int
		name       string
		qty        int
		max, list_ int64
		sellHouse  int
		buyHouse   int
		expected   int64
		key        string // "" when two keys of the item are merged
	}
	var order []int
	byID := map[int]*line{}
	for _, it := range items {
		l := byID[it.ItemID]
		if l == nil {
			l = &line{id: it.ItemID, name: it.Name, list_: it.ListUnit, sellHouse: it.SellHouse, buyHouse: it.BuyHouse, key: it.Key}
			byID[it.ItemID] = l
			order = append(order, it.ItemID)
		} else if l.key != it.Key {
			l.key = ""
		}
		l.qty += it.Qty
		l.max = max(l.max, it.MaxUnit)
		l.expected += it.Expected
	}
	var b strings.Builder
	sort.SliceStable(order, func(i, j int) bool {
		return byID[order[i]].expected > byID[order[j]].expected
	})
	b.WriteString("# item id\tname\tqty\tmax buy\tlist (copper)\tsell house\tbuy house\tkey\n")
	for _, id := range order {
		l := byID[id]
		name := tsvName(l.name, l.id)
		fmt.Fprintf(&b, "%d\t%s\t%d\t%d\t%d\t%d\t%d\t%s\n", l.id, name, l.qty, l.max, l.list_, l.sellHouse, l.buyHouse, l.key)
	}
	return b.String()
}

func writePlanMarkdown(w io.Writer, r *PlanReport) {
	fmt.Fprintf(w, "## %s (%dh listings, carries over a %dh horizon)\n\n", r.Name, r.IntervalH, r.HorizonH)
	if len(r.GateProblems) > 0 {
		head := "**Freshness gate failed; plan stopped.**"
		if r.Forced {
			head = "**Freshness gate failed; planned anyway (--force).**"
		}
		fmt.Fprintln(w, head)
		for _, s := range r.GateProblems {
			fmt.Fprintf(w, "- %s\n", s)
		}
		fmt.Fprintln(w)
		if !r.Forced {
			fmt.Fprintln(w, "Refresh what is listed, then plan again (or pass --force to plan on stale data).")
			return
		}
	}
	if r.FreeGold != nil {
		fmt.Fprintf(w, "- Free gold %s, deployable %s", money(*r.FreeGold), money(*r.Deployable))
		if r.Cap > 0 {
			fmt.Fprintf(w, ", capped at %s", money(r.Cap))
		}
		fmt.Fprintln(w, ".")
	}
	if r.Budget >= 0 {
		fmt.Fprintf(w, "- Budget %s; spent %s (buys %s + deposits %s); %s left as cash.\n",
			money(r.Budget), money(r.Spent), money(r.Cost), money(r.Deposits), money(r.Unspent))
	} else {
		fmt.Fprintf(w, "- No budget limit; total %s (buys %s + deposits %s).\n", money(r.Spent), money(r.Cost), money(r.Deposits))
	}
	switch r.Posts.Cap {
	case "bag slots":
		fmt.Fprintf(w, "- Bags: %d slots − %d buffer − %d staying (unlisted items in bags and mail) = %d for buys; the buys take %d. Posts this check: %d relists + %d buys.\n",
			r.Posts.Bags, BagBuffer, r.Posts.Staying, r.Posts.Room, r.Posts.BuySlots, r.Posts.Relists, r.Posts.Buys)
	case "posts":
		fmt.Fprintf(w, "- Posts this check: %d relists + %d buys of %d.\n", r.Posts.Relists, r.Posts.Buys, r.Posts.Budget)
	}
	for _, n := range r.Notes {
		fmt.Fprintf(w, "- %s\n", n)
	}
	switch {
	case r.DryRun:
		fmt.Fprintln(w, "- Dry run: no plan record or buy list written.")
	case r.Record != "":
		fmt.Fprintf(w, "- Plan record %s; buy list \"%s\" written (/reload, then open the auctioneer).\n", r.Record, r.Name)
	}
	fmt.Fprintln(w)
	for _, mp := range r.Methods {
		budget := "no limit"
		if mp.Budget >= 0 {
			budget = money(mp.Budget)
		}
		fmt.Fprintf(w, "### %s (%s)\n\n", mp.Method, mp.State)
		if r.Budget >= 0 {
			fmt.Fprintf(w, "Target %s, current %s, gap %s; offered %s. ", money(mp.Target), money(mp.Current), money(mp.Gap), budget)
		}
		fmt.Fprintf(w, "%d picks from the screen.", mp.Picks)
		if mp.Note != "" {
			fmt.Fprintf(w, " %s.", strings.TrimSuffix(mp.Note, "."))
		}
		if mp.Epsilon != 0 {
			eps := "no limit"
			if mp.Epsilon > 0 {
				eps = fmt.Sprintf("up to %s (%.0f%% of its budget)", money(mp.Epsilon), EpsilonShare*100)
			}
			fmt.Fprintf(w, " Probes (the epsilon, marked *probe*): %s of %s.", money(mp.Probes), eps)
		}
		fmt.Fprint(w, "\n\n")
		if len(mp.Items) == 0 {
			continue
		}
		fmt.Fprintln(w, "| Item | Route | Qty | Buy ≤ | Cost | Deposits | List | Total net | p (source) | Expected | Exp./gold |")
		fmt.Fprintln(w, "|---|---|---|---|---|---|---|---|---|---|---|")
		var cost, dep, net, exp int64
		for _, it := range mp.Items {
			qty := fmt.Sprint(it.Qty)
			if it.ReducedByCap {
				qty = fmt.Sprintf("%d of %d", it.Qty, it.FullQty)
			}
			name := it.Name
			if it.Probe {
				name += " *probe*"
			}
			fmt.Fprintf(w, "| %s (%s) | %d→%d | %s | %s | %s | %s | %s | %s | %s | %s | %s |\n",
				name, it.Key, it.BuyHouse, it.SellHouse, qty, money(it.MaxUnit), money(it.Cost), money(it.Deposits),
				money(it.ListUnit), money(it.TotalNet), pSellText(it.PSell, it.PSellSource, it.PSellHorizon, it.Listings), money(it.Expected), pct(it.PerGold))
			cost += it.Cost
			dep += it.Deposits
			net += it.TotalNet
			exp += it.Expected
		}
		fmt.Fprintf(w, "| **Total** | | | | **%s** | **%s** | | **%s** | | **%s** | %s |\n\n",
			money(cost), money(dep), money(net), money(exp), pct(ratio(exp, cost+dep)))
	}
	fmt.Fprintln(w, "### Totals")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| Method | Items | Spent | Expected profit | Exp./gold |")
	fmt.Fprintln(w, "|---|---|---|---|---|")
	for _, mp := range r.Methods {
		fmt.Fprintf(w, "| %s | %d | %s | %s | %s |\n", mp.Method, len(mp.Items), money(mp.Spent), money(mp.Expected), pct(ratio(mp.Expected, mp.Spent)))
	}
	fmt.Fprintf(w, "| **All** | | **%s** | **%s** | **%s** |\n", money(r.Spent), money(r.Expected), pct(ratio(r.Expected, r.Spent)))
	if r.Budget >= 0 {
		fmt.Fprintf(w, "| Cash (unspent) | | %s | | |\n", money(r.Unspent))
	}
	fmt.Fprintln(w)
	screens := map[string]*MethodReport{}
	for _, mp := range r.Methods {
		if mp.Screen != nil {
			screens[mp.Method] = mp.Screen
		}
	}
	if s := screens["carry"]; s != nil {
		writeCarryScreen(w, s, r.IntervalH)
	}
	if s := screens["recipes"]; s != nil {
		writeRecipesScreen(w, s)
	}
	for _, m := range []string{"gear", "highend"} {
		if s := screens[m]; s != nil {
			writeGearScreen(w, s)
		}
	}
}

func ratio(a, b int64) float64 {
	if b == 0 {
		return 0
	}
	return float64(a) / float64(b)
}

// buyNotes says where the buys are made. A plan needs no scan (the user's
// rule, 2026-12-14): its buy prices are the collector's, or a scan's when
// it is newer, and the plan bar buys only units and copies at or under each
// line's limit, so a line whose price has moved is skipped at the bar and
// its gold stays cash. The full scan at Stormwind still makes the bargain
// list. Booty Bay's buys are made at the end of the loop on the list's caps
// (the user's choice, 2026-12-04: one flight a loop).
func buyNotes(r *PlanReport, items []PlanItem) {
	bb := 0
	for _, it := range items {
		if it.BuyHouse == HouseBlackwater {
			bb++
		}
	}
	if bb > 0 {
		r.Notes = append(r.Notes, fmt.Sprintf("%d gear buys at Booty Bay: buy them at the end of the loop from the \"(Booty Bay)\" list; its caps hold them to the limits, and they list on 110 the next loop", bb))
	}
}

// pSellText is a plan line's chance to sell: per listing, and for a pick
// relisted over a horizon also within all its listings.
func pSellText(p float64, source string, pHorizon float64, listings int) string {
	if listings > 1 {
		return fmt.Sprintf("%s (%s); %s in %d listings", pct(p), source, pct(pHorizon), listings)
	}
	return fmt.Sprintf("%s (%s)", pct(p), source)
}

// detailAs is a pick's detail as *T: the value a screen stored, or, in a
// report decoded from JSON (the auto-plan reads plan's output), the decoded
// map converted back. A zero T when it is neither.
func detailAs[T any](v any) *T {
	if d, ok := v.(*T); ok && d != nil {
		return d
	}
	d := new(T)
	if b, err := json.Marshal(v); err == nil {
		_ = json.Unmarshal(b, d)
	}
	return d
}
