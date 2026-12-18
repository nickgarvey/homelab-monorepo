package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A post made before the window whose expiry falls in it counts as a
// listing of the window: Mathystral Amulet Fragment on 2026-12-14, posted on
// 116 at 22:32 on Dec 6 (outside the 7 days) and again at 06:37 on Dec 7,
// both expired inside, read 1 listing against 18 units expired, so the
// record didn't count.
func TestOwnHistoryWindowEdge(t *testing.T) {
	now := time.Date(2026, 12, 14, 5, 6, 0, 0, time.UTC)
	since := now.Add(-Lookback)
	h := HouseBlackwater
	e := func(section string, n int, at time.Time) Entry {
		return Entry{Section: section, ItemID: ptr(279276), Key: "279276", ItemName: "Mathystral Amulet Fragment", Count: n, Time: at.Unix(), House: &h}
	}
	expire := func(at time.Time) Entry { x := e("Failures", 9, at); x.FailedType = "expired"; return x }
	// An expiry before the window, of a post before it: neither counts.
	old := since.Add(-20 * time.Hour)
	entries := []Entry{
		e("Posting", 9, old), expire(old.Add(8 * time.Hour)),
		e("Posting", 9, since.Add(-6*time.Hour)), expire(since.Add(90 * time.Minute)),
		e("Posting", 9, since.Add(92*time.Minute)), expire(since.Add(25 * time.Hour)),
	}
	st := ownHistory(entries, map[string]int{}, now, since)["279276"].SellThrough(h)
	if st.Listings != 2 || st.Expired != 18 || st.Sold != 0 || !st.Enough() || !st.Poor() {
		t.Fatalf("record: %+v", st)
	}
	// carry: the record counts, so no probe, and the market shows too few buys.
	r := row(279276, "Mathystral Amulet Fragment", 898, 25, 0)
	r.Buys, r.Fills, r.FillHours = 1, 1, 1
	if _, d := evalCarry(r, params, ownHistory(entries, map[string]int{}, now, since)["279276"], 0); d == nil || !strings.Contains(d.Reason, "too few real buys") {
		t.Errorf("carry: %+v", d)
	}
}

func planRecs(t *testing.T, js ...string) []planRecord {
	t.Helper()
	var out []planRecord
	for _, s := range js {
		var r planRecord
		if err := json.Unmarshal([]byte(s), &r); err != nil {
			t.Fatal(err)
		}
		out = append([]planRecord{r}, out...) // newest first, as readPlanRecords
	}
	return out
}

