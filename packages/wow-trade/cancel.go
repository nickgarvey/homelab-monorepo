// The cancel advice: which of the bank alt's live auctions to cancel now and
// post again, and at what price (docs/wow-forever-auction-house.md, "When to
// cancel and reprice"). The addon highlights those rows in Auctionator's
// Cancelling tab.
package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// CancelAdvice is one live auction of the bank alt to cancel, or (in the
// report only) one left as it is and why.
type CancelAdvice struct {
	AuctionID int64   `json:"auction_id"`
	ItemID    int     `json:"item_id"`
	Key       string  `json:"key"`
	Name      string  `json:"name"`
	House     int     `json:"house"`
	Kind      string  `json:"kind"` // commodities or auctions
	Units     int64   `json:"units"`
	Price     int64   `json:"price"` // our unit price
	LeftH     float64 `json:"left_h"`
	// Action: reprice (post again at NewPrice, under ours), repost (post
	// again at our price, first in the queue), stop (the advice stops it);
	// keep for report lines. A move to the other house is never a cancel:
	// the advice moves it at expiry, when no deposit is forfeited.
	Action   string `json:"action"`
	NewHouse int    `json:"new_house"`
	NewPrice int64  `json:"new_price"`
	// Gain is what the cancel adds over leaving the listing, in copper: the
	// units it sells sooner, each worth its net now less what it expects
	// relisted (Later), less the deposits a repost loses on the rest.
	Gain int64 `json:"gain"`
	// Later is what a unit left to be relisted expects over PostRuleH hours
	// (laterFor), net of the vendor price; RepostDeposit the deposit a unit
	// of a repost loses if it expires.
	Later         int64  `json:"later"`
	RepostDeposit int64  `json:"repost_deposit"`
	Why           string `json:"why"`
	// What the advice was judged on, for the cancel log.
	Ahead    int64   `json:"ahead"`     // units ahead in the queue (commodities)
	BuysH    float64 `json:"buys_h"`    // the market's real buys an hour (commodities)
	Cheapest int64   `json:"cheapest"`  // other sellers' cheapest; 0: none
	Deposit  int64   `json:"deposit"`   // what a cancel forfeits
	UnitCost int64   `json:"unit_cost"` // 0: unknown (own stock)
}

// cancelPosition is a live auction on its house's latest snapshot
// (sql/cancel.sql).
type cancelPosition struct {
	House      int    `json:"house"`
	AuctionID  int64  `json:"auction_id"`
	Kind       string `json:"kind"`
	ItemID     int    `json:"item_id"`
	BonusLists []int  `json:"bonus_lists"`
	Price      int64  `json:"price"`
	Quantity   int64  `json:"quantity"`
	Ahead      int64  `json:"ahead"`
	Cheapest   int64  `json:"cheapest"` // other sellers' cheapest copy of the key; 0: none
	Below      int64  `json:"below"`    // other sellers' copies under our price (auctions)
	Snapshot   string `json:"snapshot"`
}

// liveAuction is one of the bank alt's active auctions in the holdings.
type liveAuction struct {
	ID      int64
	ItemID  int
	Key     string
	Name    string
	House   int
	Units   int64
	Price   int64
	Deposit int64
	LeftH   float64
}

// liveAuctions are the bank alt's active auctions, with the hours each has
// left now.
func liveAuctions(hs []Holding, now time.Time) []liveAuction {
	var out []liveAuction
	for _, h := range hs {
		if h.Location != "auction" || !sameCharacter(h.Character, BankAlt) || h.AuctionID == nil || h.House == nil ||
			h.ItemID == nil || h.Status == nil || *h.Status != "active" || h.TimeLeftS == nil || h.Updated == nil {
			continue
		}
		a := liveAuction{ID: *h.AuctionID, ItemID: *h.ItemID, House: *h.House,
			LeftH: (*h.TimeLeftS - float64(now.Unix()-*h.Updated)) / 3600}
		if h.Key != nil {
			a.Key = normKey(*h.Key)
		}
		if a.Key == "" {
			a.Key = strconv.Itoa(a.ItemID)
		}
		if h.Name != nil {
			a.Name = *h.Name
		}
		if h.Count != nil {
			a.Units = int64(*h.Count)
		}
		if h.UnitBuyout != nil {
			a.Price = *h.UnitBuyout
		}
		if h.Deposit != nil {
			a.Deposit = *h.Deposit
		}
		if a.LeftH > 0 {
			out = append(out, a)
		}
	}
	return out
}

