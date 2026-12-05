package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const ledgerUsage = `usage: journalator ledger [flags] [path]

Follows every lot from its buy to its outcome and prints one JSON line per
lot, then one per item and house. A lot is a buyer invoice, or units posted
with no buy left to take them from (own stock: cost 0, method "unmanaged").
Each character's posts take units from its lots of the item oldest first; a
sale or expiry goes back to the posts it came from (see dump's house
matching), so a relist after an expiry stays in the same lot. Units sold to a
vendor come out of the oldest units held.

A buy belongs to a trading method through the plan records that wow-trade
plan writes (<plans>/*.json, {"name", "created", "interval_h", "items":
[{"item_id", "key", "name", "method", "buy_house", "sell_house", "qty",
"max_unit", "list_unit"}]}): the first plan, by created, with an item of the
same item id, created <= buy time <= created + 24h, and unit price <=
max_unit. Buys no plan claims are "unmanaged".

Flags:
  --character NAME  only this character, such as "Bankalt Gur" (any case)
  --plans DIR       plan records (default $WOW_TRADE_PLANS, else
                    ~/.local/share/wow-trade/plans; a missing directory
                    means no plans)
  --item-data FILE  as for dump

Lot lines ("type": "lot"), copper unless named otherwise:
  character, method, plan (its name, or null), own_stock, item (name),
  item_id, key, bought (unix time: the buyer invoice, or the first post for
  own stock), bought_utc, units, unit_cost, cost, houses (where posted),
  listings (posts that took units from the lot), finished (those posts that
  have ended with some of the lot's units sold or expired; a post wholly
  cancelled, or still up, is not finished), sold, expired, cancelled,
  vendored, listed (on the auction house now), held (back in bags, or not
  yet posted), net (received from sales after the cut, plus vendor sales),
  deposits_lost (deposits of the lot's expired and cancelled units),
  deposits_out (deposits of its units listed now), cost_sold (cost of the
  units sold or vendored), realised (net - cost_sold - deposits_lost),
  gold_days (gold of cost tied up x days: each unit until it sold, or until
  now), status (sold: nothing left; open: units listed; expired-held: units
  back in bags after an expiry or cancellation; held: bought, never posted),
  last_event_utc.

Item and house lines ("type": "item_house"), per item (key, or name when
the key is unknown) and house (110, 116 or null when unknown):
  item, item_id, key, house, listings (posts), listed_units, sold (units),
  expired, cancelled, sell_through (sold / (sold + expired): cancels to
  reprice are left out,
  as wow-trade counts it; null with none of them), net (sales after the cut), deposits_lost.
`

// Plan is a plan record that wow-trade plan writes.
type Plan struct {
	Name      string     `json:"name"`
	Created   int64      `json:"created"`
	IntervalH float64    `json:"interval_h"`
	Items     []PlanItem `json:"items"`
}

// PlanItem is one item a plan bought.
type PlanItem struct {
	ItemID    int64   `json:"item_id"`
	Key       string  `json:"key"`
	Name      string  `json:"name"`
	Method    string  `json:"method"`
	BuyHouse  int     `json:"buy_house"`
	SellHouse int     `json:"sell_house"`
	Qty       int64   `json:"qty"`
	MaxUnit   float64 `json:"max_unit"`
	ListUnit  float64 `json:"list_unit"`
}

// planWindow is how long after a plan is made its buys belong to it.
const planWindow = 24 * 3600

func defaultPlansDir() string {
	if d := os.Getenv("WOW_TRADE_PLANS"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local/share/wow-trade/plans")
}

// LoadPlans reads every plan record in dir, oldest first. A missing
// directory has none.
func LoadPlans(dir string) ([]Plan, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	var plans []Plan
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		var p Plan
		if err := json.Unmarshal(b, &p); err != nil {
			return nil, fmt.Errorf("plan %s: %w", f, err)
		}
		plans = append(plans, p)
	}
	sort.SliceStable(plans, func(i, j int) bool { return plans[i].Created < plans[j].Created })
	return plans, nil
}

// planFor is the plan and item a buy belongs to, if any.
func planFor(plans []Plan, itemID int64, at, value, count int64) (*Plan, *PlanItem) {
	for i := range plans {
		p := &plans[i]
		if at < p.Created || at > p.Created+planWindow {
			continue
		}
		for j := range p.Items {
			it := &p.Items[j]
			if it.ItemID == itemID && float64(value) <= it.MaxUnit*float64(count) {
				return p, it
			}
		}
	}
	return nil, nil
}

