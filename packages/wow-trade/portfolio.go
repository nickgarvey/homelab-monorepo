// The method portfolio (`wow-trade status`): the bank alt's gold by trading
// method at cost, each method's realised return and graduation, and the
// target share each should hold (epic nix-g01HJ, "Allocation").
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Method is one asset class: a way of picking trades. Screen returns its
// picks for the run and keeps its whole report in ScreenCtx.Out; a disabled
// method gets no target.
type Method struct {
	ID      string
	Enabled bool
	Screen  func(ScreenCtx) ([]*Pick, []string, error) // picks, notes
	// GraduatedOn, when set, is the date the user graduated the method by
	// hand, ahead of the graduation rule. Demotion still applies.
	GraduatedOn string
	// SliceWeight is the method's weight in the experiment slice while it is
	// unproven: the slice is split in proportion to it (0 counts as 1).
	SliceWeight float64
}

// ScreenCtx is what a screen gets from `wow-trade plan`.
type ScreenCtx struct {
	Now       time.Time
	IntervalH int
	NoGear    bool   // plan --no-gear: skip the gear model
	Tier      string // plan --tier: carry picks only from this table (conservative, balanced, high); "" all
	Out       *ScreenOut
}

// ScreenOut is what the screens hand back to plan beyond their picks.
type ScreenOut struct {
	// Reports are each screen's whole report by method: every pick with its
	// evidence and details, and what the rules dropped.
	Reports map[string]*MethodReport

	// The gear screen runs once for gear and highend.
	gear    map[string]*MethodReport
	gearErr error
	gearRan bool
}

func (o *ScreenOut) keep(r *MethodReport) {
	if o != nil {
		o.Reports[r.Method] = r
	}
}

// methods is the registry, in report order. A new method is one line here.
var methods = []Method{
	{ID: "carry", Enabled: true, Screen: carryScreen, GraduatedOn: "2026-12-04"},
	{ID: "gear", Enabled: true, Screen: gearScreen, SliceWeight: 2}, // highend's share too (the user's call, 2026-12-05)
	{ID: "highend", Enabled: false, Screen: highEndScreen},          // off (the user's call, 2026-12-05)
	{ID: "recipes", Enabled: true, Screen: recipesScreen},
	// bargain has no screen: the addon picks its buys from each scan against
	// the bargain table (wow-trade values), and its lists become plan records.
	{ID: "bargain", Enabled: true},
}

func carryScreen(c ScreenCtx) ([]*Pick, []string, error) {
	r, err := runCarry(c.Now, c.IntervalH) // plan does the sizing
	if err != nil {
		return nil, nil, err
	}
	c.Out.keep(r)
	picks, notes := tierPicks(r.Picks, c.Tier), r.Notes
	if c.Tier != "" {
		notes = append(notes, fmt.Sprintf("only picks in the %s table (--tier): %d of %d", c.Tier, len(picks), len(r.Picks)))
	}
	return picks, notes, nil
}

// tierPicks keeps the picks a tier's table may hold: that tier and the
// safer ones, as planTier does, and the probes, which the epsilon buys
// whatever the tier. "" keeps all.
func tierPicks(picks []*Pick, tier string) []*Pick {
	if tier == "" {
		return picks
	}
	var out []*Pick
	for _, p := range picks {
		if p.Probe || tierRank[p.Tier] >= tierRank[tier] {
			out = append(out, p)
		}
	}
	return out
}

// GearReuseAge: plan reuses the gear model's last output when it is younger
// than this, instead of running the model again (about a minute).
const GearReuseAge = time.Hour

func gearScreen(c ScreenCtx) ([]*Pick, []string, error)    { return gearMethodScreen(c, "gear") }
func highEndScreen(c ScreenCtx) ([]*Pick, []string, error) { return gearMethodScreen(c, "highend") }

// gearMethodScreen is the gear screen's picks for one of its methods (gear,
// highend: isHighEnd). The model runs once per plan.
func gearMethodScreen(c ScreenCtx, method string) ([]*Pick, []string, error) {
	if c.NoGear {
		return nil, []string{"skipped (--no-gear)"}, nil
	}
	var rs map[string]*MethodReport
	var err error
	if c.Out != nil && c.Out.gearRan {
		rs, err = c.Out.gear, c.Out.gearErr
	} else {
		reuse := !GearFresh && gearOutputReusable(c.Now, "candidates_all.csv", GearReuseAge)
		rs, err = runGear(c.Now, GearOptions{IntervalH: c.IntervalH, Reuse: reuse})
		if c.Out != nil {
			c.Out.gear, c.Out.gearErr, c.Out.gearRan = rs, err, true
		}
	}
	if err != nil {
		return nil, nil, err
	}
	r := rs[method]
	c.Out.keep(r)
	if method != "gear" {
		return r.Picks, nil, nil // the shared screen's notes are in gear's
	}
	return r.Picks, r.Notes, nil
}