// readCancelPositions runs sql/cancel.sql for our auction ids: the
// positions by auction id, and each house's snapshot time by "house/kind".
func readCancelPositions(now time.Time, ids []int64) (map[int64]cancelPosition, map[string]string, error) {
	var rows []cancelPosition
	if err := runSQL("cancel.sql", map[string]any{
		"wowah_root": wowahRoot(), "ids": ids, "since": now.Add(-FreshCollector),
	}, &rows); err != nil {
		return nil, nil, err
	}
	pos, snaps := map[int64]cancelPosition{}, map[string]string{}
	for _, r := range rows {
		if r.AuctionID == 0 {
			snaps[fmt.Sprintf("%d/%s", r.House, r.Kind)] = r.Snapshot
			continue
		}
		pos[r.AuctionID] = r
	}
	return pos, snaps, nil
}

// hazardOver is the chance of at least one sale in h hours at an hourly rate.
func hazardOver(rate, h float64) float64 { return 1 - math.Pow(1-rate, h) }

// netUnit is a unit's price after the house's cut, less what a merchant
// pays for it (what not selling it still gets).
func netUnit(price int64, house int, vendor int64) int64 {
	return int64(math.Round(float64(price)*(1-cut(house)))) - vendor
}

// laterValue is what a unit that doesn't sell now is worth: relisted every
// interval for PostRuleH hours, it sells with the outlook's p each listing
// (Unit: expectedUnit, net of the vendor price, less the deposits of the
// listings expected to expire). Deposit is a unit's deposit at the
// interval, what a repost loses on a unit that expires. Known false: the
// outlook can't price the item there (Note says why).
type laterValue struct {
	Unit, Deposit int64
	Known         bool
	Note          string
}

// laterFor is the laterValue of the item on a house at the check interval.
func laterFor(it FlagItem, house, intervalH int) laterValue {
	o := outlook(it, house, intervalH)
	if !o.Known {
		return laterValue{Note: o.Note}
	}
	return laterValue{Known: true, Deposit: o.DepositUnit,
		Unit: int64(math.Round(expectedUnit(o.PSell, listingsIn(PostRuleH, intervalH), o.NetUnit, o.DepositUnit)))}
}

