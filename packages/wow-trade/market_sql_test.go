package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// TestMarketSQL runs sql/market.sql against a tiny local copy: a commodity
// partly bought on 116, and on 110 gear auctions of two keys (plain and
// suffixed) that vanish: the cheapest plain copy at LONG (a sale), a
// MEDIUM one and a dearer one (not), and the cheapest suffixed copy that a
// cheaper one replaces two hours later (not).
func TestMarketSQL(t *testing.T) {
	if _, err := exec.LookPath("duckdb"); err != nil {
		if os.Getenv("WOW_TRADE_NEED_DUCKDB") != "" {
			t.Fatal("duckdb not on PATH")
		}
		t.Skip("duckdb not on PATH")
	}
	ah := t.TempDir()
	day := "2026-12-04"
	for _, d := range []string{"listings/house=110/date=" + day, "listings/house=116/date=" + day, "items/date=" + day} {
		if err := os.MkdirAll(filepath.Join(ah, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	file := func(house, kind, stamp string) string {
		return filepath.Join(ah, "listings", "house="+house, "date="+day, kind+"-"+stamp+".parquet")
	}
	comm := func(house, stamp, rows string) string {
		return "COPY (SELECT TIMESTAMPTZ '" + stampTime(stamp) + "' AS snapshot_time, 'commodities' AS kind, * FROM (VALUES " + rows +
			") t(auction_id, item_id, quantity, unit_price)) TO '" + file(house, "commodities", stamp) + "' (FORMAT parquet);"
	}
	auc := func(house, stamp, rows string) string {
		return "COPY (SELECT TIMESTAMPTZ '" + stampTime(stamp) + "' AS snapshot_time, 'auctions' AS kind, auction_id, item_id, quantity, unit_price," +
			" unit_price * quantity AS buyout, NULL::BIGINT AS bid, time_left, bonus_lists FROM (VALUES " + rows +
			") t(auction_id, item_id, quantity, unit_price, time_left, bonus_lists)) TO '" + file(house, "auctions", stamp) + "' (FORMAT parquet);"
	}
	s1, s2, s3, s4 := "20261204T030000Z", "20261204T040000Z", "20261204T050000Z", "20261204T060000Z"
	none, sfx := "[]::INTEGER[]", "[5]::INTEGER[]"
	script := "SET TimeZone='UTC';\n" +
		comm("116", s1, "(1::BIGINT, 9061, 20, 2400::BIGINT), (2, 9061, 5, 2500)") +
		comm("116", s2, "(1::BIGINT, 9061, 14, 2400::BIGINT), (2, 9061, 5, 2500)") +
		comm("110", s1, "(5::BIGINT, 1, 1, 1::BIGINT)") +
		comm("110", s2, "(5::BIGINT, 1, 1, 1::BIGINT)") +
		comm("110", s3, "(5::BIGINT, 1, 1, 1::BIGINT)") +
		comm("110", s4, "(5::BIGINT, 1, 1, 1::BIGINT)") +
		auc("110", s1, "(10::BIGINT, 10331, 1, 60000::BIGINT, 'LONG', "+none+"), (11, 10331, 1, 61000, 'MEDIUM', "+none+"), (12, 10331, 1, 62000, 'VERY_LONG', "+none+"), (13, 10331, 1, 99000, 'VERY_LONG', "+none+"), (14, 10331, 1, 60000, 'VERY_LONG', "+none+"), (40, 10331, 1, 50000, 'VERY_LONG', "+sfx+")") +
		auc("110", s2, "(13::BIGINT, 10331, 1, 99000::BIGINT, 'VERY_LONG', "+none+")") +
		auc("110", s3, "(13::BIGINT, 10331, 1, 99000::BIGINT, 'VERY_LONG', "+none+"), (41, 10331, 1, 45000, 'VERY_LONG', "+sfx+")") +
		auc("110", s4, "(13::BIGINT, 10331, 1, 99000::BIGINT, 'VERY_LONG', "+none+"), (41, 10331, 1, 45000, 'VERY_LONG', "+sfx+")") +
		auc("116", s1, "(30::BIGINT, 10331, 1, 90000::BIGINT, 'LONG', "+none+")") +
		auc("116", s2, "(30::BIGINT, 10331, 1, 90000::BIGINT, 'LONG', "+none+")") +
		"COPY (SELECT * FROM (VALUES (9061, TIMESTAMPTZ '2026-12-01 00:00:00+00', TIMESTAMPTZ '2026-12-01 00:00:00+00', 'Goblin Rocket Fuel', 250::BIGINT, 'Trade Goods'))" +
		" t(item_id, fetched_at, last_modified, name, sell_price, item_class)) TO '" + filepath.Join(ah, "items", "date="+day, "a.parquet") + "' (FORMAT parquet);"
	if out, err := exec.Command("duckdb", "-bail", ":memory:", "-c", script).CombinedOutput(); err != nil {
		t.Fatalf("fixtures: %v: %s", err, out)
	}
	// Earlier days of Goblin Rocket Fuel on 116, for its earlier daily floor:
	// 20s on 12-01 (two hours at 19s and 21s), 21s on 12-02. Its snapshots
	// span 73 hours on 116 from 12-01 03:00.
	for _, e := range []struct{ date, stamp, rows string }{
		{"2026-12-01", "20261201T030000Z", "(1::BIGINT, 9061, 9, 1900::BIGINT)"},
		{"2026-12-01", "20261201T040000Z", "(1::BIGINT, 9061, 9, 2100::BIGINT)"},
		{"2026-12-02", "20261202T030000Z", "(1::BIGINT, 9061, 9, 2100::BIGINT)"},
	} {
		dir := filepath.Join(ah, "listings", "house=116", "date="+e.date)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		q := "SET TimeZone='UTC'; COPY (SELECT TIMESTAMPTZ '" + stampTime(e.stamp) + "' AS snapshot_time, 'commodities' AS kind, * FROM (VALUES " + e.rows +
			") t(auction_id, item_id, quantity, unit_price)) TO '" + filepath.Join(dir, "commodities-"+e.stamp+".parquet") + "' (FORMAT parquet);"
		if out, err := exec.Command("duckdb", "-bail", ":memory:", "-c", q).CombinedOutput(); err != nil {
			t.Fatalf("earlier days: %v: %s", err, out)
		}
	}

	// The client's item data: the gauntlets have no Battle.net record, and
	// it must not replace Goblin Rocket Fuel's.
	gd := t.TempDir()
	if err := os.MkdirAll(filepath.Join(gd, "itemdata"), 0o755); err != nil {
		t.Fatal(err)
	}
	idata := "COPY (SELECT * FROM (VALUES (10331, 8000::BIGINT), (9061, 999)) t(item_id, sell)) TO '" +
		filepath.Join(gd, "itemdata", "items.parquet") + "' (FORMAT parquet);"
	if out, err := exec.Command("duckdb", "-bail", ":memory:", "-c", idata).CombinedOutput(); err != nil {
		t.Fatalf("item data: %v: %s", err, out)
	}
	t.Setenv("WOW_TRADE_GEAR_DIR", gd)

	now := time.Date(2026, 12, 4, 7, 0, 0, 0, time.UTC)
	t.Setenv("WOWAH_ROOT", ah)
	m, err := readMarket(now, []string{"9061", "10331", "10331:5"})
	if err != nil {
		t.Fatal(err)
	}
	g, ok := m.at("9061", 116)
	if !ok || g.Kind != "commodity" || g.Name != "Goblin Rocket Fuel" || g.VendorSell != 250 || g.Floor != 2400 || g.unitsAtOrBelow(2400) != 14 ||
		g.Units != 19 || g.Buys != 6 || g.Sales != 1 || g.Hours != 73 || g.Snapshot != "2026-12-04T04:00:00Z" {
		t.Errorf("GRF on 116: %+v", g)
	}
	if g.PriorFloor != 2050 || g.PriorDays != 2 {
		t.Errorf("GRF's earlier daily floor on 116: %d over %d days, want 20s 50c over 2", g.PriorFloor, g.PriorDays)
	}
	if g, ok := m.at("9061", 110); !ok || g.Floor != 0 || g.Buys != 0 {
		t.Errorf("GRF on 110 (not listed): %+v", g)
	}
	// Two copies at 60000 vanished in one hour: one sale.
	a, _ := m.at("10331", 110)
	if a.Kind != "auction" || a.Sales != 1 || a.Buys != 1 || a.SaleMedian != 60000 || len(a.SalePrices) != 1 || a.SalePrices[0] != 60000 || a.Floor != 99000 || a.Units != 1 || a.Hours != 3 {
		t.Errorf("gauntlets on 110: %+v", a)
	}
	if a.VendorSell != 8000 {
		t.Errorf("gauntlets' vendor price from the client's item data: %d", a.VendorSell)
	}
	if s, _ := m.at("10331:5", 110); s.Sales != 0 || s.Floor != 45000 || s.VendorSell != 8000 {
		t.Errorf("suffixed gauntlets on 110: %+v", s)
	}
	if b, _ := m.at("10331", 116); b.Sales != 0 || b.Floor != 90000 {
		t.Errorf("gauntlets on 116: %+v", b)
	}
	if m.lowFloor("10331") != 90000 || m.lowFloor("10331:5") != 45000 {
		t.Errorf("lowFloor %d %d", m.lowFloor("10331"), m.lowFloor("10331:5"))
	}
}
