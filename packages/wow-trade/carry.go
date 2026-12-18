// The commodity carry screen: buy on 110, sell on 116 (the doc's
// "Arbitrage method", steps 2-8, and the wow-trading skill's checks).
package main

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Level is one price on a house's latest listings and the units at it.
type Level struct {
	Price int64 `json:"price"`
	Qty   int64 `json:"qty"`
}

type Spawn struct {
	Map int     `json:"map"`
	X   float64 `json:"x"`
	Y   float64 `json:"y"`
}

type Vendor struct {
	NPC     string  `json:"npc"`
	Subname string  `json:"subname"`
	Spawns  []Spawn `json:"spawns"`
}

// Use is one quest or recipe that uses an item, and the factions it serves
// (1 Alliance, 2 Horde, 3 both).
type Use struct {
	Kind string `json:"kind"` // quest or recipe
	Name string `json:"name"`
	Side int    `json:"side"`
}

type DayFloor struct {
	Day   string `json:"day"`
	Floor int64  `json:"floor"`
}

// CarryRow is one row of sql/carry.sql.
type CarryRow struct {
	ItemID       int        `json:"item_id"`
	Name         string     `json:"name"`
	VendorSell   int64      `json:"vendor_sell"`
	ItemClass    string     `json:"item_class"`
	ItemSubclass string     `json:"item_subclass"`
	Quality      string     `json:"quality"`   // POOR … EPIC; "" unknown
	MaxCount     int        `json:"max_count"` // the most a character may carry; 0: no limit
	SettledMin   int64      `json:"settled_min"`
	SettledMax   int64      `json:"settled_max"`
	NowFloor     int64      `json:"now_floor"`
	SettledHours int        `json:"settled_hours"`
	Buys         int64      `json:"buys"`
	Fills        int        `json:"fills"`
	FillHours    int        `json:"fill_hours"`
	WindowBuys   int64      `json:"window_buys"`
	WindowFills  int        `json:"window_fills"`
	Pairs        int        `json:"pairs"`
	WindowPairs  int        `json:"window_pairs"`
	Days         []DayFloor `json:"days"`
	SrcLadder    []Level    `json:"src_ladder"`
	DstLadder    []Level    `json:"dst_ladder"`
	Vendors      []Vendor   `json:"vendors"`
	// DemandSide is who uses the item (quests needing it, recipes taking
	// it): 1 Alliance only, 2 Horde only, 3 both; nil: no known use.
	DemandSide  *int   `json:"demand_side"`
	UsesN       int    `json:"uses_n"`
	Uses        []Use  `json:"uses"` // the first five
	SrcSnapshot string `json:"src_snapshot"`
	DstSnapshot string `json:"dst_snapshot"`
	DstFirst    string `json:"dst_first"`
	// Last is the item's last carry to the destination and what came of
	// it (lastCarries); nil when none is known.
	Last *LastCarry `json:"-"`
	// Carried is the bank alt's units in bags, bank and mail (carriedStock),
	// which count against MaxCount; listed ones do not.
	Carried int `json:"-"`

	// Scan is the source house's Auctionator scan of the item, when it is
	// newer than the collector; nil: buy from the collector's listings.
	Scan *RowScan `json:"-"`
}

// RowScan is one item in the source house's scan.
type RowScan struct {
	Missing   bool  // not seen in the latest scan: nothing listed
	Min       int64 // cheapest unit
	Available int64 // units listed at any price
}

// scanLadder is the source's listings as the scan leaves them: the
// collector's levels under the scan's cheapest unit have sold or gone.
// When none is left, the scan's available units are taken at its cheapest
// price. A scan cheaper than the collector adds nothing: how many units
// are at that price is unknown, so the collector's dearer levels stand.
func scanLadder(ladder []Level, scanMin, available int64) []Level {
	var out []Level
	for _, l := range ladder {
		if l.Price >= scanMin {
			out = append(out, l)
		}
	}
	if len(out) == 0 {
		return []Level{{Price: scanMin, Qty: max(1, available)}}
	}
	return out
}

