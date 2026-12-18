// Each item's last carry to a house, followed to now: carry probes an item
// whose last carry there failed only once the house's demand has grown
// (doc: "Arbitrage method", Probes).
package main

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// LastCarry is an item's last carry buy to a house and what came of it.
type LastCarry struct {
	Plan    string
	Bought  int64          // the buy, unix seconds
	Record  OwnSellThrough // the user's own record at the house since the buy
	BuysDay float64        // real buys a day on the house over the lookback before the buy; -1 unknown
	Source  string         // where BuysDay comes from: "plan record" or "collector"
}

// Failed: the record since the buy counts and sold under OwnPoor.
func (l *LastCarry) Failed() bool {
	return l != nil && l.Record.Enough() && l.Record.Rate() < OwnPoor
}

// blocksProbe is why carry may not probe the item now ("" when it may):
// its last carry failed, and the house's real buys a day (from the row,
// every hour of the lookback) are under ProbeRetryDemand times those at
// that buy, or its fills are under MinFills in MinFillHours hours.
func (l *LastCarry) blocksProbe(r CarryRow, house int) string {
	if !l.Failed() {
		return ""
	}
	failed := fmt.Sprintf("last carry failed (%s: %d of %d sold on %d)", l.Plan, l.Record.Sold, l.Record.Resolved(), house)
	if l.BuysDay < 0 {
		return failed + "; the demand it was bought on is unknown"
	}
	now := perHorizon(r.Buys, r.Pairs, 24)
	if now < ProbeRetryDemand*l.BuysDay || now == 0 || r.Fills < MinFills || r.FillHours < MinFillHours {
		return fmt.Sprintf("%s; buys a day %.1f now against %.1f then (%s), a retry needs %.0fx and %d fills in %d hours (%d in %d)",
			failed, now, l.BuysDay, l.Source, ProbeRetryDemand, MinFills, MinFillHours, r.Fills, r.FillHours)
	}
	return ""
}

// lastCarries finds each item's last buy that a carry to house claims,
// with the user's own record at house since it. A buy belongs to the first
// plan by creation with its item, created at most PlanAttributionWindow
// before it, whose buy limit the unit price doesn't exceed (journalator
// ledger's rule). entries must reach back to the oldest buy to follow.
// BuysDay comes from the plan record's evidence; -1 when it has none
// (records before 2026-12-10), for the caller to fill.
func lastCarries(recs []planRecord, entries []Entry, house int, now time.Time) map[int]*LastCarry {
	type planItem struct {
		rec  *planRecord
		item int // index into rec.Items
	}
	byItem := map[int][]planItem{}
	for i := range recs {
		for j, it := range recs[i].Items {
			byItem[it.ItemID] = append(byItem[it.ItemID], planItem{&recs[i], j})
		}
	}
	for _, ps := range byItem {
		sort.SliceStable(ps, func(a, b int) bool { return ps[a].rec.Created < ps[b].rec.Created })
	}

	// Entries by item name: seller invoices carry no item id in older logs.
	byName := map[string][]Entry{}
	for _, e := range entries {
		n := strings.ToLower(e.ItemName)
		byName[n] = append(byName[n], e)
	}

	out := map[int]*LastCarry{}
	for _, e := range entries {
		if e.Section != "Invoices" || e.InvoiceType != "buyer" || e.ItemID == nil || e.Count <= 0 {
			continue
		}
		unit := e.Value / int64(e.Count)
		var claim *planItem
		for _, p := range byItem[*e.ItemID] {
			if p.rec.Created > e.Time || p.rec.Created < e.Time-int64(PlanAttributionWindow.Seconds()) {
				continue
			}
			if mu := p.rec.Items[p.item].MaxUnit; mu > 0 && unit > mu {
				continue
			}
			claim = &p
			break
		}
		if claim == nil {
			continue
		}
		it := claim.rec.Items[claim.item]
		if it.Method != "carry" || it.SellHouse != house {
			continue
		}
		if prev := out[it.ItemID]; prev != nil && prev.Bought >= e.Time {
			continue
		}
		lc := &LastCarry{Plan: claim.rec.Name, Bought: e.Time, BuysDay: -1}
		if it.Evidence != nil && claim.rec.HorizonH > 0 {
			lc.BuysDay, lc.Source = it.Evidence.BuysPerHorizon/float64(claim.rec.HorizonH)*24, "plan record"
		}
		out[it.ItemID] = lc
	}
	for id, lc := range out {
		var name string
		for _, p := range byItem[id] {
			name = strings.ToLower(p.rec.Items[p.item].Name)
		}
		own := ownHistory(byName[name], map[string]int{name: id}, now, time.Unix(lc.Bought, 0))
		for _, o := range own {
			lc.Record = o.SellThrough(house)
		}
	}
	return out
}

// readLastCarries is lastCarries for the carry screen's candidates, from
// every plan record and Journalator since the oldest; a failure goes in the
// report's notes and leaves the items unblocked.
func readLastCarries(r *MethodReport, rows []CarryRow, house int, now time.Time) map[int]*LastCarry {
	recs, err := readPlanRecords(plansDir())
	if err != nil || len(recs) == 0 {
		if err != nil {
			r.Notes = append(r.Notes, "plan records: "+err.Error()+"; a failed last carry may be probed again")
		}
		return nil
	}
	entries, err := readJournal(time.Unix(recs[len(recs)-1].Created, 0))
	if err != nil {
		r.Notes = append(r.Notes, err.Error()+"; a failed last carry may be probed again")
		return nil
	}
	all := lastCarries(recs, entries, house, now)
	last := map[int]*LastCarry{}
	for _, row := range rows {
		if lc := all[row.ItemID]; lc != nil {
			last[row.ItemID] = lc
		}
	}
	if err := fillBuysBefore(last, house); err != nil {
		r.Notes = append(r.Notes, err.Error()+"; failed last carries without plan evidence stay unprobed")
	}
	return last
}

// fillBuysBefore puts the collector's real buys a day over the lookback
// before each buy on the failed carries whose plan record had no evidence.
func fillBuysBefore(last map[int]*LastCarry, house int) error {
	var items []int
	var untils []int64
	for id, lc := range last {
		if lc.Failed() && lc.BuysDay < 0 {
			items = append(items, id)
			untils = append(untils, lc.Bought)
		}
	}
	if len(items) == 0 {
		return nil
	}
	var rows []struct {
		ItemID int   `json:"item_id"`
		Buys   int64 `json:"buys"`
		Pairs  int   `json:"pairs"`
	}
	err := runSQL("buys_before.sql", map[string]any{
		"wowah_root": wowahRoot(), "house": house, "items": items, "untils": untils, "lookback_h": int(Lookback.Hours()),
	}, &rows)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if lc := last[r.ItemID]; lc != nil && r.Pairs > 0 {
			lc.BuysDay, lc.Source = perHorizon(r.Buys, r.Pairs, 24), "collector"
		}
	}
	return nil
}
