// `wow-trade flags`: the wrong-house flags for everything the bank alt holds
// or has listed (epic nix-g01HJ). Expected profit on a house, over the
// selling horizon (HorizonH, relisted every interval) as carry scores it, is
// built from the profit per listing:
// P(sell within the listing) × net − (1 − P) × deposit, where net is the
// price after the cut less the vendor price (what not listing gets; 0 for
// recipes, which merchants won't buy): the unit cost is spent either way.
// P is from the user's
// own sell-through there (>= 3 listings), else the market: for commodities
// real buys against the units at our price; for auctions (gear, recipes,
// pets) the sales of that exact key against the copies at or below our
// price, unknown with fewer than 3 sales. "move" when the other house
// expects more, "stop" when both lose, "draining" when deposits lost on the
// item exceed its net so far, "stale" when it has been posted 3 days without
// a sale. The cost shown is the actual drain: deposits
// lost per day on the item at its house over the last 7 days.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
)

// FlagItem is one item the bank alt owns, with what the rule needs.
type FlagItem struct {
	Key        string
	ItemID     int
	Name       string
	Units      int64 // held plus listed
	Listed     int64
	UnitCost   int64 // 0: unknown (own stock)
	Here       int   // the house it is listed at or was last posted to; 0: never posted
	ListPrice  int64 // our unit price at Here, 0: unknown
	VendorSell int64
	// Unvendorable: merchants won't buy it (recipes in Forever, the user, 2026-12-04),
	// though the client gives it a sell price that deposits are a share of.
	Unvendorable bool
	// UnsoldDays is how long the bank alt has posted the item without a sale
	// (since its first post after its last sale, any house); 0: not posted.
	UnsoldDays float64
	// Drain is the deposits lost on the item at Here over the drain window,
	// and DrainDays the days of that window it has been posted there.
	Drain     int64
	DrainDays float64
	// Stepping: an auction whose price run at Here has not yet taken the
	// step-down's full discount (advice.go): its expiries there are the
	// step-down at work, so its own sell-through there doesn't judge it yet.
	Stepping bool
	// The item on each house: its market, the user's ledger there (bank
	// alt: net and deposits lost) and the own sell-through every command
	// shares (all characters, over the lookback).
	Market map[int]MarketRow
	Own    map[int]ItemHouse
	OwnST  map[int]OwnSellThrough
	// Fits is the market p fit per house (calib.go); none: the capped ratio.
	Fits map[int]MarketFit
	// Method is the gear method (gearMethods) that bought the units held,
	// and MethodST its own sell-through by house over the lookback: a gear
	// key is held one copy at a time and never builds a record of its own,
	// so its method's record judges it before the key's few market sales.
	Method   string
	MethodST map[int]OwnSellThrough
}

// HouseOutlook is one house's expected result for the item.
type HouseOutlook struct {
	House       int     `json:"house"`
	Price       int64   `json:"price"`    // unit price we would get: our listing here, else the floor or the key's median sale
	NetUnit     int64   `json:"net_unit"` // price after the cut less what not listing gets (the vendor price, 0 if merchants won't buy it)
	DepositUnit int64   `json:"deposit_unit"`
	PSell       float64 `json:"p_sell"`   // chance a unit sells within one listing
	PSource     string  `json:"p_source"` // own, own (<gear method>) or market
	Listings    int     `json:"listings"` // listings in the selling horizon (HorizonH ÷ the interval)
	// PSellHorizon is the chance a unit sells within those listings.
	PSellHorizon float64 `json:"p_sell_horizon"`
	// Expected is for all units over the horizon: the chance each sells
	// within its listings × net, less the deposits of the listings expected
	// to expire (expectedUnit, as carry scores its picks).
	Expected int64  `json:"expected"`
	Known    bool   `json:"known"` // false: no price, or not enough sales to judge
	Note     string `json:"note,omitempty"`
}

// Flag is one flagged item.
type Flag struct {
	Key      string   `json:"key"`
	ItemID   int      `json:"item_id"`
	Name     string   `json:"name"`
	Units    int64    `json:"units"`
	Listed   int64    `json:"listed"`
	UnitCost int64    `json:"unit_cost"`
	Here     int      `json:"here"`
	Flags    []string `json:"flags"` // move, stop, draining
	// GoldPerDay is the actual drain: deposits lost per day on the item at
	// its house over the last 7 days. Copper.
	GoldPerDay int64 `json:"gold_per_day"`
	// GainIfMoved is, for "move", the other house's expected profit over the
	// horizon less this one's: an opportunity, not a cost.
	GainIfMoved int64          `json:"gain_if_moved_per_listing"`
	Action      string         `json:"action"`
	Outlook     []HouseOutlook `json:"outlook"`
	DepLost     int64          `json:"deposits_lost"`
	NetSoFar    int64          `json:"net_so_far"`
}

// FlagReport is the output of `wow-trade flags`.
type FlagReport struct {
	Generated time.Time `json:"generated"`
	IntervalH int       `json:"interval_h"`
	Evaluated int       `json:"evaluated"`
	Flags     []Flag    `json:"flags"`
	Unknown   []string  `json:"unknown"` // items with no price on either house
	Notes     []string  `json:"notes"`
}

const (
	// DrainMin is the least deposits lost that count as draining: below it
	// the flag is noise from a single expired cheap listing.
	DrainMin = 100 // copper
	// DrainWindow is the window of the drain (gold per day).
	DrainWindow = 7 * 24 * time.Hour
	// Auctions: P per listing is at most AuctionMaxP, and unknown with fewer
	// than AuctionMinSales sales of the key on the house.
	AuctionMaxP     = 0.6
	AuctionMinSales = 3
)

