// `wow-trade flags`: the wrong-house flags for everything the bank alt holds
// or has listed (epic nix-g01HJ). Expected profit per listing on a house is
// P(sell within the listing) × net − (1 − P) × deposit, P from the user's
// own sell-through there (>= 3 listings) else real buys against the queue.
// "move" when the other house expects more, "stop" when both lose,
// "draining" when deposits lost on the item exceed its net so far.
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
	First      time.Time // first buy or post
	// The item on each house: its market and the user's history there.
	Market map[int]MarketRow
	Own    map[int]ItemHouse
}

// HouseOutlook is one house's expected result for the item.
type HouseOutlook struct {
	House       int     `json:"house"`
	Price       int64   `json:"price"` // unit price we would get: our listing here, the floor elsewhere
	NetUnit     int64   `json:"net_unit"`
	DepositUnit int64   `json:"deposit_unit"`
	PSell       float64 `json:"p_sell"`
	PSource     string  `json:"p_source"` // own or market
	Expected    int64   `json:"expected"` // per listing of all units
	Known       bool    `json:"known"`    // false: no price on that house
}

// Flag is one flagged item.
type Flag struct {
	Key        string         `json:"key"`
	ItemID     int            `json:"item_id"`
	Name       string         `json:"name"`
	Units      int64          `json:"units"`
	Listed     int64          `json:"listed"`
	UnitCost   int64          `json:"unit_cost"`
	Here       int            `json:"here"`
	Flags      []string       `json:"flags"` // move, stop, draining
	GoldPerDay int64          `json:"gold_per_day"`
	Action     string         `json:"action"`
	Outlook    []HouseOutlook `json:"outlook"`
	DepLost    int64          `json:"deposits_lost"`
	NetSoFar   int64          `json:"net_so_far"`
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

// DrainMin is the least deposits lost that count as draining: below it the
// flag is noise from a single expired cheap listing.
const DrainMin = 100 // copper

func otherHouse(h int) int {
	if h == HouseAlliance {
		return HouseBlackwater
	}
	return HouseAlliance
}

// outlook is the item's expected profit per listing on a house.
func outlook(it FlagItem, house, intervalH int) HouseOutlook {
	o := HouseOutlook{House: house}
	m, ok := it.Market[house]
	price := m.Floor
	ours := int64(0)
	if house == it.Here {
		ours = it.Listed
		if it.ListPrice > 0 && it.Listed > 0 {
			price = it.ListPrice
		}
	}
	if price <= 0 {
		return o
	}
	o.Known, o.Price = true, price
	c := cut(house)
	o.NetUnit = int64(float64(price)*(1-c)) - it.UnitCost
	o.DepositUnit = depositFor(it.VendorSell, house, intervalH)
	if ih, okOwn := it.Own[house]; okOwn && ih.Listings >= 3 && ih.SellThrough != nil {
		o.PSell, o.PSource = *ih.SellThrough, "own"
	} else {
		var ahead int64
		if ok {
			if price <= m.Floor {
				ahead = max(0, m.FloorUnits-ours)
			} else {
				ahead = max(0, m.Units-ours)
			}
		}
		var bpi float64
		if ok && m.Hours > 0 {
			bpi = float64(m.Buys) / m.Hours * float64(intervalH)
		}
		o.PSell, o.PSource = pSellMarket(bpi, ahead, int(max(1, it.Units))), "market"
	}
	o.PSell = round2(o.PSell)
	o.Expected = int64(math.Round(float64(it.Units) * (o.PSell*float64(o.NetUnit) - (1-o.PSell)*float64(o.DepositUnit))))
	return o
}

// flagItem applies the rule. Nil when nothing is wrong. Pure, for the tests.
func flagItem(it FlagItem, intervalH int, now time.Time) *Flag {
	perDay := 24 / float64(intervalH)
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
	losing := func(o HouseOutlook) bool { return !o.Known || o.Expected < 0 }
	var cost float64
	switch {
	case here.Known && here.Expected < 0 && losing(other):
		f.Flags = append(f.Flags, "stop")
		cost = float64(-here.Expected) * perDay
		vend := it.VendorSell * it.Units
		actions = append(actions, fmt.Sprintf("stop listing: both houses expect a loss (%s here per listing); vendor for %s or hold",
			money(here.Expected), money(vend)))
	case it.Here != 0 && other.Known && other.Expected > 0 && other.Expected > here.Expected:
		f.Flags = append(f.Flags, "move")
		cost = float64(other.Expected-max(here.Expected, 0)) * perDay
		if !here.Known {
			cost = float64(other.Expected) * perDay
		}
		actions = append(actions, fmt.Sprintf("move to %d: list at %s (expects %s per listing vs %s on %d)",
			other.House, money(other.Price), money(other.Expected), money(here.Expected), it.Here))
	}
	if f.DepLost >= DrainMin && f.DepLost > f.NetSoFar {
		f.Flags = append(f.Flags, "draining")
		days := math.Max(now.Sub(it.First).Hours()/24, 1.0/24*float64(intervalH))
		if d := float64(f.DepLost-f.NetSoFar) / days; d > cost {
			cost = d
		}
		actions = append(actions, fmt.Sprintf("deposits lost %s exceed net %s so far: relist only at a price that sells, or move/stop",
			money(f.DepLost), money(f.NetSoFar)))
	}
	if len(f.Flags) == 0 {
		return nil
	}
	f.GoldPerDay = int64(math.Round(cost))
	f.Action = strings.Join(actions, "; ")
	return f
}

// postInfo is what Journalator's posts say about an item: the deposit per
// unit at a house and length (for its vendor price when the collector has
// none) and the newest post's unit price and house.
type postInfo struct {
	vendorSell int64
	lastHouse  int
	lastUnit   int64
	lastTime   int64
}

// readPosts runs `journalator dump --section Posting` for the bank alt.
func readPosts() (map[string]*postInfo, error) {
	cmd := exec.Command(envOr("JOURNALATOR", "journalator"), "dump", "--section", "Posting", "--character", BankAlt)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("journalator dump: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return parsePosts(&stdout)
}

func parsePosts(r io.Reader) (map[string]*postInfo, error) {
	out := map[string]*postInfo{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		var e struct {
			ItemID    *int   `json:"item_id"`
			Key       string `json:"key"`
			Count     int64  `json:"count"`
			Deposit   int64  `json:"deposit"`
			Buyout    int64  `json:"buyout"`
			House     *int   `json:"house"`
			DurationH *int   `json:"duration_h"`
			Time      int64  `json:"time"`
		}
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		if err := json.Unmarshal(line, &e); err != nil {
			return nil, fmt.Errorf("journalator dump: %v", err)
		}
		k := normKey(e.Key)
		if k == "" && e.ItemID != nil {
			k = strconv.Itoa(*e.ItemID)
		}
		if k == "" || e.Count <= 0 {
			continue
		}
		p := out[k]
		if p == nil {
			p = &postInfo{}
			out[k] = p
		}
		if e.House != nil && e.DurationH != nil && e.Deposit > 0 {
			if rate := depositRate(*e.House, *e.DurationH); rate > 0 {
				p.vendorSell = int64(math.Round(float64(e.Deposit) / float64(e.Count) / rate))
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
	}
	return out, sc.Err()
}

// flagItems builds the items from the ledger's open lots and the holdings
// snapshot (items no lot accounts for), keyed by item key.
func flagItems(ledger *Ledger, hs []Holding, mkt Market, posts map[string]*postInfo) ([]FlagItem, []string) {
	items := map[string]*FlagItem{}
	costs := map[string][2]int64{} // cost sum, units with a cost
	var order []string
	get := func(k, name string) *FlagItem {
		it := items[k]
		if it == nil {
			it = &FlagItem{Key: k, ItemID: keyItemID(k), Name: name, Market: map[int]MarketRow{}, Own: map[int]ItemHouse{}}
			items[k] = it
			order = append(order, k)
		}
		return it
	}
	for _, l := range ledger.Lots {
		n := l.Listed + l.Held
		if n <= 0 {
			continue
		}
		it := get(l.key(), l.Item)
		it.Units += n
		it.Listed += l.Listed
		if !l.OwnStock && l.UnitCost > 0 {
			c := costs[it.Key]
			c[0] += int64(math.Round(l.UnitCost * float64(n)))
			c[1] += n
			costs[it.Key] = c
		}
		if t := time.Unix(l.Bought, 0); it.First.IsZero() || t.Before(it.First) {
			it.First = t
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
	for _, h := range hs {
		if h.Location == "auction" && h.House != nil && h.Key != nil && sameCharacter(h.Character, BankAlt) {
			if it := items[normKey(*h.Key)]; it != nil {
				it.Here = *h.House
				if h.UnitBuyout != nil {
					it.ListPrice = *h.UnitBuyout
				}
			}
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
		if c := costs[k]; c[1] > 0 {
			it.UnitCost = c[0] / c[1]
		}
		for h, r := range mkt[it.ItemID] {
			it.Market[h] = r
			if it.VendorSell == 0 {
				it.VendorSell = r.VendorSell
			}
		}
		if p := posts[k]; p != nil {
			if it.VendorSell == 0 {
				it.VendorSell = p.vendorSell
			}
			if it.Here == 0 {
				it.Here = p.lastHouse
			}
			if it.ListPrice == 0 && it.Listed > 0 && p.lastHouse == it.Here {
				it.ListPrice = p.lastUnit
			}
		}
		if mkt.lowFloor(it.ItemID) == 0 && it.ListPrice == 0 {
			unknown = append(unknown, it.Name)
		}
		out = append(out, *it)
	}
	return out, unknown
}

func runFlags(now time.Time, intervalH int) (*FlagReport, error) {
	r := &FlagReport{Generated: now.UTC(), IntervalH: intervalH, Flags: []Flag{}, Unknown: []string{}, Notes: []string{}}
	_, ledger, hs, mkt, err := gatherPortfolio(now, intervalH, nil)
	if err != nil {
		return nil, err
	}
	if len(heldItems(hs)) == 0 {
		r.Notes = append(r.Notes, "no holdings snapshot: items come from the ledger only (bought or posted by "+BankAlt+")")
	}
	posts, err := readPosts()
	if err != nil {
		r.Notes = append(r.Notes, err.Error()+"; vendor prices of gear unknown, deposits counted at 1c")
		posts = map[string]*postInfo{}
	}
	items, unknown := flagItems(ledger, hs, mkt, posts)
	r.Evaluated, r.Unknown = len(items), unknown
	if unknown == nil {
		r.Unknown = []string{}
	}
	for _, it := range items {
		if f := flagItem(it, intervalH, now); f != nil {
			r.Flags = append(r.Flags, *f)
		}
	}
	sort.SliceStable(r.Flags, func(i, j int) bool { return r.Flags[i].GoldPerDay > r.Flags[j].GoldPerDay })
	return r, nil
}

func writeFlagsMarkdown(w io.Writer, r *FlagReport) {
	fmt.Fprintf(w, "## Wrong-house flags (%dh listings)\n\n", r.IntervalH)
	fmt.Fprintf(w, "%d items held or listed on %s; %d flagged. Expected per listing = P × net − (1 − P) × deposit, for all units; net is after the cut and the unit cost.\n\n",
		r.Evaluated, BankAlt, len(r.Flags))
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
	fmt.Fprintln(w, "| Item | Units (listed) | Cost/u | Here | Flags | 110: price, p, expected | 116: price, p, expected | Deposits lost / net so far | Gold/day | Action |")
	fmt.Fprintln(w, "|---|---|---|---|---|---|---|---|---|---|")
	for _, f := range r.Flags {
		cols := map[int]string{HouseAlliance: "-", HouseBlackwater: "-"}
		for _, o := range f.Outlook {
			if o.Known {
				cols[o.House] = fmt.Sprintf("%s, %s (%s), %s", money(o.Price), pct(o.PSell), o.PSource, money(o.Expected))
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
		fmt.Fprintf(w, "| %s (%s) | %d (%d) | %s | %s | %s | %s | %s | %s / %s | %s | %s |\n",
			f.Name, f.Key, f.Units, f.Listed, costU, here, strings.Join(f.Flags, ", "),
			cols[HouseAlliance], cols[HouseBlackwater], money(f.DepLost), money(f.NetSoFar), money(f.GoldPerDay), f.Action)
	}
	fmt.Fprintln(w)
}