type lot struct {
	character, item, key, method, plan string
	itemID                             int64
	hasID, ownStock                    bool
	bought, units, cost                int64
	held, listed, sold, expired        int64
	cancelled, vendored                int64
	net, depositsLost                  int64
	listings                           int
	finished                           int // listings that ended with some of the lot's units sold or expired
	houses                             map[int]bool
	costSeconds                        float64 // copper x seconds tied up by finished units
	last                               int64
}

// unitCost is the lot's cost per unit as a fraction.
func (l *lot) unitCost() float64 { return float64(l.cost) / float64(l.units) }

func (l *lot) finish(units, at int64) {
	l.costSeconds += l.unitCost() * float64(units) * float64(at-l.bought)
}

type alloc struct {
	lot   *lot
	units int64
}

type ledgerListing struct {
	house       int
	unitsLeft   int64
	depositLeft int64
	allocs      []alloc
	// outcome: lots whose units on this listing sold or expired; when the
	// listing has ended each of them has one more finished listing.
	outcome map[*lot]bool
}

// take removes n units from the listing, oldest allocation first, and
// returns where they came from and the deposit share they carried.
func (ls *ledgerListing) take(n int64) ([]alloc, int64) {
	var out []alloc
	dep := int64(0)
	if ls.unitsLeft > 0 {
		dep = ls.depositLeft * min(n, ls.unitsLeft) / ls.unitsLeft
	}
	ls.depositLeft -= dep
	for n > 0 && len(ls.allocs) > 0 {
		a := &ls.allocs[0]
		k := min(n, a.units)
		out = append(out, alloc{a.lot, k})
		a.units -= k
		n -= k
		ls.unitsLeft -= k
		if a.units == 0 {
			ls.allocs = ls.allocs[1:]
		}
	}
	return out, dep
}

// ended records that the pieces' lots sold or expired units on the listing.
func (ls *ledgerListing) ended(pieces []alloc) {
	if ls.outcome == nil {
		ls.outcome = map[*lot]bool{}
	}
	for _, p := range pieces {
		ls.outcome[p.lot] = true
	}
}

type itemHouse struct {
	item, key                        string
	itemID                           int64
	hasID                            bool
	house                            int
	listings                         int
	listed, sold, expired, cancelled int64
	net, depositsLost                int64
}