func TestLastCarries(t *testing.T) {
	t0 := time.Date(2026, 12, 6, 22, 21, 0, 0, time.UTC)
	now := time.Date(2026, 12, 14, 5, 6, 0, 0, time.UTC)
	recs := planRecs(t,
		// Before plan records kept evidence: a carry of Mathystral to 116.
		`{"name":"Plan: Dec 6, 14:21","created":`+itoa64(t0.Unix())+`,"horizon_h":24,"items":[
			{"item_id":279276,"name":"Mathystral Amulet Fragment","method":"carry","sell_house":116,"max_unit":279},
			{"item_id":13442,"name":"Mighty Rage Potion","method":"carry","sell_house":116,"max_unit":10000}]}`,
		// With evidence: 4 buys over the 24h horizon.
		`{"name":"Plan: Dec 12, 21:42","created":`+itoa64(t0.Add(130*time.Hour).Unix())+`,"horizon_h":24,"items":[
			{"item_id":13442,"name":"Mighty Rage Potion","method":"carry","sell_house":116,"max_unit":15000,"probe":true,"evidence":{"buys_per_horizon":4}}]}`,
		// Tonight's probe of Mathystral, never bought: claims nothing.
		`{"name":"Plan: Dec 13, 20:51","created":`+itoa64(now.Add(-15*time.Minute).Unix())+`,"horizon_h":24,"items":[
			{"item_id":279276,"name":"Mathystral Amulet Fragment","method":"carry","sell_house":116,"max_unit":613,"probe":true,"evidence":{"buys_per_horizon":0.1}}]}`,
	)
	h116, h110 := HouseBlackwater, HouseAlliance
	e := func(id int, name, section string, n int, at time.Time, house *int) Entry {
		return Entry{Section: section, ItemID: ptr(id), Key: itoa64(int64(id)), ItemName: name, Count: n, Time: at.Unix(), House: house}
	}
	buy := func(id int, name string, n int, value int64, at time.Time) Entry {
		x := e(id, name, "Invoices", n, at, nil)
		x.InvoiceType, x.Value = "buyer", value
		return x
	}
	expire := func(x Entry) Entry { x.Section, x.FailedType = "Failures", "expired"; return x }
	m := func(section string, n int, at time.Time, house *int) Entry {
		return e(279276, "Mathystral Amulet Fragment", section, n, at, house)
	}
	sale := m("Invoices", 9, t0.Add(64*time.Hour), nil)
	sale.InvoiceType, sale.ItemID, sale.Key, sale.Value, sale.Consignment = "seller", nil, "", 306, 15
	r := func(section string, n int, at time.Time) Entry {
		return e(13442, "Mighty Rage Potion", section, n, at, &h116)
	}
	entries := []Entry{
		buy(279276, "Mathystral Amulet Fragment", 9, 146, t0.Add(3*time.Minute)),
		m("Posting", 9, t0.Add(11*time.Minute), &h116), expire(m("", 9, t0.Add(8*time.Hour), &h116)),
		m("Posting", 9, t0.Add(8*time.Hour+2*time.Minute), &h116), expire(m("", 9, t0.Add(32*time.Hour), &h116)),
		m("Posting", 9, t0.Add(42*time.Hour), &h110), sale,
		// Mighty Rage: bought on the Dec 6 plan, then again on Dec 12's
		// probe (over Dec 6's limit, and Dec 6's plan is too old anyway),
		// which sold 2 of 3.
		buy(13442, "Mighty Rage Potion", 3, 3000, t0.Add(time.Hour)),
		buy(13442, "Mighty Rage Potion", 3, 36000, t0.Add(131*time.Hour)),
		r("Posting", 3, t0.Add(132*time.Hour)), func() Entry {
			x := r("Invoices", 2, t0.Add(134*time.Hour))
			x.InvoiceType, x.Value, x.Consignment = "seller", 20000, 3000
			return x
		}(),
		expire(r("", 1, t0.Add(140*time.Hour))), r("Posting", 1, t0.Add(141*time.Hour)),
	}
	last := lastCarries(recs, entries, HouseBlackwater, now)
	ma := last[279276]
	if ma == nil || ma.Plan != "Plan: Dec 6, 14:21" || ma.BuysDay != -1 || !ma.Failed() ||
		ma.Record.Listings != 2 || ma.Record.Expired != 18 || ma.Record.Sold != 0 {
		t.Fatalf("Mathystral: %+v", ma)
	}
	mr := last[13442]
	if mr == nil || mr.Plan != "Plan: Dec 12, 21:42" || mr.BuysDay != 4 || mr.Source != "plan record" || mr.Failed() {
		t.Fatalf("Mighty Rage: %+v", mr)
	}
	// Sold on 110 instead: the record on 110 isn't the carry's.
	if l := lastCarries(recs, entries, HouseAlliance, now); len(l) != 0 {
		t.Errorf("110: %+v", l)
	}
}