// Evidence is what a pick rests on; every method fills what applies.
type Evidence struct {
	BuysPerInterval float64  `json:"buys_per_interval"` // real buys on the destination in the listing window's hours, per interval
	BuysPerHorizon  float64  `json:"buys_per_horizon"`  // carries: real buys on the destination over the selling horizon, every hour of the day
	Buys            int64    `json:"buys"`              // real buys over the lookback
	Fills           int      `json:"fills"`
	FillHours       int      `json:"fill_hours"`
	WindowFills     int      `json:"window_fills"`
	Days            float64  `json:"days"` // days of data behind buys_per_interval
	FloorMin        int64    `json:"floor_min"`
	FloorMax        int64    `json:"floor_max"`
	FloorNow        int64    `json:"floor_now"`
	FloorHours      int      `json:"floor_hours"`  // hours of the settle window with a listing
	PriorFloor      int64    `json:"prior_floor"`  // median daily floor before the settle window
	Ahead           int64    `json:"ahead"`        // units on the destination priced below the list price
	SrcAvail        int64    `json:"src_avail"`    // units on the source at or under the buy limit
	OwnListings     int      `json:"own_listings"` // the user's listings at the sell house over the lookback
	OwnSold         int      `json:"own_sold"`
	OwnResolved     int      `json:"own_resolved"`     // units sold, expired or cancelled
	OwnSellThrough  *float64 `json:"own_sell_through"` // sold ÷ resolved; the chance to sell when it rests on 3+ listings
	Cap             int      `json:"cap"`              // DemandShare of buys over the horizon (carries) or per interval, before what is listed
	Listed          int      `json:"listed"`           // the user's units already listed on the destination
	Vendors         []string `json:"vendors,omitempty"`
}

// Pick is one recommended trade. The shape is shared by every method
// (carry, recipes, gear): later commands allocate and plan from it.
type Pick struct {
	Method      string  `json:"method"`
	ItemID      int     `json:"item_id"`
	Key         string  `json:"key"`
	Name        string  `json:"name"`
	BuyHouse    int     `json:"buy_house"`
	SellHouse   int     `json:"sell_house"`
	BuyLimit    int64   `json:"buy_limit"` // highest unit price to pay
	Qty         int     `json:"qty"`
	Cost        int64   `json:"cost"`       // walking the source's listings for qty
	ListPrice   int64   `json:"list_price"` // per unit on the destination
	NetUnit     int64   `json:"net_unit"`   // list × (1 − cut) − average buy
	TotalNet    int64   `json:"total_net"`
	ROI         float64 `json:"roi"`
	DepositUnit int64   `json:"deposit_unit"`  // at the listing interval
	BreakEven   float64 `json:"break_even"`    // deposit ÷ (deposit + net)
	PSell       float64 `json:"p_sell"`        // chance a unit sells within one listing
	PSellSource string  `json:"p_sell_source"` // own (the user's history) or market (real buys vs the queue)
	// Listings is how many listings a unit gets before it counts as unsold:
	// for carries the selling horizon ÷ the interval; 0 or 1 is one listing.
	Listings     int     `json:"listings,omitempty"`
	PSellHorizon float64 `json:"p_sell_horizon,omitempty"` // carries: chance a unit sells within its Listings
	// WaitH is how long a unit waits before its first listing: gear bought at
	// Booty Bay at the end of a loop is listed on 110 the next loop.
	WaitH        int   `json:"wait_h,omitempty"`
	ExpectedUnit int64 `json:"expected_unit"` // expectedUnit(): per unit over its Listings (one listing: p × net − (1 − p) × deposit)
	// Probe: a carry bought from the epsilon (EpsilonShare) to learn an
	// item's sell-through where market demand is too thin for the rules.
	Probe    bool     `json:"probe,omitempty"`
	Flags    []string `json:"flags"`
	Evidence Evidence `json:"evidence"`

	ladder []Level // the source's listings, for re-sizing within a budget
	cut    float64
}

// Dropped is a candidate a rule removed, and which rule.
type Dropped struct {
	ItemID     int    `json:"item_id"`
	Name       string `json:"name"`
	Reason     string `json:"reason"`
	WindowBuys int64  `json:"window_buys"`
}