func ledger(w io.Writer, entries []Entry, data *ItemData, plans []Plan, opts options) error {
	if opts.sections != nil || opts.since != nil {
		return fmt.Errorf("ledger takes no --section or --since: lots need the whole log")
	}
	anns := annotate(entries, data)
	type event struct {
		t     int64
		order int // buys, posts, sales, failures, vendor sales in one second
		i     int
	}
	var events []event
	for i, e := range entries {
		if !opts.keepCharacter(e) {
			continue
		}
		t, _ := e.Time()
		order := -1
		switch e.Section {
		case "Invoices":
			switch getString(e.Fields, "invoiceType") {
			case "buyer":
				order = 0
			case "seller":
				order = 2
			}
		case "Posting":
			order = 1
		case "Failures":
			order = 3
		case "Vendoring":
			if getString(e.Fields, "vendorType") == "sell" {
				order = 4
			}
		}
		if order >= 0 {
			events = append(events, event{t, order, i})
		}
	}
	sort.SliceStable(events, func(a, b int) bool {
		if events[a].t != events[b].t {
			return events[a].t < events[b].t
		}
		return events[a].order < events[b].order
	})

	var lots []*lot
	byIdentity := map[string][]*lot{}
	listings := map[int]*ledgerListing{}
	summary := map[string]*itemHouse{}
	var summaryOrder []string
	sum := func(e Entry, a Ann, house int) *itemHouse {
		item := a.Key
		if item == "" {
			item = "name:" + getString(e.Fields, "itemName")
		}
		k := item + "\x00" + itoa(int64(house))
		s := summary[k]
		if s == nil {
			s = &itemHouse{item: getString(e.Fields, "itemName"), key: a.Key, itemID: a.ItemID, hasID: a.HasID, house: house}
			summary[k] = s
			summaryOrder = append(summaryOrder, k)
		}
		return s
	}
	newLot := func(e Entry, a Ann, at int64) *lot {
		l := &lot{
			character: a.Character, item: getString(e.Fields, "itemName"), key: a.Key,
			itemID: a.ItemID, hasID: a.HasID, method: "unmanaged", bought: at, last: at,
			houses: map[int]bool{},
		}
		lots = append(lots, l)
		id := identity(e, a)
		byIdentity[id] = append(byIdentity[id], l)
		return l
	}
	// ownStock is a lot of units that turned up without a buy in the logs.
	ownStock := func(e Entry, a Ann, at, units int64) *lot {
		l := newLot(e, a, at)
		l.ownStock = true
		l.units = units
		return l
	}
	// shareOut splits total over units taken in pieces, the remainder to
	// the last piece.
	shareOut := func(total, units int64, pieces []alloc, f func(l *lot, k, share int64)) {
		left := total
		for i, p := range pieces {
			share := total * p.units / units
			if i == len(pieces)-1 {
				share = left
			}
			left -= share
			f(p.lot, p.units, share)
		}
	}

	for _, ev := range events {
		e, a := entries[ev.i], anns[ev.i]
		id := identity(e, a)
		n := entryCount(e)
		switch ev.order {
		case 0: // buy
			l := newLot(e, a, ev.t)
			l.units, l.held = n, n
			l.cost, _ = getInt(e.Fields, "value")
			if a.HasID {
				if p, it := planFor(plans, a.ItemID, ev.t, l.cost, n); p != nil {
					l.method, l.plan = it.Method, p.Name
				}
			}
		case 1: // post
			dep, _ := getInt(e.Fields, "deposit")
			ls := &ledgerListing{house: a.House, unitsLeft: n, depositLeft: dep}
			listings[ev.i] = ls
			need := n
			for _, l := range byIdentity[id] {
				if need == 0 {
					break
				}
				if k := min(need, l.held); k > 0 {
					l.held -= k
					ls.allocs = append(ls.allocs, alloc{l, k})
					need -= k
				}
			}
			if need > 0 {
				l := ownStock(e, a, ev.t, need)
				ls.allocs = append(ls.allocs, alloc{l, need})
			}
			for _, al := range ls.allocs {
				al.lot.listed += al.units
				al.lot.listings++
				al.lot.houses[a.House] = true
				al.lot.last = ev.t
			}
			s := sum(e, a, a.House)
			s.listings++
			s.listed += n
		case 2: // sale
			value, _ := getInt(e.Fields, "value")
			cons, _ := getInt(e.Fields, "consignment")
			net := value - cons
			s := sum(e, a, a.House)
			s.sold += n
			s.net += net
			var pieces []alloc
			for _, m := range a.Matches {
				ls := listings[m.Post]
				got, _ := ls.take(m.Units)
				ls.ended(got)
				pieces = append(pieces, got...)
			}
			if a.Unmatched > 0 {
				// Posted before the logs begin.
				l := ownStock(e, a, ev.t, a.Unmatched)
				l.listed = a.Unmatched
				l.listings, l.finished = 1, 1
				l.houses[a.House] = true
				pieces = append(pieces, alloc{l, a.Unmatched})
			}
			shareOut(net, n, pieces, func(l *lot, k, share int64) {
				l.listed -= k
				l.sold += k
				l.net += share
				l.finish(k, ev.t)
				l.last = ev.t
			})
		case 3: // expiry or cancellation
			cancelled := getString(e.Fields, "failedType") == "cancelled"
			s := sum(e, a, a.House)
			if cancelled {
				s.cancelled += n
			} else {
				s.expired += n
			}
			var pieces []alloc
			for _, m := range a.Matches {
				ls := listings[m.Post]
				got, dep := ls.take(m.Units)
				if !cancelled {
					ls.ended(got)
				}
				s.depositsLost += dep
				shareOut(dep, m.Units, got, func(l *lot, _, share int64) { l.depositsLost += share })
				pieces = append(pieces, got...)
			}
			if a.Unmatched > 0 {
				l := ownStock(e, a, ev.t, a.Unmatched)
				l.listed = a.Unmatched
				l.listings = 1
				if !cancelled {
					l.finished = 1
				}
				l.houses[a.House] = true
				pieces = append(pieces, alloc{l, a.Unmatched})
			}
			for _, p := range pieces {
				p.lot.listed -= p.units
				p.lot.held += p.units
				if cancelled {
					p.lot.cancelled += p.units
				} else {
					p.lot.expired += p.units
				}
				p.lot.last = ev.t
			}
		case 4: // vendor sale: out of the oldest units held
			price, _ := getInt(e.Fields, "unitPrice")
			need := n
			for _, l := range byIdentity[id] {
				if need == 0 {
					break
				}
				if k := min(need, l.held); k > 0 {
					l.held -= k
					l.vendored += k
					l.net += price * k
					l.finish(k, ev.t)
					l.last = ev.t
					need -= k
				}
			}
		}
	}

	now := opts.now.Unix()
	depositsOut := map[*lot]int64{}
	for _, ls := range listings {
		if ls.unitsLeft == 0 {
			for l := range ls.outcome {
				l.finished++
			}
		}
		if ls.unitsLeft == 0 {
			continue
		}
		for _, al := range ls.allocs {
			depositsOut[al.lot] += ls.depositLeft * al.units / ls.unitsLeft
		}
	}
	utc := func(t int64) string { return time.Unix(t, 0).UTC().Format(time.RFC3339) }
	nullable := func(ok bool, v any) any {
		if !ok {
			return nil
		}
		return v
	}
	for _, l := range lots {
		houses := []int{}
		for h := range l.houses {
			if h != 0 {
				houses = append(houses, h)
			}
		}
		sort.Ints(houses)
		finished := l.sold + l.vendored
		costSold := l.cost * finished / l.units
		goldDays := (l.costSeconds + l.unitCost()*float64(l.units-finished)*float64(max(0, now-l.bought))) / 10000 / 86400
		status := "held"
		switch {
		case l.held == 0 && l.listed == 0:
			status = "sold"
		case l.listed > 0:
			status = "open"
		case l.listings > 0:
			status = "expired-held"
		}
		var plan any
		if l.plan != "" {
			plan = l.plan
		}
		if err := writeJSONLine(w, struct {
			Type         string  `json:"type"`
			Character    string  `json:"character"`
			Method       string  `json:"method"`
			Plan         any     `json:"plan"`
			OwnStock     bool    `json:"own_stock"`
			Item         string  `json:"item"`
			ItemID       any     `json:"item_id"`
			Key          any     `json:"key"`
			Bought       int64   `json:"bought"`
			BoughtUTC    string  `json:"bought_utc"`
			Units        int64   `json:"units"`
			UnitCost     float64 `json:"unit_cost"`
			Cost         int64   `json:"cost"`
			Houses       []int   `json:"houses"`
			Listings     int     `json:"listings"`
			Finished     int     `json:"finished"`
			Sold         int64   `json:"sold"`
			Expired      int64   `json:"expired"`
			Cancelled    int64   `json:"cancelled"`
			Vendored     int64   `json:"vendored"`
			Listed       int64   `json:"listed"`
			Held         int64   `json:"held"`
			Net          int64   `json:"net"`
			DepositsLost int64   `json:"deposits_lost"`
			DepositsOut  int64   `json:"deposits_out"`
			CostSold     int64   `json:"cost_sold"`
			Realised     int64   `json:"realised"`
			GoldDays     float64 `json:"gold_days"`
			Status       string  `json:"status"`
			LastEventUTC string  `json:"last_event_utc"`
		}{
			"lot", l.character, l.method, plan, l.ownStock, l.item,
			nullable(l.hasID, l.itemID), nullable(l.key != "", l.key),
			l.bought, utc(l.bought), l.units, round2(l.unitCost()), l.cost, houses, l.listings, l.finished,
			l.sold, l.expired, l.cancelled, l.vendored, l.listed, l.held,
			l.net, l.depositsLost, depositsOut[l], costSold, l.net - costSold - l.depositsLost,
			round2(goldDays), status, utc(l.last),
		}); err != nil {
			return err
		}
	}

	sort.SliceStable(summaryOrder, func(i, j int) bool {
		a, b := summary[summaryOrder[i]], summary[summaryOrder[j]]
		if a.item != b.item {
			return strings.ToLower(a.item) < strings.ToLower(b.item)
		}
		if a.key != b.key {
			return a.key < b.key
		}
		return a.house < b.house
	})
	for _, k := range summaryOrder {
		s := summary[k]
		var through any
		if n := s.sold + s.expired; n > 0 { // cancels to reprice are left out, as in wow-trade
			through = round2(float64(s.sold) / float64(n))
		}
		if err := writeJSONLine(w, struct {
			Type         string `json:"type"`
			Item         string `json:"item"`
			ItemID       any    `json:"item_id"`
			Key          any    `json:"key"`
			House        any    `json:"house"`
			Listings     int    `json:"listings"`
			ListedUnits  int64  `json:"listed_units"`
			Sold         int64  `json:"sold"`
			Expired      int64  `json:"expired"`
			Cancelled    int64  `json:"cancelled"`
			SellThrough  any    `json:"sell_through"`
			Net          int64  `json:"net"`
			DepositsLost int64  `json:"deposits_lost"`
		}{
			"item_house", s.item, nullable(s.hasID, s.itemID), nullable(s.key != "", s.key),
			nullable(s.house != 0, s.house), s.listings, s.listed, s.sold, s.expired, s.cancelled,
			through, s.net, s.depositsLost,
		}); err != nil {
			return err
		}
	}
	return nil
}

func round2(f float64) float64 {
	if f < 0 {
		return -round2(-f)
	}
	return float64(int64(f*100+0.5)) / 100
}