func recipesScreen(c ScreenCtx) ([]*Pick, []string, error) {
	r, err := runRecipes(c.Now, c.IntervalH)
	if err != nil {
		return nil, nil, err
	}
	c.Out.keep(r)
	return r.Picks, r.Notes, nil
}

func methodByID(id string) (Method, bool) {
	for _, m := range methods {
		if m.ID == id {
			return m, true
		}
	}
	return Method{}, false
}

const unmanaged = "unmanaged"

// Graduation: a method is proven after this many finished listings over
// this many days with a positive realised return after deposits.
const (
	GraduateListings = 20
	GraduateDays     = 3.0
	ReturnWindow     = 7 * 24 * time.Hour
	ProvenSlice      = 1 - CashBuffer - ExperimentSlice // what is left after the buffer and the experiments
)

// Lot is one `journalator ledger` lot line.
type Lot struct {
	Character    string  `json:"character"`
	Method       string  `json:"method"`
	Plan         *string `json:"plan"`
	OwnStock     bool    `json:"own_stock"`
	Item         string  `json:"item"`
	ItemID       *int    `json:"item_id"`
	Key          *string `json:"key"`
	Bought       int64   `json:"bought"`
	Units        int64   `json:"units"`
	UnitCost     float64 `json:"unit_cost"`
	Cost         int64   `json:"cost"`
	Houses       []int   `json:"houses"`
	Listings     int     `json:"listings"`
	Finished     *int    `json:"finished"` // listings ended with a sale or expiry (journalator ledger)
	Sold         int64   `json:"sold"`
	Expired      int64   `json:"expired"`
	Cancelled    int64   `json:"cancelled"`
	Vendored     int64   `json:"vendored"`
	Listed       int64   `json:"listed"`
	Held         int64   `json:"held"`
	Net          int64   `json:"net"`
	DepositsLost int64   `json:"deposits_lost"`
	DepositsOut  int64   `json:"deposits_out"`
	Realised     int64   `json:"realised"`
	GoldDays     float64 `json:"gold_days"` // gold (not copper) × days
	Status       string  `json:"status"`
	LastEventUTC string  `json:"last_event_utc"`
}

// ItemHouse is one `journalator ledger` item_house line.
type ItemHouse struct {
	Item         string   `json:"item"`
	ItemID       *int     `json:"item_id"`
	Key          *string  `json:"key"`
	House        *int     `json:"house"`
	Listings     int      `json:"listings"`
	Sold         int64    `json:"sold"`
	Expired      int64    `json:"expired"`
	SellThrough  *float64 `json:"sell_through"`
	Net          int64    `json:"net"`
	DepositsLost int64    `json:"deposits_lost"`
}

// Ledger is the bank alt's ledger.
type Ledger struct {
	Lots  []Lot
	Items []ItemHouse
}

func (l Lot) key() string {
	if l.Key != nil {
		return normKey(*l.Key)
	}
	if l.ItemID != nil {
		return strconv.Itoa(*l.ItemID)
	}
	return "name:" + strings.ToLower(l.Item)
}

// finished is the lot's listings that ended in a sale or expiry, as the
// ledger counts them. An older ledger without the field: posts less one
// still up, at most the units sold or expired (which counts a post
// cancelled to reprice as finished).
func (l Lot) finished() int {
	if l.Finished != nil {
		return *l.Finished
	}
	open := 0
	if l.Listed > 0 {
		open = 1
	}
	return min(max(0, l.Listings-open), int(l.Sold+l.Expired))
}

func (l Lot) lastEvent() time.Time {
	t, err := time.Parse(time.RFC3339, l.LastEventUTC)
	if err != nil {
		return time.Unix(l.Bought, 0)
	}
	return t
}

// normKey makes holdings' "<id>:" for a plain item the ledger's "<id>".
func normKey(k string) string { return strings.TrimSuffix(k, ":") }

// keyItemID is the item id at the front of a key, 0 if none.
func keyItemID(k string) int {
	if i := strings.IndexByte(k, ':'); i >= 0 {
		k = k[:i]
	}
	n, _ := strconv.Atoi(k)
	return n
}

