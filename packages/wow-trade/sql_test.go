package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// TestCarrySQL runs sql/carry.sql through the duckdb CLI against a tiny
// local copy: two houses, three hourly snapshots, one partial fill on 116,
// and a vendor in Booty Bay.
func TestCarrySQL(t *testing.T) {
	if _, err := exec.LookPath(envOr("DUCKDB", "duckdb")); err != nil {
		if os.Getenv("WOW_TRADE_NEED_DUCKDB") != "" {
			t.Fatal("duckdb not on PATH")
		}
		t.Skip("duckdb not on PATH")
	}
	ah, gd := t.TempDir(), t.TempDir()
	day := "2026-12-04"
	for _, h := range []string{"110", "116"} {
		if err := os.MkdirAll(filepath.Join(ah, "listings", "house="+h, "date="+day), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mustMkdir := func(p string) string {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	mustMkdir(filepath.Join(ah, "items", "date="+day))
	v := "version=2026-12-03T21:16:02Z"
	for _, tb := range []string{"vend", "npc", "spz"} {
		mustMkdir(filepath.Join(gd, "tables", tb, v))
	}
	if err := os.WriteFile(filepath.Join(gd, "current.json"), []byte(`{"version":"2026-12-03T21:16:02Z"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	snap := func(house, stamp, rows string) string {
		p := filepath.Join(ah, "listings", "house="+house, "date="+day, "commodities-"+stamp+".parquet")
		return "COPY (SELECT TIMESTAMPTZ '" + stampTime(stamp) + "' AS snapshot_time, 'commodities' AS kind, * FROM (VALUES " + rows +
			") t(auction_id, item_id, quantity, unit_price)) TO '" + p + "' (FORMAT parquet);"
	}
	script := "SET TimeZone='UTC';\n" +
		// 9061 sells on 116 at 24s: listing 1 is partly bought 20 → 14 → 10.
		snap("116", "20261204T030000Z", "(1::BIGINT, 9061, 20, 2400::BIGINT), (2, 6533, 10, 2000)") +
		snap("116", "20261204T040000Z", "(1::BIGINT, 9061, 14, 2400::BIGINT), (2, 6533, 10, 2000)") +
		snap("116", "20261204T050000Z", "(1::BIGINT, 9061, 10, 2400::BIGINT), (2, 6533, 10, 2000)") +
		snap("110", "20261204T050000Z", "(10::BIGINT, 9061, 5, 1300::BIGINT), (11, 9061, 50, 1400), (12, 6533, 9, 500)") +
		"COPY (SELECT * FROM (VALUES (9061, TIMESTAMPTZ '2026-12-01 00:00:00+00', TIMESTAMPTZ '2026-12-01 00:00:00+00', 'Goblin Rocket Fuel', 0::BIGINT, 'Trade Goods', 'Explosives')," +
		" (6533, TIMESTAMPTZ '2026-12-01 00:00:00+00', TIMESTAMPTZ '2026-12-01 00:00:00+00', 'Aquadynamic Fish Attractor', 0::BIGINT, 'Consumable', 'Other'))" +
		" t(item_id, fetched_at, last_modified, name, sell_price, item_class, item_subclass)) TO '" + filepath.Join(ah, "items", "date="+day, "a.parquet") + "' (FORMAT parquet);" +
		"COPY (SELECT 6533 AS item_id, 2626 AS npc_id) TO '" + filepath.Join(gd, "tables", "vend", v, "data.parquet") + "' (FORMAT parquet);" +
		"COPY (SELECT 2626 AS npc_id, 'Old Man Heming' AS name, 'Fisherman' AS subname) TO '" + filepath.Join(gd, "tables", "npc", v, "data.parquet") + "' (FORMAT parquet);" +
		"COPY (SELECT 'c' AS kind, 2626 AS id, 1434 AS map, 274.0 AS x, 772.0 AS y) TO '" + filepath.Join(gd, "tables", "spz", v, "data.parquet") + "' (FORMAT parquet);"
	cmd := exec.Command(envOr("DUCKDB", "duckdb"), "-bail", ":memory:", "-c", script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixtures: %v: %s", err, out)
	}

	now := time.Date(2026, 12, 4, 5, 30, 0, 0, time.UTC)
	var rows []CarryRow
	err := runSQL("carry.sql", map[string]any{
		"wowah_root": ah, "wowgd_root": gd, "src": 110, "dst": 116, "cut": 0.15, "min_net": MinNetUnit,
		"lookback": now.Add(-Lookback), "settle_h": 24, "hours": []int{3, 4, 5, 6, 7, 8, 9, 10},
	}, &rows)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows: %+v", rows)
	}
	g, a := rows[1], rows[0] // ordered by item id: 6533, 9061
	if g.ItemID != 9061 || g.Name != "Goblin Rocket Fuel" || g.SettledMin != 2400 || g.Buys != 10 || g.Fills != 2 ||
		g.WindowBuys != 10 || g.WindowPairs != 2 || len(g.SrcLadder) != 2 || g.SrcLadder[0] != (Level{1300, 5}) ||
		g.DstSnapshot != "2026-12-04T05:00:00Z" {
		t.Errorf("GRF row: %+v", g)
	}
	if a.ItemID != 6533 || len(a.Vendors) != 1 || len(a.Vendors[0].Spawns) != 1 || a.Vendors[0].Spawns[0].Map != 1434 {
		t.Errorf("vendor row: %+v", a)
	}
	if why, _ := vendorVerdict(a.Vendors, HouseBlackwater); why == "" {
		t.Error("Booty Bay vendor not caught from the SQL row")
	}
}

func stampTime(stamp string) string {
	t, _ := time.Parse("20060102T150405Z", stamp)
	return t.Format("2006-01-02 15:04:05") + "+00"
}
