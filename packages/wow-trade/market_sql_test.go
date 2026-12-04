package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// TestMarketSQL runs sql/market.sql against a tiny local copy: a commodity
// partly bought on 116, and on 110 three gear auctions that vanish: one
// bought (LONG left), one expired (MEDIUM left) and one reposted at the
// same price.
func TestMarketSQL(t *testing.T) {
	if _, err := exec.LookPath(envOr("DUCKDB", "duckdb")); err != nil {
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
			" unit_price * quantity AS buyout, NULL::BIGINT AS bid, time_left FROM (VALUES " + rows +
			") t(auction_id, item_id, quantity, unit_price, time_left)) TO '" + file(house, "auctions", stamp) + "' (FORMAT parquet);"
	}
	s1, s2 := "20261204T030000Z", "20261204T040000Z"
	script := "SET TimeZone='UTC';\n" +
		comm("116", s1, "(1::BIGINT, 9061, 20, 2400::BIGINT), (2, 9061, 5, 2500)") +
		comm("116", s2, "(1::BIGINT, 9061, 14, 2400::BIGINT), (2, 9061, 5, 2500)") +
		comm("110", s1, "(5::BIGINT, 1, 1, 1::BIGINT)") +
		comm("110", s2, "(5::BIGINT, 1, 1, 1::BIGINT)") +
		auc("110", s1, "(10::BIGINT, 10331, 1, 60000::BIGINT, 'LONG'), (11, 10331, 1, 61000, 'MEDIUM'), (12, 10331, 1, 62000, 'VERY_LONG'), (13, 10331, 1, 99000, 'VERY_LONG')") +
		auc("110", s2, "(20::BIGINT, 10331, 1, 62000::BIGINT, 'VERY_LONG'), (13, 10331, 1, 99000, 'VERY_LONG')") +
		auc("116", s1, "(30::BIGINT, 10331, 1, 90000::BIGINT, 'LONG')") +
		auc("116", s2, "(30::BIGINT, 10331, 1, 90000::BIGINT, 'LONG')") +
		"COPY (SELECT * FROM (VALUES (9061, TIMESTAMPTZ '2026-12-01 00:00:00+00', TIMESTAMPTZ '2026-12-01 00:00:00+00', 'Goblin Rocket Fuel', 250::BIGINT))" +
		" t(item_id, fetched_at, last_modified, name, sell_price)) TO '" + filepath.Join(ah, "items", "date="+day, "a.parquet") + "' (FORMAT parquet);"
	if out, err := exec.Command(envOr("DUCKDB", "duckdb"), "-bail", ":memory:", "-c", script).CombinedOutput(); err != nil {
		t.Fatalf("fixtures: %v: %s", err, out)
	}

	now := time.Date(2026, 12, 4, 5, 0, 0, 0, time.UTC)
	t.Setenv("WOWAH_ROOT", ah)
	m, err := readMarket(now, []int{9061, 10331})
	if err != nil {
		t.Fatal(err)
	}
	g, ok := m.at(9061, 116)
	if !ok || g.Name != "Goblin Rocket Fuel" || g.VendorSell != 250 || g.Floor != 2400 || g.FloorUnits != 14 ||
		g.Units != 19 || g.Buys != 6 || g.Hours != 1 || g.Snapshot != "2026-12-04T04:00:00Z" {
		t.Errorf("GRF on 116: %+v", g)
	}
	if g, ok := m.at(9061, 110); !ok || g.Floor != 0 || g.Buys != 0 {
		t.Errorf("GRF on 110 (not listed): %+v", g)
	}
	// Only auction 10 counts: 11 had MEDIUM left, 12 was reposted as 20 at
	// the same price, 13 is still up.
	a, _ := m.at(10331, 110)
	if a.Buys != 1 || a.Floor != 62000 || a.Units != 2 {
		t.Errorf("gauntlets on 110: %+v", a)
	}
	if b, _ := m.at(10331, 116); b.Buys != 0 || b.Floor != 90000 {
		t.Errorf("gauntlets on 116: %+v", b)
	}
	if m.lowFloor(10331) != 62000 {
		t.Errorf("lowFloor %d", m.lowFloor(10331))
	}
}
