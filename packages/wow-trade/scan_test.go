package main

import (
	"strings"
	"testing"
	"time"
)

const scanInfoOut = `/x/SavedVariables/Auctionator.lua
saved      2026-12-03 22:07:28 PST (59m ago)
today      scan day 2528 (2026-12-03)
db version 8

realm                      items  newest day           items seen that day
PvP Alliance               53529  2528 (2026-12-03)    30306
PvP Neutral                14268  2527 (2026-12-02)    6
`

func TestScanInfoAndFreshness(t *testing.T) {
	a, err := parseScanInfo([]byte(scanInfoOut), ScanRealmAlliance)
	if err != nil || a.NewestDay != 2528 || a.Today != 2528 || a.NewestDate != "2026-12-03" {
		t.Fatalf("alliance: %+v %v", a, err)
	}
	n, _ := parseScanInfo([]byte(scanInfoOut), "PvP Neutral")
	if n.NewestDay != 2527 || n.Realm != "PvP Neutral" {
		t.Fatalf("neutral: %+v", n)
	}
	snap := time.Date(2026, 12, 4, 5, 4, 0, 0, time.UTC)
	a.Saved = time.Date(2026, 12, 4, 6, 7, 0, 0, time.UTC) // 10:07pm PST
	if ok, _ := scanNewer(a, snap); !ok {
		t.Error("today's 110 scan saved after the snapshot is newer")
	}
	if ok, why := scanNewer(a, a.Saved.Add(time.Minute)); ok || !strings.Contains(why, "before it") {
		t.Errorf("saved before the snapshot: %v %q", ok, why)
	}
	n.Saved = a.Saved
	if ok, why := scanNewer(n, snap); ok || !strings.Contains(why, "is from 2026-12-02") {
		t.Errorf("yesterday's 116 scan: %v %q", ok, why)
	}
}

func TestCarryWithScan(t *testing.T) {
	withDemandShare(t, 0.30)
	// The scan shows the 14s and 14s 50c units gone: 80 units from 15s.
	r := row(9061, "Goblin Rocket Fuel", 2399, 1400, 0)
	r.Scan = &RowScan{Min: 1500, Available: 80}
	p, d := evalCarry(r, params, nil, 0)
	if d != nil || p.BuyLimit != 1853 || p.Cost != 31*1500 || !strings.Contains(strings.Join(p.Flags, ","), "buy price from the Auctionator scan") {
		t.Fatalf("trimmed: %+v %+v", p, d)
	}
	// Above the buy limit (24s x 0.85 - 1s 50c = 18s 89c): dropped.
	r = row(9061, "Goblin Rocket Fuel", 2399, 1400, 0)
	r.Scan = &RowScan{Min: 1900, Available: 10}
	if _, d := evalCarry(r, params, nil, 0); d == nil || d.Reason != "scan price 19s over the buy limit 18s 89c" {
		t.Errorf("over the limit: %+v", d)
	}
	// Not in the scan: nothing listed.
	r.Scan = &RowScan{Missing: true}
	if _, d := evalCarry(r, params, nil, 0); d == nil || !strings.Contains(d.Reason, "not in the latest Auctionator scan of 110") {
		t.Errorf("missing: %+v", d)
	}
	// Every collector level gone: the scan's units at its price.
	if l := scanLadder([]Level{{1400, 30}, {1450, 100}}, 1600, 25); len(l) != 1 || l[0] != (Level{1600, 25}) {
		t.Errorf("scanLadder: %v", l)
	}
}

func TestRecipeWithScan(t *testing.T) {
	p := RecipeParams{Src: HouseAlliance, Dst: HouseBlackwater, IntervalH: 8, WindowH: 60}
	r := recipeRow()
	// The collector's copies at 25000 and 26000 are gone; 30000 is still there.
	r.SrcPrices = []int64{25000, 26000, 30000, 40000}
	r.Scan = &RowScan{Min: 30000, Available: 2}
	pick, _, drop := evalRecipe(r, p, nil, OwnSellThrough{}, 0)
	if pick == nil || pick.Cost != 30000 || pick.NetUnit != 42500-30000 {
		t.Fatalf("scan buy: %+v %+v", pick, drop)
	}
	// A scan cheaper than every collector copy is a copy that sold since an
	// earlier scan today, or one listed within the hour: buy the collector's.
	r.Scan = &RowScan{Min: 20000, Available: 1}
	if pick, _, drop := evalRecipe(r, p, nil, OwnSellThrough{}, 0); pick == nil || pick.Cost != 25000 {
		t.Errorf("scan below the collector: %+v %+v", pick, drop)
	}
	// The scan's cheapest is above every collector copy: nothing to buy.
	r.SrcPrices = []int64{25000, 26000}
	r.Scan = &RowScan{Min: 30000, Available: 1}
	if _, _, drop := evalRecipe(r, p, nil, OwnSellThrough{}, 0); drop == nil || !strings.Contains(drop.Reason, "not in the collector's latest snapshot") {
		t.Errorf("scan copy the collector lacks: %+v", drop)
	}
	r.SrcPrices = []int64{25000, 40000}
	r.Scan = &RowScan{Min: 40000, Available: 1}
	if _, _, drop := evalRecipe(r, p, nil, OwnSellThrough{}, 0); drop == nil || drop.Reason != "scan price 4g over the buy limit 3g 90s" {
		t.Errorf("over the limit: %+v", drop)
	}
	r.Scan = &RowScan{Missing: true}
	if _, _, drop := evalRecipe(r, p, nil, OwnSellThrough{}, 0); drop == nil || !strings.Contains(drop.Reason, "not in the latest Auctionator scan") {
		t.Errorf("missing: %+v", drop)
	}
	r.Kind = "pet"
	if pick, _, _ := evalRecipe(r, p, nil, OwnSellThrough{}, 0); pick == nil || pick.Cost != 25000 {
		t.Errorf("pet keeps the collector's price: %+v", pick)
	}
}

func TestScanLadderKeepsDearerLevels(t *testing.T) {
	// 14s gone, 14s 50c still there; a scan cheaper than the collector
	// changes nothing.
	if l := scanLadder([]Level{{1400, 30}, {1450, 100}}, 1450, 100); len(l) != 1 || l[0].Price != 1450 {
		t.Errorf("trim: %v", l)
	}
	if l := scanLadder([]Level{{1400, 30}}, 1300, 5); len(l) != 1 || l[0].Price != 1400 {
		t.Errorf("cheaper scan: %v", l)
	}
}