// adviseCancel judges one live auction: the cancel advice, or a keep line
// saying why it stays (nil when there is nothing to say). Pure, for the tests.
// adv is the item key's advice (nil: none); m its market on the auction's
// house (buys per hour for commodities); cost what a unit cost (0: unknown);
// later what a unit left to be relisted is worth.
//
// A cancel sells units sooner, not units that would otherwise go unsold:
// left alone they expire and are relisted. So the gain is each unit sold
// now at its net now less what it expects relisted, less the deposit the
// repost loses on the units that don't sell. Selling sooner frees gold, but
// with deployable gold left unspent at the plan (2026-12-17: 649g) that is
// worth nothing, so it isn't counted.
func adviseCancel(a liveAuction, p cancelPosition, adv *Advice, m MarketRow, vendor, cost int64, later laterValue) *CancelAdvice {
	c := &CancelAdvice{AuctionID: a.ID, ItemID: a.ItemID, Key: a.Key, Name: a.Name, House: a.House,
		Kind: p.Kind, Units: a.Units, Price: p.Price, LeftH: round1(a.LeftH), Action: "keep",
		Ahead: p.Ahead, Cheapest: p.Cheapest, Deposit: a.Deposit, UnitCost: cost,
		Later: later.Unit, RepostDeposit: later.Deposit}
	commodity := p.Kind == "commodities"
	minLeft := CancelMinLeftAuctionH
	if commodity {
		minLeft = CancelMinLeftCommodityH
	}
	if a.LeftH < minLeft {
		return nil // expires soon: relisted at the check
	}
	if adv != nil && adv.Action == "stop" {
		c.Action, c.Why = "stop", adv.Why
		return c
	}
	other := adv != nil && adv.Action == "list" && adv.House != 0 && adv.House != a.House
	floor := int64(0) // the lowest price worth reposting at here
	if adv != nil && adv.Action == "list" && adv.House == a.House {
		floor = adv.Price
	}

	if commodity {
		buysH := 0.0
		if m.Hours > 0 {
			buysH = float64(m.Buys) / m.Hours
		}
		c.BuysH = math.Round(buysH*100) / 100
		if buysH <= 0 {
			c.Why = "no real buys of it here: a better place in the queue sells nothing"
			return c
		}
		queueH := float64(p.Ahead) / buysH
		if queueH <= a.LeftH {
			if p.Ahead > 0 {
				c.Why = fmt.Sprintf("%d units ahead, %.1fh of buys: it reaches the front before it expires", p.Ahead, queueH)
				return c
			}
			return nil // at the front
		}
		stuck := fmt.Sprintf("%d units ahead, %.0fh of buys at %.1f an hour, %.1fh left", p.Ahead, queueH, buysH, a.LeftH)
		if other {
			c.Why = stuck + "; " + moveLater(adv)
			return c
		}
		target := p.Price
		if p.Cheapest > 0 && p.Cheapest < p.Price {
			target = p.Cheapest
		}
		if floor > 0 && float64(target) < float64(floor)*CancelFloorSlack {
			c.Why = fmt.Sprintf("%s; the floor %s is under the advice's %s: not chased", stuck, money(target), money(floor))
			return c
		}
		// Under cost it is left to expire: selling at a loss is the user's
		// call, not a highlighted row's.
		if net := netUnit(target, a.House, 0); cost > 0 && net < cost {
			c.Why = fmt.Sprintf("%s; at %s it nets %s, under its cost of %s: not reposted at a loss", stuck, money(target), money(net), money(cost))
			return c
		}
		now := netUnit(target, a.House, vendor)
		if queueH < CancelMinQueueRatio*a.LeftH {
			c.Why = fmt.Sprintf("%s; under %.0fx its time left: reposts this close to the front didn't pay", stuck, CancelMinQueueRatio)
			return c
		}
		if now < CancelMinNetUnit {
			c.Why = fmt.Sprintf("%s; at %s it nets %s a unit, under %s: reposts of cheap items didn't pay", stuck, money(target), money(now), money(CancelMinNetUnit))
			return c
		}
		if !later.Known {
			c.Why = fmt.Sprintf("%s; what it expects relisted is unknown (%s)", stuck, later.Note)
			return c
		}
		sold := math.Min(float64(a.Units), CancelFrontH*buysH)
		c.Gain = int64(math.Round(sold*float64(now-later.Unit) - (float64(a.Units)-sold)*float64(later.Deposit)))
		c.NewHouse, c.NewPrice = a.House, target
		c.Action = "reprice"
		if target == p.Price {
			c.Action = "repost"
		}
		c.Why = fmt.Sprintf("%s; at the front it sells about %s in the %.1fh it stays there, %s a unit against %s relisted",
			stuck, plural(int64(math.Round(sold)), "unit", "units"), CancelFrontH, money(now), money(later.Unit))
		if c.Gain < MinCancelGain {
			c.Action = "keep"
			c.Why += fmt.Sprintf(", %s: under the %s a cancel must add", money(c.Gain), money(MinCancelGain))
		}
		return c
	}

	// An auction: only another seller's cheaper copy of the same key hurts it.
	if p.Below == 0 || p.Cheapest <= 0 {
		return nil
	}
	hz, ok := CancelHazard[a.House]
	if !ok {
		return nil
	}
	if other {
		c.Why = fmt.Sprintf("%s under ours from %s; %s", plural(p.Below, "copy", "copies"), money(p.Cheapest), moveLater(adv))
		return c
	}
	target := p.Cheapest - 1
	if floor > 0 && target < floor {
		c.Why = fmt.Sprintf("undercut by %s from %s, under the advice's %s: it sells after them", plural(p.Below, "copy", "copies"), money(p.Cheapest), money(floor))
		return c
	}
	if !later.Known {
		c.Why = fmt.Sprintf("undercut by %s from %s; what it expects relisted is unknown (%s)",
			plural(p.Below, "copy", "copies"), money(p.Cheapest), later.Note)
		return c
	}
	pr, pk := hazardOver(hz[0], a.LeftH), hazardOver(hz[1], a.LeftH)
	// Keeping it sells at our price with pk and refunds the deposit, or it
	// expires and is relisted (later). The repost sells with pr, or it
	// expires, losing its deposit, and is relisted. The old deposit is lost
	// on a cancel in every case.
	l := float64(later.Unit)
	c.Gain = int64(math.Round(pr*(float64(netUnit(target, a.House, vendor))-l) -
		pk*(float64(netUnit(p.Price, a.House, vendor)+a.Deposit)-l) - (1-pr)*float64(later.Deposit)))
	c.NewHouse, c.NewPrice = a.House, target
	c.Action = "reprice"
	c.Why = fmt.Sprintf("undercut by %s from %s: %.0f%% to sell in the %.0fh left as the cheapest, %.0f%% as it is",
		plural(p.Below, "copy", "copies"), money(p.Cheapest), pr*100, a.LeftH, pk*100)
	if c.Gain < MinCancelGain {
		c.Action = "keep"
		c.Why += fmt.Sprintf("; a reprice adds %s, under %s", money(c.Gain), money(MinCancelGain))
	}
	return c
}