// CarryParams are the run's settings.
type CarryParams struct {
	Src, Dst    int
	IntervalH   int
	HorizonH    int               // selling horizon: sizing and the listings a unit gets
	SettleStart time.Time         // start of the settle window (latest snapshot − SettleWindow)
	Hours       []int             // UTC hours of the listing window
	Fits        map[int]MarketFit // the market p fit per house (calib.go); none: the capped ratio
}

// listingHours are the UTC hours a listing posted at now is up, for an
// interval of h hours.
func listingHours(now time.Time, h int) []int {
	if h >= 24 {
		h = 24
	}
	out := make([]int, 0, h)
	start := now.UTC().Hour()
	for i := 0; i < h; i++ {
		out = append(out, (start+i)%24)
	}
	return out
}

// vendorVerdict names the nearest vendor evidence: a vendor in one of the
// destination's towns, or a generic reagent or fishing vendor anywhere, as
// near; every other vendor as elsewhere. Both are flags, not drops.
func vendorVerdict(vendors []Vendor, dst int) (near string, elsewhere []string) {
	for _, v := range vendors {
		if ignoredVendor(v.NPC) {
			continue
		}
		for _, s := range v.Spawns {
			for _, t := range destinationTowns[dst] {
				if s.Map == t.Map && s.X >= t.X0 && s.X <= t.X1 && s.Y >= t.Y0 && s.Y <= t.Y1 {
					return fmt.Sprintf("sold by a vendor in %s (%s)", t.Name, v.NPC), nil
				}
			}
		}
		sub := strings.ToLower(v.Subname)
		for _, k := range genericVendorKinds {
			if strings.Contains(sub, k) {
				return fmt.Sprintf("sold by %s vendors (%s, %s)", k, v.NPC, v.Subname), nil
			}
		}
	}
	for _, v := range vendors {
		if ignoredVendor(v.NPC) {
			continue
		}
		label := v.NPC
		if v.Subname != "" {
			label += " (" + v.Subname + ")"
		}
		elsewhere = append(elsewhere, label)
	}
	return "", elsewhere
}

func ignoredVendor(npc string) bool {
	if npc == "" {
		return true
	}
	for _, p := range ignoredVendorPrefixes {
		if strings.HasPrefix(npc, p) {
			return true
		}
	}
	return false
}

// priorFloor is the median daily floor over the days before the settle
// window, and how many days it rests on.
func priorFloor(days []DayFloor, settleStart time.Time) (int64, int) {
	cut := settleStart.UTC().Format("2006-01-02")
	var fs []int64
	for _, d := range days {
		if d.Day < cut {
			fs = append(fs, d.Floor)
		}
	}
	if len(fs) == 0 {
		return 0, 0
	}
	sort.Slice(fs, func(i, j int) bool { return fs[i] < fs[j] })
	n := len(fs)
	if n%2 == 1 {
		return fs[n/2], n
	}
	return (fs[n/2-1] + fs[n/2]) / 2, n
}

// walkLadder buys up to maxQty units cheapest first, paying at most maxUnit
// each and spending at most budget in all (0: no limit). It returns the
// units, their cost and the highest unit price paid.
func walkLadder(ladder []Level, maxQty int, maxUnit, budget int64) (qty int, cost, limit int64) {
	for _, l := range ladder {
		if qty >= maxQty || l.Price > maxUnit {
			break
		}
		take := min(int64(maxQty-qty), l.Qty)
		if budget > 0 {
			take = min(take, (budget-cost)/l.Price)
		}
		if take <= 0 {
			break
		}
		qty += int(take)
		cost += take * l.Price
		limit = l.Price
	}
	return qty, cost, limit
}

// breakEven is the share of listings that must sell to cover the deposits
// lost on the rest.
func breakEven(deposit, net int64) float64 {
	if deposit <= 0 {
		return 0
	}
	if net <= 0 {
		return 1
	}
	return float64(deposit) / float64(deposit+net)
}

