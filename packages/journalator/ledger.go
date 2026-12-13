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
vendor come out of the oldest units held. Journalator can log a purchase or
an expiry after the units were posted: one logged up to 10 minutes after a
post that had too few units in bags takes the post's time, and supplies it.

A buy belongs to a trading method through the plan records that wow-trade
plan writes (<plans>/*.json, {"name", "created", "interval_h", "items":
[{"item_id", "key", "name", "method", "buy_house", "sell_house", "qty",
"max_unit", "list_unit"}]}): the first plan, by created, with an item of the
same item id, created <= buy time <= created + 24h, and unit price <=
max_unit. Buys no plan claims are "unmanaged".

Journalator logs a purchase only when its item is taken from the mail. A
purchase letter still in a mailbox is a buy too: our AuctionatorNeutralHouse
addon's holdings snapshot (AuctionatorNeutralHouse.lua next to
Journalator.lua, or --item-data) records each one with what was paid, and
its time is when the letter was sent (auction mail is kept 30 days, so 30
less its days left). Its lot has pending true; once the item is taken,
Journalator's invoice replaces it.

Flags:
  --character NAME  only this character, such as "Bankalt Gur" (any case)
  --plans DIR       plan records (default $WOW_TRADE_PLANS, else
                    ~/.local/share/wow-trade/plans; a missing directory
                    means no plans)
  --item-data FILE  as for dump
  --events          also follow the character's gold and mailed items, and
                    print one event line per change to its gold, stock or
                    deposits (needs --character; for wow-trade books)

With --events, items mailed to the character by another character are a
lot of their own (own stock, cost 0) from when they were sent, and items it
mails away leave its oldest units held. Without it neither is followed.

Lot lines ("type": "lot"), copper unless named otherwise:
  id (the lot's number, which event lines refer to), character, method, plan (its name, or null), own_stock, item (name),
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
  pending (the buy is a purchase letter still in the mail), last_event_utc.

Item and house lines ("type": "item_house"), per item (key, or name when
the key is unknown) and house (110, 116 or null when unknown):
  item, item_id, key, house, listings (posts), listed_units, sold (units),
  expired, cancelled, sell_through (sold / (sold + expired): cancels to
  reprice are left out,
  as wow-trade counts it; null with none of them), net (sales after the cut), deposits_lost.

Event lines ("type": "event", --events only), oldest first, after the
others: time, time_utc, kind, item, key, units, pieces ([{lot, units}]: the
lots units came into or went out of), gold (the change to the character's
gold), deposit (the change to deposits on its live auctions), gross, cut,
deposit_gain (a sale's refunded deposit beyond what its posts paid for its
units), counterparty, own (the counterparty is a character in these logs).
Kinds:
  buy            a buyer invoice: pieces is the new lot; gold -value
  own_stock      units posted, sold or expired with no lot to take them from
  mail_in        a letter another character sent it: pieces is a new lot of
                 its items; gold +money
  post           gold -deposit, deposit +deposit
  sale           pieces sold; gross, cut; deposit -(its posts' share);
                 gold +(gross - cut + the invoice's refunded deposit)
  failure        an expiry or cancellation: units back to bags; deposit -lost
  vendor_sale    pieces sold to a merchant (units may exceed the pieces' when
                 no lot holds them); gold +price
  vendor_buy     a purchase or buyback from a merchant: pieces is a new lot
                 at what it cost; gold -price
  mail_out       a letter it sent: pieces are the items that left its lots;
                 gold -money
  postage        gold -sendCost
  mail_received  a letter from a character not in these logs: gold +money
  trade          gold +moneyIn -moneyOut
  taxi, repair, training  gold -money
  loot, quest    gold +money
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
	id                                 int
	character, item, key, method, plan string
	itemID                             int64
	hasID, ownStock, pending           bool
	bought, units, cost                int64
	held, listed, sold, expired        int64
	cancelled, vendored, mailed        int64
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

// Event orders past the auction house's: in one second, mail arrives before
// it is posted, and buys come before what is done with them.
const (
	orderNone      = -100
	orderMailIn    = -2
	orderVendorBuy = -1
	// A purchase or failure moved before the post that used its units.
	orderMoved   = -3
	orderMailOut = 5
	orderMoney   = 6
)

// normName is a character name compared any case, with spaces and dashes
// dropped ("Bankalt-Gur" is "Bankalt Gur").
func normName(s string) string {
	return strings.ToLower(strings.NewReplacer(" ", "", "-", "").Replace(s))
}

// mailItem is an item in a letter: its key and name from the link.
type mailItem struct {
	key, name string
	itemID    int64
	hasID     bool
	units     int64
}

func mailItems(e Entry) []mailItem {
	t := getTable(e.Fields, "items")
	if t == nil {
		return nil
	}
	var out []mailItem
	for _, v := range t.Array() {
		it, _ := v.(*Table)
		link := getString(it, "itemLink")
		n, ok := getInt(it, "quantity")
		if !ok || n < 1 {
			n = 1
		}
		m := mailItem{units: n}
		if k, ok := linkKey(link); ok {
			m.key = k
			m.itemID, m.hasID = keyItemID(k)
		}
		if i := strings.Index(link, "|h["); i >= 0 {
			m.name, _, _ = strings.Cut(link[i+3:], "]")
		}
		if m.key == "" && m.name == "" {
			continue
		}
		out = append(out, m)
	}
	return out
}

// ledgerEvent is a change to the character's gold, stock or deposits.
type ledgerEvent struct {
	t                               int64
	kind, item, key, counterparty   string
	own                             bool
	units                           int64
	pieces                          []alloc
	gold, deposit, gross, cut, gain int64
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

func ledger(w io.Writer, entries []Entry, data *ItemData, commodities map[int64]bool, plans []Plan, opts options) error {
	if opts.sections != nil || opts.since != nil {
		return fmt.Errorf("ledger takes no --section or --since: lots need the whole log")
	}
	anns := annotate(entries, data)
	chargeDeposits(entries, anns, data, commodities)
	type event struct {
		t     int64
		order int // buys, posts, sales, failures, vendor sales in one second
		i     int
	}
	// With --events: the characters in the logs (to tell the owner's own
	// mail from other players'), and the character's name as its entries
	// spell it (mail to it is matched in any case).
	own := map[string]bool{}
	self := opts.character
	for i, e := range entries {
		own[normName(anns[i].Character)] = true
		if opts.keepCharacter(e) && anns[i].Character != "" {
			self = anns[i].Character
		}
	}
	var events []event
	for i, e := range entries {
		t := anns[i].At
		if !opts.keepCharacter(e) {
			if opts.events && e.Section == "BasicMailSent" && normName(getString(e.Fields, "recipient")) == normName(opts.character) {
				events = append(events, event{t, orderMailIn, i})
			}
			continue
		}
		order := orderNone
		if opts.events {
			switch e.Section {
			case "BasicMailSent":
				order = orderMailOut
			case "BasicMailReceived":
				if !own[normName(getString(e.Fields, "sender"))] {
					order = orderMoney
				}
			case "Trades", "Taxis", "VendorRepairs", "TrainingCosts", "LootContainers", "Questing":
				order = orderMoney
			case "Vendoring":
				if getString(e.Fields, "vendorType") != "sell" {
					order = orderVendorBuy
				}
			}
		}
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
		if anns[i].Moved {
			order = orderMoved
		}
		if order != orderNone {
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
	addLot := func(id string, l *lot) *lot {
		l.id = len(lots)
		l.method, l.houses = "unmanaged", map[int]bool{}
		lots = append(lots, l)
		byIdentity[id] = append(byIdentity[id], l)
		return l
	}
	newLot := func(e Entry, a Ann, at int64) *lot {
		return addLot(identity(e, a), &lot{
			character: a.Character, item: getString(e.Fields, "itemName"), key: a.Key,
			itemID: a.ItemID, hasID: a.HasID, bought: at, last: at,
		})
	}
	// mailIdentity is identity for an item in a letter to or from the
	// character.
	mailIdentity := func(m mailItem) string {
		if m.key != "" {
			return self + "\x00" + m.key
		}
		return self + "\x00name:" + m.name
	}
	// takeHeld takes n units held in bags from the identity's lots, oldest
	// first.
	takeHeld := func(id string, n int64) []alloc {
		var out []alloc
		for _, l := range byIdentity[id] {
			if n == 0 {
				break
			}
			if k := min(n, l.held); k > 0 {
				l.held -= k
				out = append(out, alloc{l, k})
				n -= k
			}
		}
		return out
	}
	var evs []ledgerEvent
	emit := func(le ledgerEvent) {
		if opts.events {
			evs = append(evs, le)
		}
	}
	itemEvent := func(kind string, t int64, e Entry, a Ann, units int64, pieces []alloc) ledgerEvent {
		return ledgerEvent{t: t, kind: kind, item: getString(e.Fields, "itemName"), key: a.Key, units: units, pieces: pieces}
	}
	emitOwn := func(t int64, e Entry, a Ann, l *lot) {
		emit(itemEvent("own_stock", t, e, a, l.units, []alloc{{l, l.units}}))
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
		order := ev.order
		if order == orderMoved {
			order = 0
			if e.Section == "Failures" {
				order = 3
			}
		}
		switch order {
		case 0: // buy
			l := newLot(e, a, ev.t)
			l.units, l.held = n, n
			l.cost, _ = getInt(e.Fields, "value")
			l.pending = e.Store == pendingStore
			if a.HasID {
				logged, _ := e.Time()
				if p, it := planFor(plans, a.ItemID, logged, l.cost, n); p != nil {
					l.method, l.plan = it.Method, p.Name
				}
			}
			le := itemEvent("buy", ev.t, e, a, n, []alloc{{l, n}})
			le.gold = -l.cost
			emit(le)
		case 1: // post
			dep, _ := getInt(e.Fields, "deposit")
			ls := &ledgerListing{house: a.House, unitsLeft: n, depositLeft: dep}
			listings[ev.i] = ls
			ls.allocs = takeHeld(id, n)
			need := n
			for _, al := range ls.allocs {
				need -= al.units
			}
			if need > 0 {
				l := ownStock(e, a, ev.t, need)
				ls.allocs = append(ls.allocs, alloc{l, need})
				emitOwn(ev.t, e, a, l)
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
			le := itemEvent("post", ev.t, e, a, n, nil)
			le.gold, le.deposit = -dep, dep
			emit(le)
		case 2: // sale
			value, _ := getInt(e.Fields, "value")
			cons, _ := getInt(e.Fields, "consignment")
			refund, _ := getInt(e.Fields, "deposit")
			net := value - cons
			s := sum(e, a, a.House)
			s.sold += n
			s.net += net
			var pieces []alloc
			var posted int64 // the deposit its posts paid for these units
			for _, m := range a.Matches {
				ls := listings[m.Post]
				got, dep := ls.take(m.Units)
				ls.ended(got)
				posted += dep
				pieces = append(pieces, got...)
			}
			if a.Unmatched > 0 {
				// Posted before the logs begin.
				l := ownStock(e, a, ev.t, a.Unmatched)
				l.listed = a.Unmatched
				l.listings, l.finished = 1, 1
				l.houses[a.House] = true
				pieces = append(pieces, alloc{l, a.Unmatched})
				emitOwn(ev.t, e, a, l)
			}
			shareOut(net, n, pieces, func(l *lot, k, share int64) {
				l.listed -= k
				l.sold += k
				l.net += share
				l.finish(k, ev.t)
				l.last = ev.t
			})
			le := itemEvent("sale", ev.t, e, a, n, pieces)
			le.gross, le.cut = value, cons
			le.gold, le.deposit, le.gain = net+refund, -posted, refund-posted
			emit(le)
		case 3: // expiry or cancellation
			cancelled := getString(e.Fields, "failedType") == "cancelled"
			s := sum(e, a, a.House)
			if cancelled {
				s.cancelled += n
			} else {
				s.expired += n
			}
			var pieces []alloc
			var lost int64
			for _, m := range a.Matches {
				ls := listings[m.Post]
				got, dep := ls.take(m.Units)
				if !cancelled {
					ls.ended(got)
				}
				s.depositsLost += dep
				lost += dep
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
				emitOwn(ev.t, e, a, l)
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
			le := itemEvent("failure", ev.t, e, a, n, pieces)
			le.deposit = -lost
			emit(le)
		case 4: // vendor sale: out of the oldest units held
			price, _ := getInt(e.Fields, "unitPrice")
			pieces := takeHeld(id, n)
			for _, p := range pieces {
				p.lot.vendored += p.units
				p.lot.net += price * p.units
				p.lot.finish(p.units, ev.t)
				p.lot.last = ev.t
			}
			le := itemEvent("vendor_sale", ev.t, e, a, n, pieces)
			le.gold = price * n
			emit(le)
		case orderVendorBuy: // a purchase or buyback: a lot at what it cost
			price, _ := getInt(e.Fields, "unitPrice")
			l := newLot(e, a, ev.t)
			l.units, l.held, l.cost = n, n, price*n
			le := itemEvent("vendor_buy", ev.t, e, a, n, []alloc{{l, n}})
			le.gold = -l.cost
			emit(le)
		case orderMailIn: // another character's letter to this one
			sender := a.Character
			money, _ := getInt(e.Fields, "money")
			le := ledgerEvent{t: ev.t, kind: "mail_in", counterparty: sender, own: true, gold: money}
			for _, m := range mailItems(e) {
				l := addLot(mailIdentity(m), &lot{
					character: self, item: m.name, key: m.key, itemID: m.itemID, hasID: m.hasID,
					ownStock: true, bought: ev.t, last: ev.t, units: m.units, held: m.units,
				})
				le.pieces = append(le.pieces, alloc{l, m.units})
				le.units += m.units
			}
			emit(le)
		case orderMailOut:
			to := getString(e.Fields, "recipient")
			isOwn := own[normName(to)]
			money, _ := getInt(e.Fields, "money")
			le := ledgerEvent{t: ev.t, kind: "mail_out", counterparty: to, own: isOwn, gold: -money}
			for _, m := range mailItems(e) {
				le.pieces = append(le.pieces, takeHeld(mailIdentity(m), m.units)...)
				le.units += m.units
			}
			for _, p := range le.pieces {
				p.lot.mailed += p.units
				p.lot.last = ev.t
			}
			emit(le)
			if cost, _ := getInt(e.Fields, "sendCost"); cost != 0 {
				emit(ledgerEvent{t: ev.t, kind: "postage", counterparty: to, own: isOwn, gold: -cost})
			}
		case orderMoney:
			le := ledgerEvent{t: ev.t}
			money, _ := getInt(e.Fields, "money")
			switch e.Section {
			case "BasicMailReceived":
				le.kind, le.counterparty, le.gold = "mail_received", getString(e.Fields, "sender"), money
			case "Trades":
				in, _ := getInt(e.Fields, "moneyIn")
				out, _ := getInt(e.Fields, "moneyOut")
				le.kind, le.counterparty, le.gold = "trade", getString(e.Fields, "player"), in-out
				le.own = own[normName(le.counterparty)]
			case "Taxis":
				le.kind, le.gold = "taxi", -money
			case "VendorRepairs":
				le.kind, le.gold = "repair", -money
			case "TrainingCosts":
				le.kind, le.gold = "training", -money
			case "LootContainers":
				le.kind, le.gold = "loot", money
			case "Questing":
				reward, _ := getInt(e.Fields, "rewardMoney")
				le.kind, le.gold = "quest", reward
			}
			if le.gold != 0 {
				emit(le)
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
			ID           int     `json:"id"`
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
			Pending      bool    `json:"pending"`
			LastEventUTC string  `json:"last_event_utc"`
		}{
			"lot", l.id, l.character, l.method, plan, l.ownStock, l.item,
			nullable(l.hasID, l.itemID), nullable(l.key != "", l.key),
			l.bought, utc(l.bought), l.units, round2(l.unitCost()), l.cost, houses, l.listings, l.finished,
			l.sold, l.expired, l.cancelled, l.vendored, l.listed, l.held,
			l.net, l.depositsLost, depositsOut[l], costSold, l.net - costSold - l.depositsLost,
			round2(goldDays), status, l.pending, utc(l.last),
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

	type piece struct {
		Lot   int   `json:"lot"`
		Units int64 `json:"units"`
	}
	for _, le := range evs {
		pieces := []piece{}
		for _, p := range le.pieces {
			pieces = append(pieces, piece{p.lot.id, p.units})
		}
		if err := writeJSONLine(w, struct {
			Type         string  `json:"type"`
			Time         int64   `json:"time"`
			TimeUTC      string  `json:"time_utc"`
			Kind         string  `json:"kind"`
			Item         any     `json:"item"`
			Key          any     `json:"key"`
			Units        int64   `json:"units"`
			Pieces       []piece `json:"pieces"`
			Gold         int64   `json:"gold"`
			Deposit      int64   `json:"deposit"`
			Gross        int64   `json:"gross"`
			Cut          int64   `json:"cut"`
			DepositGain  int64   `json:"deposit_gain"`
			Counterparty any     `json:"counterparty"`
			Own          bool    `json:"own"`
		}{
			"event", le.t, utc(le.t), le.kind, nullable(le.item != "", le.item), nullable(le.key != "", le.key),
			le.units, pieces, le.gold, le.deposit, le.gross, le.cut, le.gain,
			nullable(le.counterparty != "", le.counterparty), le.own,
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