// StaleDays is how long an item may be posted without a sale before it is
// flagged, however cheap its deposits.
const StaleDays = 3.0

// vendorValue is what a unit gets when it isn't listed: the vendor price, or
// 0 when merchants won't buy it. What the unit cost is spent either way, so
// a listing is judged against this, not against the cost.
func (it FlagItem) vendorValue() int64 {
	if it.Unvendorable {
		return 0
	}
	return it.VendorSell
}

// unvendorable reports item classes merchants won't buy in Forever.
func unvendorable(class string) bool { return class == "Recipe" }

func hasName(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

func otherHouse(h int) int {
	if h == HouseAlliance {
		return HouseBlackwater
	}
	return HouseAlliance
}

// outlook is the item's expected profit on a house over the selling
// horizon.
func outlook(it FlagItem, house, intervalH int) HouseOutlook {
	o := HouseOutlook{House: house}
	m, ok := it.Market[house]
	price := m.Floor
	ours := int64(0)
	here := house == it.Here
	if here {
		ours = it.Listed
		if it.ListPrice > 0 && it.Listed > 0 {
			price = it.ListPrice
		}
	}
	auction := ok && m.Kind == "auction"
	ost := it.OwnST[house]
	// A commodity's chance is the market's, never its own record: replayed
	// on the posts of 2026-12-07 to 12-14 (each scored on what was known
	// before it), the own record from 3 units scored a Brier of 0.269 on
	// 116 and 0.189 on 110, the market's alone 0.235 and 0.167, and items
	// under 35% over 10+ units still sold 57% on 116 (doc: "Wrong-house
	// flags"). The stale flag catches an item that really doesn't sell.
	own := ost.Enough() && !(ok && m.Kind == "commodity")
	enough := m.Sales >= AuctionMinSales
	if auction && !own && !enough {
		o.Note = fmt.Sprintf("not enough evidence on %d (%d sales of this key)", house, m.Sales)
		return o
	}
	// Our own listing is the price at its house; an item not listed now is
	// priced like any other house.
	listedHere := here && it.Listed > 0 && it.ListPrice > 0
	if auction && enough && !listedHere {
		// Copies above the key's median recent sale have not been selling:
		// price at that median when it is lower. Recent, because a week's
		// median lags a market that moves (recentSales). With no copy
		// listed, the median is the price even where our own sell-through
		// sets p: the house sold it, it is just empty now.
		if med := recentMedian(m); med > 0 && (price == 0 || (!own && med < price)) {
			price = med
		}
	}
	if auction && price <= 0 && !enough {
		o.Note = fmt.Sprintf("not enough evidence on %d (%d sales of this key)", house, m.Sales)
		return o
	}
	// A commodity floor over JumpRatio times its earlier daily floor is a
	// reset, priced at the earlier floor as carry prices it, on either house.
	// On 2026-12-07 Mithril Tube's floor on 110 went from 19s 80c to 1g 9s
	// in an hour after a week at 17-20s, and the flags said to move it there
	// from 116 at 65s 66c.
	// A commodity with nothing listed on the house is sold out there, the
	// best case for a seller, not an unknown: priced at soldOutPrice. On 2026-12-07 116 had no Lesser Arcane Elixir, and the flags
	// said to move the 10 just bought for 116 to 110 at a third less.
	if ok && m.Kind == "commodity" && !listedHere && price <= 0 && m.PriorDays > 0 && m.PriorFloor > 0 {
		price = soldOutPrice(m)
		o.Note = fmt.Sprintf("none listed on %d: priced at %s, %.0f%% over its earlier daily floor %s", house, money(price), 100*(SoldOutMarkup-1), money(m.PriorFloor))
	} else if ok && m.Kind == "commodity" && !listedHere && m.PriorDays > 0 && m.PriorFloor > 0 &&
		float64(price) > JumpRatio*float64(m.PriorFloor) {
		o.Note = fmt.Sprintf("floor %s on %d is over %.2fx its earlier daily floor: priced at %s", money(price), house, JumpRatio, money(m.PriorFloor))
		price = m.PriorFloor
	}
	if price <= 0 {
		o.Note = fmt.Sprintf("no price on %d", house)
		return o
	}
	o.Known, o.Price = true, price
	c := cut(house)
	o.DepositUnit = depositFor(it.VendorSell, house, intervalH, ok && m.Kind == "commodity")
	o.NetUnit = int64(float64(price)*(1-c)) - it.vendorValue()
	var spi float64 // sales per interval
	if ok && m.Hours > 0 {
		spi = float64(m.Buys) / m.Hours * float64(intervalH)
	}
	switch {
	case own:
		o.PSell, o.PSource = ost.Rate(), "own"
	case auction && (it.Here == 0 || house == it.Here) && it.MethodST[house].Enough():
		// The method's own copies, listed at the advice's prices, sold this
		// often: on 2026-12-09 bargain copies under 40s sold 87 of 110
		// resolved, where the market of each copy's key gave 10-48% and the
		// flags stopped five fresh buys. Only where the item is (or anywhere
		// before it is listed): the record of a house holds the copies the
		// method chose to sell there, so it can't argue for moving another
		// one there (Kaleidoscope Chain, 2026-12-09, was flagged to 116 on
		// gear's 80% there against 14% for its own key).
		o.PSell, o.PSource = it.MethodST[house].Rate(), "own ("+it.Method+")"
	case auction:
		// Only buyers who paid at least our price would have bought ours;
		// they share the sales with the copies at or below it.
		copies := max(0, m.unitsAtOrBelow(price)-ours)
		above := salesAtOrAbove(m.SalePrices, price)
		o.PSell, o.PSource = auctionP(float64(above)/m.Hours*float64(intervalH), copies), "market"
	default:
		// Cheapest first, and at one price the newest first (the doc's
		// "Which listing sells first"): only units priced below ours are
		// ahead of a listing at the floor or under it, as carry counts them.
		// Our own units are at our price, so none of them is ahead.
		var ahead int64
		if ok {
			ahead = m.unitsAtOrBelow(price - 1)
		}
		o.PSell, o.PSource = pSellMarket(it.Fits, house, spi, ahead, int(max(1, it.Units)))
	}
	o.PSell = round2(o.PSell)
	// Over the selling horizon, relisted each interval: where to list is a
	// question of what the stock brings before it sells, not of one listing
	// (carry buys on the same horizon).
	o.Listings = listingsIn(max(HorizonH, intervalH), intervalH)
	pSold, _ := horizonOutcome(o.PSell, o.Listings)
	o.PSellHorizon = round2(pSold)
	o.Expected = int64(math.Round(float64(it.Units) * expectedUnit(o.PSell, o.Listings, o.NetUnit, o.DepositUnit)))
	return o
}

// flagItem applies the rule. Nil when nothing is wrong. Pure, for the tests.
func flagItem(it FlagItem, intervalH int) *Flag {
	f := &Flag{Key: it.Key, ItemID: it.ItemID, Name: it.Name, Units: it.Units, Listed: it.Listed, UnitCost: it.UnitCost, Here: it.Here}
	for _, ih := range it.Own {
		f.DepLost += ih.DepositsLost
		f.NetSoFar += ih.Net
	}
	var here, other HouseOutlook
	var actions []string
	if it.Here != 0 {
		here, other = outlook(it, it.Here, intervalH), outlook(it, otherHouse(it.Here), intervalH)
		f.Outlook = []HouseOutlook{here, other}
	} else {
		a, b := outlook(it, HouseAlliance, intervalH), outlook(it, HouseBlackwater, intervalH)
		f.Outlook = []HouseOutlook{a, b}
		here, other = a, b
		if b.Known && (!a.Known || b.Expected > a.Expected) {
			here, other = b, a
		}
	}
	if kind := it.Market[it.Here].Kind; it.Here != 0 && here.Known && it.ListPrice > 0 && (kind == "auction" || kind == "commodity") {
		// A listing above what sells is judged at what sells, as the other
		// house is: an auction at its expected sale, a commodity at the
		// floor. Only the price is wrong, so it is neither stop nor move: a
		// high first price on an auction is the user's call and the
		// step-down (advice.go) relists it under the expected sale after
		// each expiry; a commodity relists at the floor. Judged at its
		// listing alone, Plans: Mithril Spurs, listed on 116 at 4g 88s (8%),
		// was set against 110's 1g 98s median and flagged to move under its
		// 2g 50s cost (2026-12-08); and 2 Greater Nether Essence listed on
		// 116 at 2g 70s 93c (3%, units under it ahead) were flagged to move
		// to 110 at 1g 82s, their cost, while the plan bought more for 116
		// at its 2g 40s floor (2026-12-11).
		at := it
		at.Here = 0
		if it.Stepping && kind == "auction" {
			at.OwnST = map[int]OwnSellThrough{}
			for h, s := range it.OwnST {
				if h != it.Here {
					at.OwnST[h] = s
				}
			}
		}
		if alt := outlook(at, it.Here, intervalH); alt.Known && alt.Price < it.ListPrice && alt.Expected > here.Expected {
			alt.Note = fmt.Sprintf("judged at what sells, %s; listed at %s", money(alt.Price), money(it.ListPrice))
			here = alt
			f.Outlook[0] = alt
		}
	}
	unknownOther := ""
	if !other.Known && other.Note != "" {
		unknownOther = " (" + other.Note + ")"
	}
	switch {
	case here.Known && here.Expected < 0 && (!other.Known || other.Expected < 0):
		f.Flags = append(f.Flags, "stop")
		what := "listing expects less than the vendor pays on both houses"
		if it.vendorValue() == 0 {
			what = "both houses expect to lose more in deposits than sales bring"
		}
		if !other.Known {
			what = fmt.Sprintf("%d expects a loss against not listing and %d can't be judged%s", here.House, other.House, unknownOther)
		}
		actions = append(actions, fmt.Sprintf("stop listing: %s (%s here over %dh, relisted every %dh); %s",
			what, money(here.Expected), max(HorizonH, intervalH), intervalH, stopAlt(it)))
	case it.Here != 0 && other.Known && other.Expected > 0 && moveGain(here, other) >= MinMoveGain:
		f.Flags = append(f.Flags, "move")
		f.GainIfMoved = moveGain(here, other)
		move := fmt.Sprintf("move to %d: list at %s (expects %s over %dh vs %s on %d)",
			other.House, money(other.Price), money(other.Expected), max(HorizonH, intervalH), money(here.Expected), it.Here)
		if other.Note != "" {
			move += "; " + other.Note
		}
		actions = append(actions, move)
	}
	// A post worth less than the user's time: stop, on whichever house it
	// would go to (a move to a house where a post is still not worth it is
	// no move).
	if held := it.Units - it.Listed; held > 0 && !hasName(f.Flags, "stop") {
		to := here
		if hasName(f.Flags, "move") {
			to = other
		}
		if _, ok := postValueAt(it, to, held); ok {
			units := postUnits(it.Market[to.House].Kind, held)
			pp := postChance(to.PSell, units)
			day := dayValue(to.PSell, units, to.NetUnit, to.DepositUnit, intervalH)
			if short := postShortfall(pp, day); short != "" {
				f.Flags, f.GainIfMoved = []string{"stop"}, 0
				actions = []string{fmt.Sprintf("stop listing: a post on %d relisted for %dh expects %s (sells with p %.2f; net %s, deposit %s a unit), %s; %s",
					to.House, PostRuleH, money(day), pp, money(to.NetUnit), money(to.DepositUnit), short, stopAlt(it))}
			}
		}
	}
	if f.DepLost >= DrainMin && f.DepLost > f.NetSoFar {
		f.Flags = append(f.Flags, "draining")
		a := fmt.Sprintf("deposits lost %s exceed net %s so far: relist only at a price that sells", money(f.DepLost), money(f.NetSoFar))
		if unknownOther != "" {
			a += "; moving can't be judged" + unknownOther
		}
		actions = append(actions, a)
	}
	if it.UnsoldDays >= StaleDays && !hasName(f.Flags, "stop") {
		// Cheap deposits make relisting look free, but stock that hasn't
		// sold in days is gold doing nothing (the user's rule, 2026-12-04).
		f.Flags = append(f.Flags, "stale")
		actions = append(actions, fmt.Sprintf("posted %.1f days without a sale: price it to sell, move it, or stop", it.UnsoldDays))
	}
	if len(f.Flags) == 0 {
		return nil
	}
	if it.Drain > 0 {
		f.GoldPerDay = int64(math.Round(float64(it.Drain) / math.Max(it.DrainDays, 1)))
	}
	f.Action = strings.Join(actions, "; ")
	return f
}

// soldOutPrice is the list price of a commodity with nothing listed on its
// house: the earlier daily floor times SoldOutMarkup; 0 without one.
func soldOutPrice(m MarketRow) int64 {
	if m.PriorDays <= 0 || m.PriorFloor <= 0 {
		return 0
	}
	return int64(math.Round(float64(m.PriorFloor) * SoldOutMarkup))
}

// stopAlt is what to do with a stopped item instead of listing it.
func stopAlt(it FlagItem) string {
	if v := it.vendorValue(); v > 0 {
		return fmt.Sprintf("vendor for %s or hold", money(v*it.Units))
	}
	if it.Unvendorable {
		return "hold (merchants won't buy it)"
	}
	return "hold"
}

// postsFor is how many posts list held units: one for a commodity's stack,
// one per copy of anything else.
func postsFor(kind string, held int64) int {
	switch {
	case held <= 0:
		return 0
	case kind == "commodity":
		return 1
	}
	return int(held)
}

// postValue is the expected value of one post on the outlook's house:
// p × net − (1 − p) × deposit per unit (one listing), for the units one
// post lists (a commodity's whole stack, one copy of anything else).
func postValue(o HouseOutlook, kind string, held int64) int64 {
	return int64(math.Round(float64(postUnits(kind, held)) * expectedUnit(o.PSell, 1, o.NetUnit, o.DepositUnit)))
}

// postChance is the chance a post of units sells at least one of them in
// one listing, each unit selling with chance p: a commodity stack bigger
// than one interval's demand still sells some each check (2026-12-07: 17
// Crocolisk Steak at p 0.06 a unit, about one bought per 8h on 116). A
// post of one copy sells with p.
func postChance(p float64, units int64) float64 {
	if units <= 1 {
		return p
	}
	return 1 - math.Pow(1-p, float64(units))
}

// postUnits is how many units one post lists: a commodity's whole stack,
// one copy of anything else.
func postUnits(kind string, held int64) int64 {
	if kind == "commodity" {
		return held
	}
	return min(held, 1)
}

// dayValue is what a post of units expects when relisted every intervalH
// over PostRuleH hours, each unit selling with p a listing: units ×
// expectedUnit over the listings.
func dayValue(p float64, units, net, deposit int64, intervalH int) int64 {
	return int64(math.Round(float64(units) * expectedUnit(p, listingsIn(PostRuleH, intervalH), net, deposit)))
}

// postShortfall is why a post with chance p of selling (postChance), whose
// relisting over PostRuleH hours expects day (dayValue), isn't worth
// listing (SurePostP, MinLowPPostValue), or "" when it is.
func postShortfall(p float64, day int64) string {
	if p >= SurePostP {
		if day > 0 {
			return ""
		}
		return "no profit"
	}
	if day >= MinLowPPostValue {
		return ""
	}
	return fmt.Sprintf("under the %s over %dh a post selling less than half the time must", money(MinLowPPostValue), PostRuleH)
}

// postValueAt is postValue for the item on o's house; false when the
// outlook can't judge it.
func postValueAt(it FlagItem, o HouseOutlook, held int64) (int64, bool) {
	if !o.Known || o.House == 0 {
		return 0, false
	}
	return postValue(o, it.Market[o.House].Kind, held), true
}

// postInfo is what Journalator's posts and failures say about an item: the
// deposit per unit at a house and length (for its vendor price when the
// collector has none), the newest post's unit price and house, and the
// deposits lost to expiries and cancels by house over the drain window.
type postInfo struct {
	vendorSell int64
	lastHouse  int
	lastUnit   int64
	lastTime   int64
	drain      map[int]int64 // house → deposits lost in the window
	firstPost  map[int]int64 // house → first post in the window (unix)
	lastPost   map[int]int64 // house → newest post (unix)
	// unsoldSince is the first post after the last sale (any house), unix;
	// 0: no post since.
	unsoldSince int64
	// runs is the current price run at each house: the posts since the
	// item last sold there (the step-down rule, advice.go).
	runs map[int]*priceRun
	// ownSales are the bank alt's sales at each house over the lookback, from
	// its seller invoices: certain sales, which the market's auction rule
	// misses about half of (withOwnSales).
	ownSales map[int][]ownSale
}

// priceRun is an item's posts at one house since it last sold there: the
// first price of the run (the user's own try) and the expiries and cancels
// since. A sale there ends the run.
type priceRun struct {
	start    int64 // unit price of the run's first post
	fails    int   // expiry periods since: failures within FailGroup of each other count once
	lastFail int64 // unix time of the last failure counted
}

// FailGroup joins failures into one step of a price run: the expiries of one
// check come back together (one mailbox visit), and count as one.
const FailGroup = 30 * 60 // seconds

// countLapsed counts an expiry step for each of the bank alt's listings in
// the holdings snapshot whose time has run out by now (the snapshot's time
// plus the time it had left) with no failure of its key logged at its house
// since it was posted: Journalator logs an expiry only when its mail is
// opened, and the game saves the log only at /reload or logout, so without
// this the advice at login would price a just-expired auction one step high
// (the user's rule, 2026-12-14: no plan run at Booty Bay). A listing that
// sold instead is not in the bags, so its price is never used; a cancel is
// logged when it happens. Listings of one key at one house count once, as
// one check's expiries do (FailGroup). Returns the steps added.
func countLapsed(posts map[string]*postInfo, hs []Holding, now time.Time) int {
	n := 0
	seen := map[string]bool{}
	for _, h := range hs {
		if h.Location != "auction" || !sameCharacter(h.Character, BankAlt) || h.House == nil || h.Key == nil ||
			h.TimeLeftS == nil || h.Updated == nil || h.Posted == nil || (h.Status != nil && *h.Status != "active") {
			continue
		}
		end := *h.Updated + int64(*h.TimeLeftS)
		if end > now.Unix() {
			continue
		}
		k := normKey(*h.Key)
		p := posts[k]
		if p == nil {
			continue
		}
		r := p.runs[*h.House]
		if r == nil || (r.fails > 0 && r.lastFail >= *h.Posted) {
			continue
		}
		id := k + "@" + strconv.Itoa(*h.House)
		if seen[id] {
			continue
		}
		seen[id] = true
		r.fails++
		r.lastFail = end
		n++
	}
	return n
}

// readPosts runs `journalator dump --section Posting,Failures,Invoices` for the
// bank alt (seller invoices end a price run).
func readPosts(now time.Time) (map[string]*postInfo, error) {
	cmd := exec.Command("journalator", "dump", "--section", "Posting,Failures,Invoices", "--character", BankAlt)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("journalator dump: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return parsePosts(&stdout, now)
}

// parsePosts reads dump lines. A failure (expired or cancelled) loses the
// deposit of its units: the per-unit deposit of the latest post of the key
// at that house before it. Posts, failures and seller invoices also give
// each house's price run: a post starts one when none is open, a failure
// counts against it, a sale ends it.
func parsePosts(r io.Reader, now time.Time) (map[string]*postInfo, error) {
	type entry struct {
		Section string `json:"section"`
		ItemID  *int   `json:"item_id"`
		Key     string `json:"key"`
		Count   int64  `json:"count"`
		Deposit int64  `json:"deposit"`
		// DepositQuoted is the game's quote, when the charge was less.
		DepositQuoted int64 `json:"deposit_quoted"`
		Buyout        int64 `json:"buyout"`
		House         *int  `json:"house"`
		DurationH     *int  `json:"duration_h"`
		Time          int64 `json:"time"`
		// InvoiceType is "seller" on a sale's invoice, "buyer" on a buy's.
		InvoiceType string `json:"invoiceType"`
		Value       int64  `json:"value"` // an invoice's gross amount, all units
	}
	var es []entry
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var e entry
		if err := json.Unmarshal(line, &e); err != nil {
			return nil, fmt.Errorf("journalator dump: %v", err)
		}
		es = append(es, e)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(es, func(i, j int) bool { return es[i].Time < es[j].Time })
	since := now.Add(-DrainWindow).Unix()
	out := map[string]*postInfo{}
	lastDep := map[string]map[int]float64{} // key → house → deposit per unit of the latest post
	for _, e := range es {
		k := normKey(e.Key)
		if k == "" && e.ItemID != nil {
			k = strconv.Itoa(*e.ItemID)
		}
		if k == "" || e.Count <= 0 {
			continue
		}
		p := out[k]
		if p == nil {
			p = &postInfo{drain: map[int]int64{}, firstPost: map[int]int64{}, lastPost: map[int]int64{}, runs: map[int]*priceRun{}, ownSales: map[int][]ownSale{}}
			out[k] = p
			lastDep[k] = map[int]float64{}
		}
		switch e.Section {
		case "Posting":
			if p.unsoldSince == 0 {
				p.unsoldSince = e.Time
			}
			if e.House != nil && e.DurationH != nil && e.Deposit > 0 {
				// The quote has one rate per house, whatever the kind.
				quoted := e.Deposit
				if e.DepositQuoted > 0 {
					quoted = e.DepositQuoted
				}
				p.vendorSell = int64(math.Round(float64(quoted) / float64(e.Count) / depositRate(*e.House, *e.DurationH, false)))
			}
			if e.House != nil {
				if p.runs[*e.House] == nil && e.Buyout > 0 {
					p.runs[*e.House] = &priceRun{start: e.Buyout}
				}
				lastDep[k][*e.House] = float64(e.Deposit) / float64(e.Count)
				p.lastPost[*e.House] = max(p.lastPost[*e.House], e.Time)
				if e.Time >= since {
					if t, ok := p.firstPost[*e.House]; !ok || e.Time < t {
						p.firstPost[*e.House] = e.Time
					}
				}
			}
			if e.Time >= p.lastTime {
				p.lastTime = e.Time
				if e.House != nil {
					p.lastHouse = *e.House
				}
				if e.Buyout > 0 {
					p.lastUnit = e.Buyout // Journalator records the buyout per unit
				}
			}
		case "Failures":
			if e.House != nil {
				if r := p.runs[*e.House]; r != nil && (r.fails == 0 || e.Time-r.lastFail > FailGroup) {
					r.fails++
					r.lastFail = e.Time
				}
			}
			if e.House != nil && e.Time >= since {
				p.drain[*e.House] += int64(math.Round(lastDep[k][*e.House] * float64(e.Count)))
			}
		case "Invoices":
			if e.InvoiceType == "seller" && e.House != nil {
				delete(p.runs, *e.House)
			}
			if e.InvoiceType == "seller" && e.House != nil && e.Value > 0 && e.Time >= now.Add(-Lookback).Unix() {
				p.ownSales[*e.House] = append(p.ownSales[*e.House], ownSale{unit: e.Value / e.Count, t: e.Time})
			}
			if e.InvoiceType == "seller" {
				p.unsoldSince = 0
			}
		}
	}
	return out, nil
}

// flagItems builds the items from the ledger's open lots and the holdings
// snapshot (items no lot accounts for), keyed by item key.
func flagItems(ledger *Ledger, hs []Holding, mkt Market, posts map[string]*postInfo, own map[string]*OwnStats, now time.Time) ([]FlagItem, []string) {
	items := map[string]*FlagItem{}
	costs := map[string][2]int64{} // cost sum, units with a cost
	var order []string
	get := func(k, name string) *FlagItem {
		it := items[k]
		if it == nil {
			it = &FlagItem{Key: k, ItemID: keyItemID(k), Name: name, Market: map[int]MarketRow{}, Own: map[int]ItemHouse{}, OwnST: map[int]OwnSellThrough{}}
			items[k] = it
			order = append(order, k)
		}
		return it
	}
	methodST := methodSellThrough(ledger.Lots, now)
	methodUnits := map[string]map[string]int64{} // key → gear method → units held
	for _, l := range ledger.Lots {
		n := l.Listed + l.Held
		if n <= 0 {
			continue
		}
		it := get(l.key(), l.Item)
		if gearMethods[l.Method] {
			if methodUnits[it.Key] == nil {
				methodUnits[it.Key] = map[string]int64{}
			}
			methodUnits[it.Key][l.Method] += n
		}
		it.Units += n
		it.Listed += l.Listed
		if !l.OwnStock && l.UnitCost > 0 {
			c := costs[it.Key]
			c[0] += int64(math.Round(l.UnitCost * float64(n)))
			c[1] += n
			costs[it.Key] = c
		}
		if len(l.Houses) > 0 {
			it.Here = l.Houses[len(l.Houses)-1]
		}
	}
	held := heldItems(hs)
	for k, locs := range held {
		var n, listed int64
		for loc, c := range locs {
			n += c
			if loc == "auction" {
				listed += c
			}
		}
		if _, ok := items[k]; ok {
			continue // the ledger already counts it
		}
		name := k
		for _, h := range hs {
			if h.Key != nil && normKey(*h.Key) == k && h.Name != nil {
				name = *h.Name
				break
			}
		}
		it := get(k, name)
		it.Units, it.Listed = n, listed
	}
	// Our active auctions give the listing price. A sold one's buyout is the
	// whole sale's, and its units are gone: the ledger still counts them as
	// listed until the seller's invoice comes by mail, so they come off here.
	for _, h := range hs {
		if h.Location != "auction" || h.House == nil || h.Key == nil || !sameCharacter(h.Character, BankAlt) {
			continue
		}
		it := items[normKey(*h.Key)]
		if it == nil {
			continue
		}
		if h.Status != nil && *h.Status != "active" {
			if h.Count != nil {
				n := min(it.Listed, int64(*h.Count))
				it.Listed -= n
				it.Units -= n
			}
			continue
		}
		it.Here = *h.House
		if h.UnitBuyout != nil {
			it.ListPrice = *h.UnitBuyout
		}
	}
	for _, ih := range ledger.Items {
		k := ""
		switch {
		case ih.Key != nil:
			k = normKey(*ih.Key)
		case ih.ItemID != nil:
			k = strconv.Itoa(*ih.ItemID)
		}
		if it := items[k]; it != nil && ih.House != nil {
			it.Own[*ih.House] = ih
		}
	}
	var unknown []string
	out := make([]FlagItem, 0, len(order))
	sort.Strings(order)
	for _, k := range order {
		it := items[k]
		if it.Units <= 0 {
			continue // all sold; the gold is on its way by mail
		}
		if c := costs[k]; c[1] > 0 {
			it.UnitCost = c[0] / c[1]
		}
		for _, h := range []int{HouseAlliance, HouseBlackwater} {
			it.OwnST[h] = own[k].SellThrough(h)
		}
		var most int64
		for m, n := range methodUnits[k] {
			if n > most || (n == most && m < it.Method) {
				it.Method, most = m, n
			}
		}
		if it.Method != "" {
			it.MethodST = methodST[it.Method]
		}
		for h, r := range mkt[k] {
			it.Market[h] = r
			if unvendorable(r.ItemClass) {
				it.Unvendorable = true
			}
			if it.VendorSell == 0 {
				it.VendorSell = r.VendorSell
			}
		}
		if p := posts[k]; p != nil {
			for h, r := range it.Market {
				it.Market[h] = withOwnSales(r, p.ownSales[h], now)
			}
		}
		if p := posts[k]; p != nil {
			if p.unsoldSince > 0 && it.Units > 0 {
				it.UnsoldDays = round1(now.Sub(time.Unix(p.unsoldSince, 0)).Hours() / 24)
			}
			if it.VendorSell == 0 {
				it.VendorSell = p.vendorSell
			}
			if it.Here == 0 {
				it.Here = p.lastHouse
			}
			if it.ListPrice == 0 && it.Listed > 0 && p.lastHouse == it.Here {
				it.ListPrice = p.lastUnit
			}
			if it.Here != 0 {
				it.Drain = p.drain[it.Here]
				if t, ok := p.firstPost[it.Here]; ok {
					it.DrainDays = math.Min(now.Sub(time.Unix(t, 0)).Hours()/24, DrainWindow.Hours()/24)
				}
				if r := p.runs[it.Here]; r != nil && r.fails < StepDownSteps {
					it.Stepping = true
				}
			}
		}
		if mkt.lowFloor(k) == 0 && it.ListPrice == 0 {
			unknown = append(unknown, it.Name)
		}
		out = append(out, *it)
	}
	return out, unknown
}

func runFlags(now time.Time, intervalH int) (*FlagReport, error) {
	r, _, _, err := runFlagsWith(now, intervalH)
	return r, err
}

// runFlagsWith is runFlags, also returning the items it judged and the
// posts it read (advice.go builds on both).
func runFlagsWith(now time.Time, intervalH int) (*FlagReport, []FlagItem, map[string]*postInfo, error) {
	r := &FlagReport{Generated: now.UTC(), IntervalH: intervalH, Flags: []Flag{}, Unknown: []string{}, Notes: []string{}}
	_, ledger, hs, mkt, err := gatherPortfolio(now, intervalH, nil)
	if err != nil {
		return nil, nil, nil, err
	}
	if len(heldItems(hs)) == 0 {
		r.Notes = append(r.Notes, "no holdings snapshot: items come from the ledger only (bought or posted by "+BankAlt+")")
	}
	posts, err := readPosts(now)
	if err != nil {
		r.Notes = append(r.Notes, err.Error()+"; vendor prices of gear unknown, deposits counted at 1c")
		posts = map[string]*postInfo{}
	}
	if n := countLapsed(posts, hs, now); n > 0 {
		r.Notes = append(r.Notes, fmt.Sprintf("%d listings ran out since the last save with no expiry logged yet: counted as expired", n))
	}
	own, err := readOwn(now, map[string]int{})
	if err != nil {
		r.Notes = append(r.Notes, err.Error()+"; own sell-through unknown, p from the market")
	}
	items, unknown := flagItems(ledger, hs, mkt, posts, own, now)
	if entries, jerr := readJournal(now.Add(-Lookback)); jerr == nil {
		fits, ferr := marketFits(entries, now)
		r.Notes = append(r.Notes, fitNotes(fits, ferr, HouseAlliance, HouseBlackwater)...)
		for i := range items {
			items[i].Fits = fits
		}
	}
	r.Evaluated, r.Unknown = len(items), unknown
	if unknown == nil {
		r.Unknown = []string{}
	}
	// A probe in its window lists on its plan's house whatever the stop and
	// move rules say (planEntry.probing), so it is not flagged.
	plans := map[string]planEntry{}
	if recs, perr := readPlanRecords(plansDir()); perr != nil {
		r.Notes = append(r.Notes, perr.Error()+"; probes can't be told apart and are flagged like any item")
	} else {
		plans = planEntries(recs, now)
	}
	var probes []string
	for _, it := range items {
		if planFor(plans, it).probing(it.Here, posts[it.Key]) {
			probes = append(probes, it.Name)
			continue
		}
		if f := flagItem(it, intervalH); f != nil {
			r.Flags = append(r.Flags, *f)
		}
	}
	if len(probes) > 0 {
		sort.Strings(probes)
		r.Notes = append(r.Notes, fmt.Sprintf("not judged, probes within %dh of their plan (they list on the plan's house to learn their sell-through): %s",
			int(ProbeWindow.Hours()), strings.Join(probes, ", ")))
	}
	sort.SliceStable(r.Flags, func(i, j int) bool {
		a, b := r.Flags[i], r.Flags[j]
		if a.GoldPerDay != b.GoldPerDay {
			return a.GoldPerDay > b.GoldPerDay
		}
		return a.GainIfMoved > b.GainIfMoved
	})
	return r, items, posts, nil
}

func writeFlagsMarkdown(w io.Writer, r *FlagReport) {
	fmt.Fprintf(w, "## Wrong-house flags (%dh listings)\n\n", r.IntervalH)
	fmt.Fprintf(w, "%d items held or listed on %s; %d flagged. Expected = for all units over the %dh selling horizon, relisted every %dh: the chance each sells within its listings (P per listing) × net, less the deposits of the listings expected to expire; net is the price after the cut less the vendor price (0 for recipes, which merchants won't buy), since what was paid is spent either way. The p shown is per listing. Drain/day is deposits actually lost per day on the item at its house over the last 7 days; gain if moved is an opportunity over the horizon, not a cost.\n\n",
		r.Evaluated, BankAlt, len(r.Flags), max(HorizonH, r.IntervalH), r.IntervalH)
	for _, n := range r.Notes {
		fmt.Fprintf(w, "- %s\n", n)
	}
	if len(r.Unknown) > 0 {
		fmt.Fprintf(w, "- No price on either house: %s.\n", strings.Join(r.Unknown, ", "))
	}
	if len(r.Notes) > 0 || len(r.Unknown) > 0 {
		fmt.Fprintln(w)
	}
	if len(r.Flags) == 0 {
		fmt.Fprintln(w, "Nothing flagged.")
		return
	}
	fmt.Fprintln(w, "| Item | Units (listed) | Cost/u | Here | Flags | 110: price, p, expected | 116: price, p, expected | Deposits lost / net so far | Drain/day | Gain if moved | Action |")
	fmt.Fprintln(w, "|---|---|---|---|---|---|---|---|---|---|---|")
	for _, f := range r.Flags {
		cols := map[int]string{HouseAlliance: "-", HouseBlackwater: "-"}
		for _, o := range f.Outlook {
			switch {
			case o.Known:
				cols[o.House] = fmt.Sprintf("%s, %s (%s), %s", money(o.Price), pct(o.PSell), o.PSource, money(o.Expected))
			case o.Note != "":
				cols[o.House] = o.Note
			}
		}
		here := "-"
		if f.Here != 0 {
			here = strconv.Itoa(f.Here)
		}
		costU := "own stock"
		if f.UnitCost > 0 {
			costU = money(f.UnitCost)
		}
		gain := "-"
		if f.GainIfMoved > 0 {
			gain = money(f.GainIfMoved)
		}
		fmt.Fprintf(w, "| %s (%s) | %d (%d) | %s | %s | %s | %s | %s | %s / %s | %s | %s | %s |\n",
			f.Name, f.Key, f.Units, f.Listed, costU, here, strings.Join(f.Flags, ", "),
			cols[HouseAlliance], cols[HouseBlackwater], money(f.DepLost), money(f.NetSoFar), money(f.GoldPerDay), gain, f.Action)
	}
	fmt.Fprintln(w)
}

// salesAtOrAbove counts the sales at a price or higher.
func salesAtOrAbove(prices []int64, price int64) int {
	n := 0
	for _, p := range prices {
		if p >= price {
			n++
		}
	}
	return n
}

// auctionP is the chance a copy of an auction sells within one listing:
// the sales per interval at or above its price, shared with the copies at
// or below it, at most AuctionMaxP.
func auctionP(salesPerInterval float64, copies int64) float64 {
	return math.Min(AuctionMaxP, salesPerInterval/float64(copies+1))
}

// ownSale is one of the bank alt's sales: the unit price and when.
type ownSale struct {
	unit int64
	t    int64
}

// withOwnSales adds the bank alt's own sales of an auction key at a house to
// its market sales: certain sales, where the market's rule (a cheapest copy
// vanishing unreplaced) catches about half of ours (the doc's "How sales
// were counted"). A market sale at the same price is taken to be ours and
// not added again. Before, a key needed 3 of our sales there before our
// record counted at all: on 2026-12-08 Blueprint: Anvil, sold on 116 that
// day at its listed 2g 25s 43c, was judged on 116 at a 7% market chance and
// flagged to move. Commodities are left alone: their demand is the market's
// partial fills, which our sales are part of.
func withOwnSales(r MarketRow, sales []ownSale, now time.Time) MarketRow {
	if r.Kind != "auction" || len(sales) == 0 || r.Hours <= 0 {
		return r
	}
	all := append([]int64(nil), r.SalePrices...)
	recent := append([]int64(nil), r.RecentPrices...)
	matched := map[int64]int{} // market sales at a price already taken as ours
	matchedR := map[int64]int{}
	count := func(ps []int64, v int64) int {
		n := 0
		for _, p := range ps {
			if p == v {
				n++
			}
		}
		return n
	}
	recentSince := now.Add(-BargainRecentH * time.Hour).Unix()
	var prices []int64
	for _, s := range sales {
		if s.unit <= 0 {
			continue
		}
		if matched[s.unit] < count(r.SalePrices, s.unit) {
			matched[s.unit]++
		} else {
			all = append(all, s.unit)
			r.Sales++
			r.Buys++
			prices = append(prices, s.unit)
		}
		if s.t >= recentSince {
			if matchedR[s.unit] < count(r.RecentPrices, s.unit) {
				matchedR[s.unit]++
			} else {
				recent = append(recent, s.unit)
			}
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i] < all[j] })
	sort.Slice(recent, func(i, j int) bool { return recent[i] < recent[j] })
	r.SalePrices, r.RecentPrices = all, recent
	if len(prices) > 0 {
		r.SaleMedian = medianOf(all)
	}
	return r
}

// moveGain is what listing on the other house expects over the horizon
// beyond listing here (all of it when here can't be judged).
func moveGain(here, other HouseOutlook) int64 {
	if !here.Known {
		return other.Expected
	}
	return other.Expected - here.Expected
}

// gearMethods are the methods that buy gear one copy a key at a time.
var gearMethods = map[string]bool{"gear": true, "highend": true, "bargain": true}

// methodSellThrough is each gear method's own sell-through by house over the
// lookback, from its lots posted at one house only (a lot moved between
// houses can't say where it sold). Cancels count as listings, as OwnStats
// counts them, and are left out of the rate.
func methodSellThrough(lots []Lot, now time.Time) map[string]map[int]OwnSellThrough {
	since := now.Add(-Lookback)
	out := map[string]map[int]OwnSellThrough{}
	for _, l := range lots {
		if !gearMethods[l.Method] || len(l.Houses) != 1 || l.lastEvent().Before(since) {
			continue
		}
		if out[l.Method] == nil {
			out[l.Method] = map[int]OwnSellThrough{}
		}
		h := l.Houses[0]
		s := out[l.Method][h]
		s.Listings += l.Listings
		s.Sold += int(l.Sold)
		s.Expired += int(l.Expired)
		s.Cancelled += int(l.Cancelled)
		out[l.Method][h] = s
	}
	return out
}