// adviseCancels judges every live auction against the latest snapshot:
// the cancels first (most gain first), then the keep lines. It returns notes
// on what it could not judge.
func adviseCancels(now time.Time, hs []Holding, items []FlagItem, advice []Advice, intervalH int) ([]CancelAdvice, []string, error) {
	live := liveAuctions(hs, now)
	if len(live) == 0 {
		return nil, nil, nil
	}
	ids := make([]int64, len(live))
	for i, a := range live {
		ids[i] = a.ID
	}
	pos, snaps, err := readCancelPositions(now, ids)
	if err != nil {
		return nil, nil, err
	}
	byKey := map[string]FlagItem{}
	for _, it := range items {
		byKey[normKey(it.Key)] = it
	}
	advByKey := map[string]*Advice{}
	for i := range advice {
		advByKey[normKey(advice[i].Key)] = &advice[i]
	}
	var out []CancelAdvice
	missing := 0
	for _, a := range live {
		p, ok := pos[a.ID]
		if !ok {
			missing++ // posted after the snapshot, or gone
			continue
		}
		it := byKey[a.Key]
		vendor := it.VendorSell
		if it.Unvendorable {
			vendor = 0
		}
		if c := adviseCancel(a, p, advByKey[a.Key], it.Market[a.House], vendor, it.UnitCost, laterFor(it, a.House, intervalH)); c != nil {
			if c.Name == "" {
				c.Name = it.Name
			}
			out = append(out, *c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		ci, cj := out[i].Action != "keep", out[j].Action != "keep"
		if ci != cj {
			return ci
		}
		return out[i].Gain > out[j].Gain
	})
	var notes []string
	var ss []string
	for k, s := range snaps {
		ss = append(ss, k+" "+s)
	}
	sort.Strings(ss)
	if len(ss) > 0 {
		notes = append(notes, "cancel advice from the collector's snapshots "+strings.Join(ss, ", "))
	}
	if missing > 0 {
		notes = append(notes, fmt.Sprintf("cancel advice: %d of %d live auctions are not on the latest snapshot (posted after it, or sold)", missing, len(live)))
	}
	return out, notes, nil
}

// cancelTSV is the file `wow-addons advice --cancel` reads: the cancels only.
func cancelTSV(cs []CancelAdvice) string {
	var b strings.Builder
	b.WriteString("# auction id\titem id\taction\thouse\tnew price\tgain (copper)\twhy\n")
	for _, c := range cs {
		if c.Action == "keep" {
			continue
		}
		why := strings.NewReplacer("\t", " ", "\"", "'", "\\", "/", "\n", " ").Replace(c.Why)
		fmt.Fprintf(&b, "%d\t%d\t%s\t%d\t%d\t%d\t%s\n", c.AuctionID, c.ItemID, c.Action, c.NewHouse, c.NewPrice, max(c.Gain, 0), why)
	}
	return b.String()
}

// cancelLogRow is one live auction's advice at one writing of the advice.
type cancelLogRow struct {
	T int64 `json:"t"` // when the advice was written
	CancelAdvice
}

// logCancels appends the advice to the day's file in dir (UTC date), the
// keeps with their reason included, so a past cancel can be set against what
// the Cancelling tab said: the game shows the newest advice written before
// its last login or /reload.
func logCancels(dir string, now time.Time, cs []CancelAdvice) error {
	if len(cs) == 0 {
		return nil
	}
	var b []byte
	for _, c := range cs {
		l, err := json.Marshal(cancelLogRow{T: now.Unix(), CancelAdvice: c})
		if err != nil {
			return err
		}
		b = append(append(b, l...), '\n')
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, now.UTC().Format("2006-01-02")+".jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// plural is "1 copy", "3 copies".
func plural(n int64, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.FormatInt(n, 10) + " " + many
}

// moveLater is why a listing the advice moves to the other house is left
// to run: the move flag weighs the houses over a day of relisting, not
// whether a move now beats the listing's remaining hours and the deposit a
// cancel forfeits (2026-12-08: Blueprint: Anvil flagged to move for 1s 61c
// more, a copy having sold at its price on 116 that day).
func moveLater(adv *Advice) string {
	return fmt.Sprintf("the advice moves it to %d at %s: that waits for it to expire, when no deposit is forfeited", adv.House, money(adv.Price))
}