func TestEvalCarryRetryProbe(t *testing.T) {
	thin := func(last *LastCarry) CarryRow {
		r := row(13442, "Mighty Rage Potion", 2399, 1300, 0)
		r.Buys, r.Fills, r.FillHours, r.WindowBuys, r.WindowFills = 3, 1, 1, 1, 1 // 0.6 buys a day over 116 pairs
		r.Last = last
		return r
	}
	failed := OwnSellThrough{Listings: 3, Expired: 9}
	// Demand no higher than at the failed carry: no probe.
	_, d := evalCarry(thin(&LastCarry{Plan: "Plan: Dec 12, 21:42", Record: failed, BuysDay: 0.5, Source: "plan record"}), params, nil, 0)
	if d == nil || !strings.Contains(d.Reason, "last carry failed (Plan: Dec 12, 21:42: 0 of 9 sold on 116)") || !strings.Contains(d.Reason, "0.6 now against 0.5 then") {
		t.Fatalf("same demand: %+v", d)
	}
	// Doubled, but one fill: still no probe.
	if _, d := evalCarry(thin(&LastCarry{Record: failed, BuysDay: 0.2}), params, nil, 0); d == nil || !strings.Contains(d.Reason, "1 in 1") {
		t.Errorf("one fill: %+v", d)
	}
	// Doubled with fills: probed again.
	r := thin(&LastCarry{Record: failed, BuysDay: 0.2})
	r.Fills, r.FillHours = 5, 5
	if p, d := evalCarry(r, params, nil, 0); d != nil || !p.Probe {
		t.Errorf("grown: %+v %+v", p, d)
	}
	// Unknown demand at the failed carry: no probe.
	if _, d := evalCarry(thin(&LastCarry{Record: failed, BuysDay: -1}), params, nil, 0); d == nil || !strings.Contains(d.Reason, "unknown") {
		t.Errorf("unknown: %+v", d)
	}
	// The last carry sold, or its record doesn't count yet: a probe as before.
	for _, rec := range []OwnSellThrough{{Listings: 2, Sold: 3}, {Listings: 1, Expired: 9}} {
		if p, d := evalCarry(thin(&LastCarry{Record: rec, BuysDay: 5}), params, nil, 0); d != nil || !p.Probe {
			t.Errorf("record %+v: %+v %+v", rec, p, d)
		}
	}
}

// TestBuysBeforeSQL runs sql/buys_before.sql on three snapshots of 116:
// 9061 bought 20 → 14 → 10.
func TestBuysBeforeSQL(t *testing.T) {
	if _, err := exec.LookPath("duckdb"); err != nil {
		if os.Getenv("WOW_TRADE_NEED_DUCKDB") != "" {
			t.Fatal("duckdb not on PATH")
		}
		t.Skip("duckdb not on PATH")
	}
	ah := t.TempDir()
	dir := filepath.Join(ah, "listings", "house=116", "date=2026-12-04")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	snap := func(stamp, rows string) string {
		return "COPY (SELECT TIMESTAMPTZ '" + stampTime(stamp) + "' AS snapshot_time, 'commodities' AS kind, * FROM (VALUES " + rows +
			") t(auction_id, item_id, quantity, unit_price)) TO '" + filepath.Join(dir, "commodities-"+stamp+".parquet") + "' (FORMAT parquet);"
	}
	script := snap("20261204T030000Z", "(1::BIGINT, 9061, 20, 2400::BIGINT), (2, 6533, 10, 2000)") +
		snap("20261204T040000Z", "(1::BIGINT, 9061, 14, 2400::BIGINT), (2, 6533, 10, 2000)") +
		snap("20261204T050000Z", "(1::BIGINT, 9061, 10, 2400::BIGINT), (2, 6533, 10, 2000)")
	if out, err := exec.Command("duckdb", "-bail", ":memory:", "-c", script).CombinedOutput(); err != nil {
		t.Fatalf("fixtures: %v: %s", err, out)
	}
	at := func(h int) int64 { return time.Date(2026, 12, 4, h, 0, 0, 0, time.UTC).Unix() }
	var rows []struct {
		ItemID int   `json:"item_id"`
		Buys   int64 `json:"buys"`
		Pairs  int   `json:"pairs"`
	}
	// 6533 until 05:00 (no buys, two pairs); 9061 until 04:00 (the 03→04
	// fill of 6 only, one pair).
	err := runSQL("buys_before.sql", map[string]any{"wowah_root": ah, "house": 116, "items": []int{9061, 6533},
		"untils": []int64{at(4), at(5)}, "lookback_h": 168}, &rows)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].ItemID != 6533 || rows[0].Buys != 0 || rows[0].Pairs != 2 ||
		rows[1].ItemID != 9061 || rows[1].Buys != 6 || rows[1].Pairs != 1 {
		t.Errorf("rows: %+v", rows)
	}
}

func itoa64(n int64) string { return strconv.FormatInt(n, 10) }