// depositFor is the deposit per unit on a house at a listing length; the
// game charges at least 1c.
func depositFor(vendorSell int64, house, intervalH int, commodity bool) int64 {
	d := int64(math.Round(float64(vendorSell) * depositRate(house, intervalH, commodity)))
	return max(d, 1)
}

// perInterval converts real buys in the window's hours to buys per listing
// interval: windowPairs snapshot pairs started in those hours, so
// windowPairs ÷ len(hours) is the days observed.
func perInterval(windowBuys int64, windowPairs, hours int) (float64, float64) {
	if windowPairs == 0 || hours == 0 {
		return 0, 0
	}
	days := float64(windowPairs) / float64(hours)
	return float64(windowBuys) / days, days
}

// perHorizon is the real buys over a horizon of h hours, from every hour of
// the lookback: buys per snapshot pair (about an hour) × h.
func perHorizon(buys int64, pairs, h int) float64 {
	if pairs == 0 {
		return 0
	}
	return float64(buys) / float64(pairs) * float64(h)
}

// sizeCap is the user's rule: at most DemandShare of the real buys over the
// selling horizon, minus what is already listed there or held unlisted.
func sizeCap(buysPerHorizon float64, listed int) (cap int, size int) {
	cap = int(math.Floor(DemandShare * buysPerHorizon))
	return cap, cap - listed
}

// listingsIn is how many listings of intervalH hours fit in the horizon, at
// least one.
func listingsIn(horizonH, intervalH int) int {
	if intervalH <= 0 {
		return 1
	}
	return max(1, horizonH/intervalH)
}

// horizonOutcome is, for a unit relisted up to n times with chance p of
// selling in each listing, the chance it sells within them and the expected
// number of listings that expire (each losing its deposit): Σ (1 − p)^k for
// k = 1..n.
func horizonOutcome(p float64, n int) (pSold, fails float64) {
	n = max(1, n)
	q := 1 - p
	stay := 1.0
	for k := 0; k < n; k++ {
		stay *= q
		fails += stay
	}
	return 1 - stay, fails
}

// expectedUnit is the expected profit of one unit over n listings: the
// chance it sells within them × net, less the deposits of the listings
// expected to expire. With n = 1 it is p × net − (1 − p) × deposit.
func expectedUnit(p float64, n int, net, deposit int64) float64 {
	pSold, fails := horizonOutcome(p, n)
	return pSold*float64(net) - fails*float64(deposit)
}

// pSellMarketRaw is the capped ratio: the interval's buys against the units
// ahead of ours plus ours. It stands in where a house has no market fit
// (calib.go); on 116 from 2026-12-04 to 12-11 it said 88-95% for four
// fifths of the user's posts, which sold 60-66%.
func pSellMarketRaw(buysPerInterval float64, ahead int64, qty int) float64 {
	if qty <= 0 {
		return 0
	}
	p := buysPerInterval / float64(ahead+int64(qty))
	return math.Min(p, MaxPSell)
}