// readLedger runs `journalator ledger --character <bank alt>`; the plan
// records come from $WOW_TRADE_PLANS or journalator's default, as plan writes.
func readLedger() (*Ledger, error) {
	syncBargains() // the game's bargain lists as plan records first, so the ledger tags their buys
	cmd := exec.Command("journalator", "ledger", "--character", BankAlt, "--plans", plansDir())
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("journalator ledger: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return parseLedger(&stdout)
}

func parseLedger(r io.Reader) (*Ledger, error) {
	out := &Ledger{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var t struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(line, &t); err != nil {
			return nil, fmt.Errorf("journalator ledger: %v", err)
		}
		switch t.Type {
		case "lot":
			var l Lot
			if err := json.Unmarshal(line, &l); err != nil {
				return nil, fmt.Errorf("journalator ledger: %v", err)
			}
			out.Lots = append(out.Lots, l)
		case "item_house":
			var ih ItemHouse
			if err := json.Unmarshal(line, &ih); err != nil {
				return nil, fmt.Errorf("journalator ledger: %v", err)
			}
			out.Items = append(out.Items, ih)
		}
	}
	return out, sc.Err()
}

// MarketRow is one row of sql/market.sql: one item key on one house.
type MarketRow struct {
	House      int     `json:"house"`
	ItemID     int     `json:"item_id"`
	Key        string  `json:"key"`
	Kind       string  `json:"kind"` // commodity or auction; "" when never listed
	Name       string  `json:"name"`
	VendorSell int64   `json:"vendor_sell"`
	ItemClass  string  `json:"item_class"` // Battle.net item class name, e.g. Recipe
	Floor      int64   `json:"floor"`      // lowest unit price on the latest snapshot; 0: none listed
	Units      int64   `json:"units"`      // units listed in all
	Ladder     []Level `json:"ladder"`
	Buys       int64   `json:"buys"`        // units sold over the lookback
	Sales      int64   `json:"sales"`       // sales (fills or auctions) over the lookback
	SaleMedian int64   `json:"sale_median"` // median unit price of those sales
	SalePrices []int64 `json:"sale_prices"` // auctions: each sale's unit price, cheapest first
	// RecentPrices are the auction sales of the last 48h before the latest
	// snapshot, and at least the latest 3, cheapest first: what sells now.
	RecentPrices []int64 `json:"recent_prices"`
	// PriorFloor is a commodity's earlier daily floor (the median daily floor
	// before the settle window) and PriorDays the days it rests on; 0: none.
	PriorFloor int64   `json:"prior_floor"`
	PriorDays  int     `json:"prior_days"`
	Hours      float64 `json:"hours"` // hours of snapshots behind the sales
	Snapshot   string  `json:"snapshot"`
}

// unitsAtOrBelow counts the latest listings priced at or below a price.
func (r MarketRow) unitsAtOrBelow(price int64) int64 {
	var n int64
	for _, l := range r.Ladder {
		if l.Price <= price {
			n += l.Qty
		}
	}
	return n
}

// Market is the market by item key and house.
type Market map[string]map[int]MarketRow

func (m Market) at(key string, house int) (MarketRow, bool) {
	r, ok := m[key][house]
	return r, ok
}

// readMarket runs sql/market.sql for the item keys.
func readMarket(now time.Time, keys []string) (Market, error) {
	out := Market{}
	if len(keys) == 0 {
		return out, nil
	}
	idSet := map[int]bool{}
	for _, k := range keys {
		idSet[keyItemID(k)] = true
	}
	ids := make([]int, 0, len(idSet))
	for id := range idSet {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	var rows []MarketRow
	if err := runSQL("market.sql", map[string]any{
		"wowah_root": wowahRoot(), "ids": ids, "keys": strings.Join(keys, "|"), "lookback": now.Add(-Lookback),
		"settle_h": int(SettleWindow.Hours()),
	}, &rows); err != nil {
		return nil, err
	}
	sell, err := clientSellPrices(ids)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if r.VendorSell == 0 {
			r.VendorSell = sell[r.ItemID]
		}
		if out[r.Key] == nil {
			out[r.Key] = map[int]MarketRow{}
		}
		out[r.Key][r.House] = r
	}
	return out, nil
}

// clientSellPrices are the vendor sell prices the game client's item data
// gives (the gear model's itemdata/, `wow-addons item-data export`), by item
// id. The collector's Battle.net item records lack most gear, and a vendor
// price of 0 made listing look better than selling to a merchant. Empty
// when the export has not been made yet.
func clientSellPrices(ids []int) (map[int]int64, error) {
	path := filepath.Join(gearDir(), "itemdata", "items.parquet")
	if _, err := os.Stat(path); err != nil {
		return map[int]int64{}, nil
	}
	var rows []struct {
		ItemID int   `json:"item_id"`
		Sell   int64 `json:"sell"`
	}
	if err := runSQL("item_sell.sql", map[string]any{"itemdata": path, "ids": ids}, &rows); err != nil {
		return nil, err
	}
	out := make(map[int]int64, len(rows))
	for _, r := range rows {
		out[r.ItemID] = r.Sell
	}
	return out, nil
}

// lowFloor is the lower of the two houses' floors for the key, for valuing
// an item with no known cost; 0 when neither lists it.
func (m Market) lowFloor(key string) int64 {
	var lo int64
	for _, r := range m[key] {
		if r.Floor > 0 && (lo == 0 || r.Floor < lo) {
			lo = r.Floor
		}
	}
	return lo
}

// Locations an item can be at; "held" is bags, bank or mail when there is no
// holdings snapshot to say which.
var locations = []string{"bags", "bank", "mail", "auction", "held"}

// MethodStat is one method's line of the portfolio. Money is copper.
type MethodStat struct {
	Method      string           `json:"method"`
	Enabled     bool             `json:"enabled"`
	sliceWeight float64          // Method.SliceWeight
	HasScreen   bool             `json:"has_screen"`
	State       string           `json:"state"` // graduated, experimental, demoted, inactive, unmanaged
	AtCost      map[string]int64 `json:"at_cost"`
	Holdings    int64            `json:"holdings"`     // sum of at_cost
	DepositsOut int64            `json:"deposits_out"` // deposits of units listed now
	Current     int64            `json:"current"`      // holdings + deposits out
	OpenLots    int              `json:"open_lots"`
	// Returns count only lots with a cost basis: own stock (cost 0) has no
	// gold tied up, so it has no return per gold-day.
	OwnStockLots int `json:"own_stock_lots"`
	// The last 7 days: lots with an event in the window.
	Realised7d int64    `json:"realised_7d"`
	GoldDays7d float64  `json:"gold_days_7d"`
	Return7d   *float64 `json:"return_7d"` // gold earned per gold-day tied up
	// Lifetime, for graduation.
	RealisedAll  int64    `json:"realised_all"`
	GoldDaysAll  float64  `json:"gold_days_all"`
	ReturnAll    *float64 `json:"return_all"`
	Finished     int      `json:"finished_listings"`
	Days         float64  `json:"days"`
	Graduated    bool     `json:"graduated"`
	TargetShare  float64  `json:"target_share"`
	Target       int64    `json:"target"`
	Gap          int64    `json:"gap"` // target − current; positive: underweight
	ValuedAtMkt  int64    `json:"valued_at_market"`
	UnvaluedKeys []string `json:"unvalued,omitempty"` // held items with no cost and no floor
}

// Portfolio is the output of `wow-trade status`.
type Portfolio struct {
	Generated     time.Time `json:"generated"`
	BankAlt       string    `json:"bank_alt"`
	FreshOK       bool      `json:"fresh_ok"`
	FreshProblems []string  `json:"fresh_problems"`
	HoldingsKnown bool      `json:"holdings_known"`
	HoldingsNote  string    `json:"holdings_note,omitempty"`
	FreeGold      *int64    `json:"free_gold"` // null: no holdings snapshot
	MailGold      int64     `json:"mail_gold"`
	Buffer        int64     `json:"buffer"`
	Deployable    *int64    `json:"deployable"`
	Bankroll      int64     `json:"bankroll"`
	NoneGraduated bool      `json:"none_graduated"`
	// LedgerFrom is the bank alt's first lot: every return and span starts there.
	LedgerFrom *time.Time    `json:"ledger_from"`
	Methods    []*MethodStat `json:"methods"`
	Unmanaged  *MethodStat   `json:"unmanaged"`
	Notes      []string      `json:"notes"`
	// ItemAtCost is what the bank alt holds of each item id, listed or not,
	// at cost (own stock and unmanaged items at the lower floor).
	ItemAtCost map[int]int64 `json:"item_at_cost"`
}

// PortfolioInput is everything the portfolio is computed from.
type PortfolioInput struct {
	Now          time.Time
	Ledger       *Ledger
	Holdings     []Holding // all characters; the bank alt's are used
	HoldingsNote string
	Market       Market
	// AssumeDeployable stands in for the bank alt's gold when the snapshot
	// has none (plan --cap with no holdings): the gold is set so that the
	// deployable gold is this.
	AssumeDeployable *int64
}

// heldItems is the bank alt's tradable items in the holdings snapshot, by
// key and location ("auction" for active listings), and the item ids.
func heldItems(hs []Holding) map[string]map[string]int64 {
	out := map[string]map[string]int64{}
	for _, h := range hs {
		if !sameCharacter(h.Character, BankAlt) || h.Location == "gold" || h.Count == nil || h.ItemID == nil {
			continue
		}
		if h.Bound != nil && *h.Bound {
			continue
		}
		if h.Location == "auction" && h.Status != nil && *h.Status != "active" {
			continue // sold: the gold is on its way by mail
		}
		k := strconv.Itoa(*h.ItemID)
		if h.Key != nil && normKey(*h.Key) != "" {
			k = normKey(*h.Key)
		}
		if out[k] == nil {
			out[k] = map[string]int64{}
		}
		out[k][h.Location] += int64(*h.Count)
	}
	return out
}

// bankGold is the bank alt's gold and the money waiting in its mail.
func bankGold(hs []Holding) (gold *int64, mail int64) {
	for _, h := range hs {
		if h.Location == "gold" && sameCharacter(h.Character, BankAlt) && h.Gold != nil {
			g := *h.Gold
			gold = &g
			if h.MailMoney != nil {
				mail = *h.MailMoney
			}
		}
	}
	return gold, mail
}

// computePortfolio values the bank alt's holdings by method and sets the
// targets. Pure, for the tests.
func computePortfolio(in PortfolioInput) *Portfolio {
	p := &Portfolio{Generated: in.Now.UTC(), BankAlt: BankAlt, FreshOK: true, FreshProblems: []string{}, Notes: []string{},
		ItemAtCost: map[int]int64{}}
	stats := map[string]*MethodStat{}
	get := func(id string) *MethodStat {
		s := stats[id]
		if s == nil {
			s = &MethodStat{Method: id, AtCost: map[string]int64{}}
			if m, ok := methodByID(id); ok {
				s.Enabled, s.HasScreen, s.sliceWeight = m.Enabled, m.Screen != nil, m.SliceWeight
			}
			stats[id] = s
		}
		return s
	}
	for _, m := range methods {
		get(m.ID)
	}
	get(unmanaged)

	held := heldItems(in.Holdings)
	p.HoldingsKnown = len(in.Holdings) > 0
	gold, mail := bankGold(in.Holdings)
	if gold == nil {
		p.HoldingsKnown = false
	}
	p.HoldingsNote = in.HoldingsNote

	// Each lot's units still owned, oldest lot first per key, placed at the
	// locations the snapshot shows for the key: listed units on the auction
	// house, held units in bags, then bank, then mail.
	var lots []Lot
	if in.Ledger != nil {
		lots = append(lots, in.Ledger.Lots...)
	}
	sort.SliceStable(lots, func(i, j int) bool { return lots[i].Bought < lots[j].Bought })
	window := in.Now.Add(-ReturnWindow)
	type span struct{ first, last time.Time }
	spans := map[string]*span{}
	for _, l := range lots {
		s := get(l.Method)
		k := l.key()
		unit := int64(math.Round(l.UnitCost))
		if l.OwnStock || unit == 0 {
			if f := in.Market.lowFloor(k); f > 0 {
				unit = f
				s.ValuedAtMkt += f * (l.Listed + l.Held)
			} else if l.Listed+l.Held > 0 {
				s.UnvaluedKeys = append(s.UnvaluedKeys, l.Item)
			}
		}
		if l.ItemID != nil {
			p.ItemAtCost[*l.ItemID] += unit * (l.Listed + l.Held)
		}
		if l.Listed > 0 {
			s.AtCost["auction"] += unit * l.Listed
			if c := held[k]; c != nil {
				c["auction"] -= min(c["auction"], l.Listed)
			}
		}
		left := l.Held
		if p.HoldingsKnown {
			for _, loc := range []string{"bags", "bank", "mail"} {
				if c := held[k]; c != nil && left > 0 {
					n := min(left, c[loc])
					c[loc] -= n
					left -= n
					s.AtCost[loc] += unit * n
				}
			}
		}
		s.AtCost["held"] += unit * left
		s.DepositsOut += l.DepositsOut
		if l.Listed+l.Held > 0 {
			s.OpenLots++
		}

		if l.OwnStock || l.Cost == 0 {
			s.OwnStockLots++
		} else {
			s.RealisedAll += l.Realised
			s.GoldDaysAll += l.GoldDays
			if !l.lastEvent().Before(window) || !time.Unix(l.Bought, 0).Before(window) {
				s.Realised7d += l.Realised
				s.GoldDays7d += l.GoldDays
			}
		}
		fin := l.finished()
		s.Finished += fin
		if fin > 0 {
			sp := spans[l.Method]
			if sp == nil {
				sp = &span{first: time.Unix(l.Bought, 0), last: l.lastEvent()}
				spans[l.Method] = sp
			}
			if t := time.Unix(l.Bought, 0); t.Before(sp.first) {
				sp.first = t
			}
			if t := l.lastEvent(); t.After(sp.last) {
				sp.last = t
			}
		}
	}
	for id, sp := range spans {
		stats[id].Days = round1(sp.last.Sub(sp.first).Hours() / 24)
	}
	if len(lots) > 0 {
		from := time.Unix(lots[0].Bought, 0).UTC()
		p.LedgerFrom = &from
		if d := in.Now.Sub(from); d < ReturnWindow {
			p.Notes = append(p.Notes, fmt.Sprintf("%s's ledger starts %s, %.1f days ago: the 7-day figures cover only that span. Return per gold-day is realised profit ÷ (gold of cost × days held), so trades that sell within hours make it large",
				BankAlt, from.Format("2006-01-02 15:04 UTC"), d.Hours()/24))
		}
	}

	// Snapshot items no lot accounts for: unmanaged, at the market floor.
	u := get(unmanaged)
	keys := make([]string, 0, len(held))
	for k := range held {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		for loc, n := range held[k] {
			if n <= 0 {
				continue
			}
			f := in.Market.lowFloor(k)
			if f == 0 {
				u.UnvaluedKeys = append(u.UnvaluedKeys, k)
				continue
			}
			u.AtCost[loc] += f * n
			u.ValuedAtMkt += f * n
			if id, err := strconv.Atoi(strings.SplitN(k, ":", 2)[0]); err == nil {
				p.ItemAtCost[id] += f * n
			}
		}
	}

	for _, s := range stats {
		for _, v := range s.AtCost {
			s.Holdings += v
		}
		s.Current = s.Holdings + s.DepositsOut
		if s.GoldDays7d > 0 {
			r := round3(float64(s.Realised7d) / 10000 / s.GoldDays7d)
			s.Return7d = &r
		}
		if s.GoldDaysAll > 0 {
			r := round3(float64(s.RealisedAll) / 10000 / s.GoldDaysAll)
			s.ReturnAll = &r
		}
		s.Graduated = s.Method != unmanaged && graduated(s)
		if m, ok := methodByID(s.Method); ok && m.GraduatedOn != "" && !s.Graduated {
			s.Graduated = true
			p.Notes = append(p.Notes, fmt.Sprintf("%s: graduated by the user on %s, ahead of the rule (%d finished listings over %.1f days)",
				s.Method, m.GraduatedOn, s.Finished, s.Days))
		}
		switch {
		case s.Method == unmanaged:
			s.State = unmanaged
		case !s.Enabled:
			s.State = "inactive"
		case s.Graduated && s.Return7d != nil && *s.Return7d < 0:
			s.State = "demoted"
		case s.Graduated:
			s.State = "graduated"
		default:
			s.State = "experimental"
		}
	}

	p.Bankroll = mail
	for _, s := range stats {
		p.Bankroll += s.Current
	}
	if gold == nil && in.AssumeDeployable != nil {
		// gold − buffer × (rest + gold) = deployable
		g := int64(math.Ceil((float64(*in.AssumeDeployable)+CashBuffer*float64(p.Bankroll))/(1-CashBuffer) - 1e-6))
		gold = &g
		p.Notes = append(p.Notes, "no holdings snapshot for "+BankAlt+": taking "+money(g)+" as its free gold, so that "+
			money(*in.AssumeDeployable)+" (--cap) is deployable")
	}
	if gold != nil {
		p.FreeGold = gold
		p.MailGold = mail
		p.Bankroll += *gold
		p.Buffer, p.Deployable = deployable(*gold, p.Bankroll)
	}
	if gold == nil {
		p.Notes = append(p.Notes, "no holdings snapshot for "+BankAlt+": free gold unknown, so the bankroll is the ledger's holdings only, targets are shares without gold, and nothing is deployable; log in on "+BankAlt+", open the mailbox and auctioneer, then /reload")
	}

	for _, m := range methods {
		p.Methods = append(p.Methods, stats[m.ID])
	}
	var extra []string
	for id := range stats {
		if _, ok := methodByID(id); !ok && id != unmanaged {
			extra = append(extra, id)
		}
	}
	sort.Strings(extra)
	for _, id := range extra {
		p.Methods = append(p.Methods, stats[id])
		p.Notes = append(p.Notes, fmt.Sprintf("method %q is in the ledger but not in wow-trade's registry: held, no target", id))
	}
	p.Unmanaged = stats[unmanaged]
	p.NoneGraduated, p.Notes = setTargets(p.Methods, p.Bankroll, p.Notes)
	if gold == nil {
		for _, s := range p.Methods {
			s.Target, s.Gap = 0, 0
		}
	}
	return p
}

// deployable is the free gold less the cash buffer, CashBuffer of the whole
// bankroll; never below 0.
func deployable(free, bankroll int64) (buffer int64, d *int64) {
	buffer = int64(math.Round(float64(bankroll) * CashBuffer))
	v := max(0, free-buffer)
	return buffer, &v
}

// graduated: enough finished listings over enough days, in profit after
// deposits.
func graduated(s *MethodStat) bool {
	return s.Finished >= GraduateListings && s.Days >= GraduateDays && s.RealisedAll > 0
}

// weight is the method's weight in the experiment slice (Method.SliceWeight).
func (s *MethodStat) weight() float64 {
	if s.sliceWeight > 0 {
		return s.sliceWeight
	}
	return 1
}

// setTargets gives each enabled method its target share of the bankroll:
// unproven (experimental or demoted) methods split the experiment slice
// by their slice weights, proven ones split the rest by 7-day return per gold-day, each held
// to MethodCap. With nothing proven, every enabled method is an experiment
// and they split everything evenly, each held to MethodCap.
func setTargets(ms []*MethodStat, bankroll int64, notes []string) (noneGraduated bool, _ []string) {
	var proven, exper []*MethodStat
	for _, s := range ms {
		s.TargetShare, s.Target = 0, 0
		switch {
		case !s.Enabled || s.Method == unmanaged:
		case s.State == "graduated":
			proven = append(proven, s)
		default:
			exper = append(exper, s)
		}
	}
	if len(proven) == 0 {
		noneGraduated = true
		if len(exper) > 0 {
			share := math.Min(1/float64(len(exper)), MethodCap)
			for _, s := range exper {
				s.TargetShare = share
			}
			notes = append(notes, fmt.Sprintf("no method has graduated (%d+ finished listings over %.0f+ days, in profit): the whole bankroll is experiment budget, split evenly across the %d enabled methods, at most %.0f%% each",
				GraduateListings, GraduateDays, len(exper), MethodCap*100))
			if left := 1 - share*float64(len(exper)); left > 0.001 {
				notes = append(notes, fmt.Sprintf("%.0f%% of the bankroll has no method to take it and stays cash", left*100))
			}
		}
	} else {
		if len(exper) > 0 {
			var sum float64
			for _, s := range exper {
				sum += s.weight()
			}
			for _, s := range exper {
				s.TargetShare = math.Min(ExperimentSlice*s.weight()/sum, MethodCap)
			}
		} else {
			notes = append(notes, fmt.Sprintf("no unproven method: the %.0f%% experiment slice stays cash", ExperimentSlice*100))
		}
		weights := make([]float64, len(proven))
		for i, s := range proven {
			r := s.Return7d
			if r == nil {
				r = s.ReturnAll
			}
			if r != nil && *r > 0 {
				weights[i] = *r
			}
		}
		shares := waterFill(weights, ProvenSlice, MethodCap)
		var used float64
		for i, s := range proven {
			s.TargetShare = shares[i]
			used += shares[i]
		}
		if left := ProvenSlice - used; left > 0.001 {
			notes = append(notes, fmt.Sprintf("%.0f%% of the proven slice is over the %.0f%% caps and stays cash", left*100, MethodCap*100))
		}
	}
	for _, s := range ms {
		s.TargetShare = round3(s.TargetShare)
		s.Target = int64(math.Round(s.TargetShare * float64(bankroll)))
		if s.Enabled {
			s.Gap = s.Target - s.Current
		}
	}
	return noneGraduated, notes
}

// waterFill splits total in proportion to weights, no share above cap; what
// a capped share gives up goes to the others in proportion. All-zero
// weights split evenly.
func waterFill(weights []float64, total, cap float64) []float64 {
	n := len(weights)
	out := make([]float64, n)
	fixed := make([]bool, n)
	w := append([]float64(nil), weights...)
	var sum float64
	for _, x := range w {
		sum += x
	}
	if sum == 0 {
		for i := range w {
			w[i] = 1
		}
	}
	left := total
	for {
		var ws float64
		for i := range w {
			if !fixed[i] {
				ws += w[i]
			}
		}
		if ws == 0 || left <= 1e-9 {
			break
		}
		capped := false
		for i := range w {
			if !fixed[i] && left*w[i]/ws > cap {
				out[i], fixed[i] = cap, true
				left -= cap
				capped = true
			}
		}
		if capped {
			continue
		}
		for i := range w {
			if !fixed[i] {
				out[i] = left * w[i] / ws
			}
		}
		break
	}
	return out
}

// gatherPortfolio reads the ledger, holdings and market for status and plan.
func gatherPortfolio(now time.Time, intervalH int, assumeDeployable *int64) (*Portfolio, *Ledger, []Holding, Market, error) {
	ledger, err := readLedger()
	if err != nil {
		return nil, nil, nil, nil, err
	}
	hs, hnote, err := readHoldings()
	if err != nil {
		return nil, nil, nil, nil, err
	}
	keys := map[string]bool{}
	for _, l := range ledger.Lots {
		if k := l.key(); l.Listed+l.Held > 0 && keyItemID(k) > 0 {
			keys[k] = true
		}
	}
	for k := range heldItems(hs) {
		if keyItemID(k) > 0 {
			keys[k] = true
		}
	}
	list := make([]string, 0, len(keys))
	for k := range keys {
		list = append(list, k)
	}
	sort.Strings(list)
	var notes []string
	mkt, err := readMarket(now, list)
	if err != nil {
		notes = append(notes, "no market data ("+err.Error()+"); items without a known cost are unvalued")
		mkt = Market{}
	}
	p := computePortfolio(PortfolioInput{Now: now, Ledger: ledger, Holdings: hs, HoldingsNote: hnote, Market: mkt, AssumeDeployable: assumeDeployable})
	p.Notes = append(p.Notes, notes...)
	if in, err := gatherFresh(now, intervalH, false); err == nil {
		for _, c := range freshChecks(in) {
			if !c.OK {
				p.FreshOK = false
				p.FreshProblems = append(p.FreshProblems, c.Name+": "+c.Detail)
			}
		}
	}
	return p, ledger, hs, mkt, nil
}

func writeStatusMarkdown(w io.Writer, p *Portfolio) {
	fmt.Fprintf(w, "## Portfolio: %s\n\n", p.BankAlt)
	fmt.Fprintf(w, "Generated %s (%s Pacific).\n\n", p.Generated.Format("2006-01-02 15:04 UTC"), p.Generated.In(pacific).Format("Jan 2, 3:04pm"))
	if !p.FreshOK {
		fmt.Fprintln(w, "**Data not fresh:**")
		for _, s := range p.FreshProblems {
			fmt.Fprintf(w, "- %s\n", s)
		}
		fmt.Fprintln(w)
	}
	if p.FreeGold != nil {
		fmt.Fprintf(w, "- Free gold %s, mail %s; buffer %s (%.0f%% of the bankroll); **deployable %s**.\n",
			money(*p.FreeGold), money(p.MailGold), money(p.Buffer), CashBuffer*100, money(*p.Deployable))
	} else {
		fmt.Fprintln(w, "- Free gold unknown: no holdings snapshot.")
	}
	fmt.Fprintf(w, "- Bankroll %s (gold, mail, and items at cost or, with no cost, the lower floor).\n", money(p.Bankroll))
	for _, n := range p.Notes {
		fmt.Fprintf(w, "- %s\n", n)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| Method | State | Bags | Bank | Mail | Auctions | Held (?) | Deposits out | Current | 7-day return/gold-day | Finished / days | Target | Gap |")
	fmt.Fprintln(w, "|---|---|---|---|---|---|---|---|---|---|---|---|---|")
	rows := append(append([]*MethodStat(nil), p.Methods...), p.Unmanaged)
	var tot MethodStat
	tot.AtCost = map[string]int64{}
	for _, s := range rows {
		target, gap := "-", "-"
		if s.Enabled && p.FreeGold == nil {
			target, gap = pct(s.TargetShare), "?"
		} else if s.Enabled {
			target = fmt.Sprintf("%s (%s)", money(s.Target), pct(s.TargetShare))
			gap = money(s.Gap)
		}
		fmt.Fprintf(w, "| %s | %s | %s | %s | %s | %s | %s | %s | %s | %s | %d / %.1f | %s | %s |\n",
			s.Method, s.State, money(s.AtCost["bags"]), money(s.AtCost["bank"]), money(s.AtCost["mail"]),
			money(s.AtCost["auction"]), money(s.AtCost["held"]), money(s.DepositsOut), money(s.Current),
			retText(s), s.Finished, s.Days, target, gap)
		for _, l := range locations {
			tot.AtCost[l] += s.AtCost[l]
		}
		tot.DepositsOut += s.DepositsOut
		tot.Current += s.Current
	}
	fmt.Fprintf(w, "| **Total** | | %s | %s | %s | %s | %s | %s | **%s** | | | | |\n\n",
		money(tot.AtCost["bags"]), money(tot.AtCost["bank"]), money(tot.AtCost["mail"]), money(tot.AtCost["auction"]),
		money(tot.AtCost["held"]), money(tot.DepositsOut), money(tot.Current))
	for _, s := range rows {
		if s.ValuedAtMkt > 0 {
			fmt.Fprintf(w, "- %s: %s of it valued at the market floor (no known cost).\n", s.Method, money(s.ValuedAtMkt))
		}
		if len(s.UnvaluedKeys) > 0 {
			fmt.Fprintf(w, "- %s: no cost and no floor, valued at 0: %s.\n", s.Method, strings.Join(s.UnvaluedKeys, ", "))
		}
	}
	fmt.Fprintf(w, "\nGraduation: %d+ finished listings over %.0f+ days with positive realised return after deposits. \"Held (?)\" is bags, bank or mail when the snapshot can't say which.\n",
		GraduateListings, GraduateDays)
}

func retText(s *MethodStat) string {
	var t string
	switch {
	case s.Return7d != nil:
		t = fmt.Sprintf("%.1f%%/day (%s on %.1f gold-days)", *s.Return7d*100, money(s.Realised7d), s.GoldDays7d)
	case s.OwnStockLots > 0 && s.GoldDaysAll == 0:
		return "n/a (own stock, no cost basis)"
	default:
		return "-"
	}
	if s.OwnStockLots > 0 {
		t += fmt.Sprintf(", %d own-stock lots left out", s.OwnStockLots)
	}
	return t
}