// evalCarry applies the rules to one row. own may be nil.
func evalCarry(r CarryRow, p CarryParams, own *OwnStats, heldListed int) (*Pick, *Dropped) {
	drop := func(reason string) (*Pick, *Dropped) {
		return nil, &Dropped{ItemID: r.ItemID, Name: r.Name, Reason: reason, WindowBuys: r.WindowBuys}
	}
	c := cut(p.Dst)
	flags := []string{}

	if r.Quality == "POOR" {
		// Grey items are vendor junk (the user's rule): their few sales are
		// one-offs, not demand.
		return drop("poor quality")
	}
	if why := factionVerdict(r); why != "" {
		return drop(why)
	}
	// A vendor is evidence, not a drop: buyers on 116 pay well over vendor
	// prices, even in Booty Bay (doc: "Vendors do not cap prices").
	near, elsewhere := vendorVerdict(r.Vendors, p.Dst)
	if near != "" {
		flags = append(flags, near)
	} else if len(elsewhere) > 0 {
		flags = append(flags, "vendor elsewhere")
	}
	if r.Scan != nil && r.Scan.Missing {
		return drop(fmt.Sprintf("not in the latest Auctionator scan of %d", p.Src))
	}
	collectorBuy := int64(-1)
	if len(r.SrcLadder) > 0 {
		collectorBuy = r.SrcLadder[0].Price
	}
	if r.Scan != nil {
		r.SrcLadder = scanLadder(r.SrcLadder, r.Scan.Min, r.Scan.Available)
		flags = append(flags, "buy price from the Auctionator scan")
	}
	if len(r.SrcLadder) == 0 || r.SettledMin <= 0 {
		return drop("no listings")
	}
	spread := float64(r.SettledMax) / float64(r.SettledMin)
	if spread > HighMaxSpread {
		return drop(fmt.Sprintf("floor unsettled: %s to %s in the last %s", money(r.SettledMin), money(r.SettledMax), dur(SettleWindow)))
	}
	if spread > MaxFloorSpread {
		flags = append(flags, "floor moved")
	}

	list := r.SettledMin
	prior, priorDays := priorFloor(r.Days, p.SettleStart)
	jumped := false
	if priorDays > 0 && float64(list) > float64(prior)*JumpRatio {
		jumped = true
		list = prior
		flags = append(flags, "jumped: listed at the earlier daily floor")
	}
	if priorDays == 0 {
		flags = append(flags, "no history before the settle window")
	}
	maxUnit := int64(math.Floor(float64(list)*(1-c))) - MinNetUnit
	if r.SrcLadder[0].Price > maxUnit {
		if jumped {
			return drop(fmt.Sprintf("pays only at the jumped price (%s now, %s before)", money(r.SettledMin), money(prior)))
		}
		if r.Scan != nil && collectorBuy >= 0 && collectorBuy <= maxUnit {
			return drop(fmt.Sprintf("scan price %s over the buy limit %s", money(r.SrcLadder[0].Price), money(maxUnit)))
		}
		return drop("net under the minimum")
	}
	// Near the jump limit the floor may still be a reset: the margin must
	// hold at the earlier floor too.
	if ratio := float64(list) / float64(prior); !jumped && priorDays > 0 && ratio >= JumpRatio*(1-NearJump) {
		priorMax := int64(math.Floor(float64(prior)*(1-c))) - MinNetUnit
		if r.SrcLadder[0].Price > priorMax {
			return drop(fmt.Sprintf("pays only above its earlier floor: %s now is %.2fx the %s before, within %.0f%% of the %.2fx jump limit",
				money(list), ratio, money(prior), NearJump*100, JumpRatio))
		}
		maxUnit = min(maxUnit, priorMax)
		flags = append(flags, fmt.Sprintf("near the jump limit (%.2fx): buy limit at the earlier floor", ratio))
	}

	dep := depositFor(r.VendorSell, p.Dst, p.IntervalH, true)
	if be := breakEven(dep, int64(float64(list)*(1-c))-r.SrcLadder[0].Price); be > MaxBreakEven {
		return drop(fmt.Sprintf("break-even %.0f%% at %dh (deposit %s)", be*100, p.IntervalH, money(dep)))
	}

	// Only a record that says the item doesn't sell drops it. Replayed on
	// 116's posts of 2026-12-07 to 12-14 through carry's margin rules,
	// records under 5% over 20+ units sold 25% (the fit said 35%) and
	// returned +6% a listing, most of the stock left unsold; those of 5-35%
	// over 20+ sold 69% (the fit 58%), +47% a listing, and those under 35%
	// over 10-19 units did as well as items with no record (doc: "Arbitrage
	// method", Own sell-through).
	ost := own.SellThrough(p.Dst)
	if ost.Dead() {
		return drop(fmt.Sprintf("own sell-through %d of %d units (%d expired, %d cancelled)", ost.Sold, ost.Resolved(), ost.Expired, ost.Cancelled))
	}

	// The demand rules: too little market evidence of buys makes the item
	// a probe (the epsilon: a few units bought to learn its sell-through)
	// while it has no own record that counts; an own record that counts and
	// is not poor is demand evidence of its own and replaces them.
	listed := max(own.ListedAt(p.Dst), heldListed)
	ownGood := ost.Enough() && ost.Rate() >= OwnPoor
	canProbe := !ost.Enough() && listed == 0
	// An item whose last carry here failed is probed again only once the
	// demand here has grown (ProbeRetryDemand).
	noProbe := ""
	if canProbe {
		if noProbe = r.Last.blocksProbe(r, p.Dst); noProbe != "" {
			canProbe = false
		}
	}
	probe := false
	if !ownGood && (r.Fills < HighMinFills || r.FillHours < HighMinFillHours) {
		if noProbe != "" {
			return drop(noProbe)
		}
		if !canProbe {
			return drop(fmt.Sprintf("too few real buys (%d fills in %d hours)", r.Fills, r.FillHours))
		}
		probe = true
	}
	if r.Fills < MinFills || r.FillHours < MinFillHours {
		flags = append(flags, "thin demand")
	}

	bpi, days := perInterval(r.WindowBuys, r.WindowPairs, len(p.Hours))
	horizonH := max(p.HorizonH, p.IntervalH)
	bph := perHorizon(r.Buys, r.Pairs, horizonH)
	capN, size := sizeCap(bph, listed)
	if ownGood {
		// Own sales over the lookback, scaled to the horizon, at least 1.
		ownN := max(1, int(math.Floor(float64(ost.Sold)*float64(horizonH)/Lookback.Hours())))
		if ownN > capN {
			capN, size = ownN, ownN-listed
			flags = append(flags, "sized from own sales")
		}
	}
	switch {
	case probe:
	case size >= 1:
	case listed > 0:
		return drop(fmt.Sprintf("cap %d already listed or held (%d)", capN, listed))
	case canProbe:
		probe = true
	case noProbe != "":
		return drop(noProbe)
	default:
		return drop(fmt.Sprintf("too few buys over the %dh horizon (%.1f)", horizonH, bph))
	}
	if probe && r.Fills < ProbeMinFills {
		return drop(fmt.Sprintf("probe: %d fills on %d in %s, under %d", r.Fills, p.Dst, dur(Lookback), ProbeMinFills))
	}
	// The buy limit is the most a unit may cost and still clear every rule:
	// the minimum net, the jump guard (maxUnit), break-even and ROI. Prices
	// move between the snapshot and the buy; a limit at the price seen would
	// miss a buy over 1c.
	listNet := int64(math.Floor(float64(list) * (1 - c)))
	beMax := listNet - int64(math.Ceil(float64(dep)*(1-MaxBreakEven)/MaxBreakEven))
	roiMax := int64(math.Floor(float64(listNet) / (1 + MinROI)))
	maxUnit = min(maxUnit, beMax, roiMax)
	if probe {
		size = ProbeUnits
	}
	// A character can carry only MaxCount of a unique item, so no more can
	// be taken to the destination in one trip: on 2026-12-16 a probe bought
	// 13 Happy Fun Rocks, of which 4 can be carried.
	maxQty := math.MaxInt
	if r.MaxCount > 0 {
		maxQty = r.MaxCount - r.Carried
		if maxQty <= 0 {
			return drop(fmt.Sprintf("carry limit %d, %d already held", r.MaxCount, r.Carried))
		}
		if probe && maxQty < ProbeUnits {
			return drop(fmt.Sprintf("probe: carry limit %d (%d held) leaves %d, under %d", r.MaxCount, r.Carried, maxQty, ProbeUnits))
		}
		if size > maxQty {
			size = maxQty
			flags = append(flags, fmt.Sprintf("carry limit %d", r.MaxCount))
		}
	}
	qty, cost, _ := walkLadder(r.SrcLadder, size, maxUnit, 0)
	if qty == 0 {
		return drop("nothing on the source under the buy limit")
	}
	if probe {
		// A probe grows until its line clears the click-worth minimum.
		for qty < min(ProbeMaxUnits, maxQty) && (listNet-cost/int64(qty))*int64(qty) < MinLineNet {
			q, cst, _ := walkLadder(r.SrcLadder, qty+1, maxUnit, 0)
			if q == qty {
				break
			}
			qty, cost = q, cst
		}
		if qty < ProbeUnits {
			return drop(fmt.Sprintf("probe: only %d under the buy limit, under %d", qty, ProbeUnits))
		}
		if line := (listNet - cost/int64(qty)) * int64(qty); line < MinLineNet {
			return drop(fmt.Sprintf("probe: %d units net %s, under %s", qty, money(line), money(MinLineNet)))
		}
		flags = append(flags, "probe: thin demand, bought to learn its sell-through")
	}
	net := int64(float64(list)*(1-c)) - cost/int64(qty)
	be := breakEven(dep, net)
	if roi := float64(net*int64(qty)) / float64(cost); roi < MinROI {
		return drop(fmt.Sprintf("ROI %.0f%% under %.0f%%", roi*100, MinROI*100))
	}
	if line := net * int64(qty); line < MinLineNet {
		return drop(fmt.Sprintf("the line nets %s (%d × %s), under %s", money(line), qty, money(net), money(MinLineNet)))
	}

	var ahead, avail int64
	for _, l := range r.DstLadder {
		if l.Price < list {
			ahead += l.Qty
		}
	}
	for _, l := range r.SrcLadder {
		if l.Price <= maxUnit {
			avail += l.Qty
		}
	}

	pick := &Pick{
		Method: "carry", ItemID: r.ItemID, Key: strconv.Itoa(r.ItemID), Name: r.Name,
		BuyHouse: p.Src, SellHouse: p.Dst, BuyLimit: maxUnit, Qty: qty, Cost: cost,
		ListPrice: list, NetUnit: net, TotalNet: net * int64(qty), ROI: round3(float64(net*int64(qty)) / float64(cost)),
		DepositUnit: dep, BreakEven: round3(be), Flags: flags, ladder: r.SrcLadder, cut: c,
		Evidence: Evidence{
			BuysPerInterval: round1(bpi), BuysPerHorizon: round1(bph), Buys: r.Buys, Fills: r.Fills, FillHours: r.FillHours, WindowFills: r.WindowFills,
			Days: round1(days), FloorMin: r.SettledMin, FloorMax: r.SettledMax, FloorNow: r.NowFloor, FloorHours: r.SettledHours,
			PriorFloor: prior, Ahead: ahead, SrcAvail: avail,
			Cap: capN, Listed: listed, Vendors: elsewhere,
		},
	}
	ownEvidence(pick, ost)
	// The house's fitted market p replaces the own record where it exists:
	// on 2026-12-11 it scored a Brier of 0.212 against the own record's 0.273
	// on items with one. The own record still drops poor sellers and makes
	// demand evidence above.
	if f := p.Fits[p.Dst]; f.OK || !ost.Enough() {
		ps, src := pSellMarket(p.Fits, p.Dst, bpi, ahead, qty)
		pick.PSell, pick.PSellSource = round2(ps), src
	}
	pick.Listings = listingsIn(horizonH, p.IntervalH)
	pSold, _ := horizonOutcome(pick.PSell, pick.Listings)
	pick.PSellHorizon = round2(pSold)
	pick.ExpectedUnit = int64(math.Round(expectedUnit(pick.PSell, pick.Listings, net, dep)))
	pick.Probe = probe
	return pick, nil
}

func round1(f float64) float64 { return math.Round(f*10) / 10 }
func round2(f float64) float64 { return math.Round(f*100) / 100 }
func round3(f float64) float64 { return math.Round(f*1000) / 1000 }

// factionVerdict drops an item whose every known use (quests needing it,
// recipes taking it) serves only the Alliance: that demand stays on 110, so
// it sells poorly on 116.
func factionVerdict(r CarryRow) string {
	if r.DemandSide == nil || *r.DemandSide != 1 {
		return ""
	}
	var names []string
	for _, u := range r.Uses {
		names = append(names, u.Kind+" "+u.Name)
	}
	more := ""
	if r.UsesN > len(r.Uses) {
		more = fmt.Sprintf(" and %d more", r.UsesN-len(r.Uses))
	}
	return fmt.Sprintf("demand is Alliance-only (%s%s)", strings.Join(names, ", "), more)
}
