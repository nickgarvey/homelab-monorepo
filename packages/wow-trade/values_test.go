package main

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// testNow is when the value tests run; gearSalesOf's sales are an hour before.
var testNow = time.Date(2026, 12, 6, 23, 0, 0, 0, time.UTC)

func gearSalesOf(house, item, bonus int, prices ...int64) []GearSale {
	var out []GearSale
	for i, p := range prices {
		out = append(out, GearSale{House: house, ItemID: item, Bonus: bonus, AuctionID: int64(i + 1), UnitPrice: p,
			LastSeen: testNow.Add(-time.Hour).Format(time.RFC3339)})
	}
	return out
}

func TestGearBuyLimitMatchesRules(t *testing.T) {
	// 1g list on 110 (95s after the cut), 2s deposit, 40% per listing, 3 listings
	l := gearBuyLimit(9500, 200, 0.4, 3)
	if l <= 0 || l > 9500-3500 {
		t.Fatalf("limit %d: must leave the 35s net", l)
	}
	pSold, fails := horizonOutcome(0.4, 3)
	net := float64(9500 - l)
	if e := pSold*net - fails*200; e < GearMinExpected*float64(l+200)-1 {
		t.Errorf("limit %d expects %.0f, under %.0f%% of the stake", l, e, GearMinExpected*100)
	}
}

func TestValueLineCap(t *testing.T) {
	in := valueInputs{IntervalH: 8, Now: testNow, Floor24: map[[3]int]int64{}}
	// a suffixed item resold on 110 at 3g 34s: half is 1g 67s; the rules allow more
	v := ValueRow{Route: "116->110", ItemID: 15156, Bonus: 12751, Name: "Nocturnal Cap", Suffix: "of the Bandit",
		Quality: "UNCOMMON", List: 33396, Deposit: 1053, PSell8h: 0.35, StrictSales: 22, HistSource: "variant"}
	sales := gearSalesOf(110, 15156, 12751, 30000, 33000, 34000, 36000, 40000)
	l, why := valueLine(v, in, sales)
	if l == nil {
		t.Fatalf("dropped: %s", why)
	}
	if want := int64(math.Floor(BargainMaxShare * 33396)); l.Cap != want || l.Limit < want {
		t.Errorf("cap %d (limit %d), want %d", l.Cap, l.Limit, want)
	}
	if l.ScanHouse != 116 || l.SellHouse != 110 || l.MatchKey != "15156:of the Bandit" || l.Key != "15156:12751" ||
		l.Name != "Nocturnal Cap of the Bandit" {
		t.Errorf("line %+v", l)
	}
	// a low floor where it is scanned holds the cap to half of it
	in.Floor24[[3]int{116, 15156, 12751}] = 20000
	if l, _ := valueLine(v, in, sales); l == nil || l.Cap != 10000 || l.Floor24 != 20000 {
		t.Errorf("cap %+v, want half the 2g floor at 116", l)
	}
	// the floor at the sell house is not the scan house's
	delete(in.Floor24, [3]int{116, 15156, 12751})
	in.Floor24[[3]int{110, 15156, 12751}] = 20000
	if l, _ := valueLine(v, in, sales); l == nil || l.Cap != int64(math.Floor(BargainMaxShare*33396)) {
		t.Errorf("cap %+v: 110's floor must not count for a scan at 116", l)
	}
	// a dear deposit: the rules' limit binds under half the list
	v2 := ValueRow{Route: "116->110", ItemID: 1, Name: "Dear Deposit", List: 20000, Deposit: 2000, PSell8h: 0.3,
		StrictSales: 5, HistSource: "variant"}
	l2, why := valueLine(v2, valueInputs{IntervalH: 8, Now: testNow}, gearSalesOf(110, 1, 0, 19000, 20000, 20000, 21000, 22000))
	if l2 == nil {
		t.Fatalf("dropped: %s", why)
	}
	if l2.Cap >= 10000 || l2.Cap != l2.Limit {
		t.Errorf("cap %d, limit %d: the rules' limit should bind under half of 2g", l2.Cap, l2.Limit)
	}
}

func TestValueLineListFollowsRecentSales(t *testing.T) {
	in := valueInputs{IntervalH: 8, Now: testNow}
	v := ValueRow{Route: "110->110", ItemID: 5, Name: "Thing", List: 50000, Deposit: 500, PSell8h: 0.3,
		StrictSales: 6, HistSource: "variant"}
	sales := gearSalesOf(110, 5, 0, 48000, 50000, 51000, 52000, 53000)
	for i := range sales[:2] { // two sold days ago, at the old price
		sales[i].LastSeen = testNow.Add(-72 * time.Hour).Format(time.RFC3339)
	}
	sales[2].UnitPrice, sales[3].UnitPrice, sales[4].UnitPrice = 20000, 22000, 24000 // the market fell
	l, why := valueLine(v, in, sales)
	if l == nil || l.List != 22000 {
		t.Fatalf("list %+v (%s), want the 48h median 2g 20s", l, why)
	}
	for i := range sales {
		sales[i].LastSeen = testNow.Add(-72 * time.Hour).Format(time.RFC3339)
	}
	if _, why := valueLine(v, in, sales); why != "under 3 real sales in 48h" {
		t.Errorf("no recent sale: %q", why)
	}
	// two recent sales are too few to price it
	sales[3].LastSeen = testNow.Format(time.RFC3339)
	sales[4].LastSeen = testNow.Format(time.RFC3339)
	if _, why := valueLine(v, in, sales); why != "under 3 real sales in 48h" {
		t.Errorf("two recent sales: %q", why)
	}
	// the list price never goes above the highest real sale
	l, _ = valueLine(v, in, gearSalesOf(110, 5, 0, 30000, 31000, 40000, 40000, 40000, 34000))
	if l == nil || l.List != 37000 {
		t.Errorf("list %+v, want the 48h median 3g 70s", l)
	}
}

func TestValueLineDrops(t *testing.T) {
	in := valueInputs{IntervalH: 8, Now: testNow, Held: map[[2]int]int{{7, 110}: 1}}
	base := ValueRow{Route: "110->110", ItemID: 5, Name: "Thing", List: 50000, Deposit: 500, PSell8h: 0.3,
		StrictSales: 6, HistSource: "variant"}
	five := gearSalesOf(110, 5, 0, 48000, 50000, 51000, 52000, 53000)
	if _, why := valueLine(base, in, five[:4]); why != "too few real sales" {
		t.Errorf("4 sales on 110: %q", why)
	}
	cancel := append([]GearSale(nil), five...)
	cancel[0].SameSeller = true
	if _, why := valueLine(base, in, cancel); why != "too few real sales" {
		t.Errorf("one sale a repost: %q", why)
	}
	held := base
	held.ItemID = 7
	if _, why := valueLine(held, in, gearSalesOf(110, 7, 0, 1, 2, 3, 4, 5)); why != "already held or listed" {
		t.Errorf("held: %q", why)
	}
	unnamed := base
	unnamed.Bonus, unnamed.Suffix = 99999, "bonus 99999"
	if _, why := valueLine(unnamed, in, five); !strings.HasPrefix(why, "suffix without a name") {
		t.Errorf("unnamed suffix: %q", why)
	}
	grey := base
	grey.Quality = "POOR"
	if _, why := valueLine(grey, in, five); why != "poor quality" {
		t.Errorf("grey item: %q", why)
	}
	white := base
	white.Quality = "COMMON"
	if _, why := valueLine(white, in, five); why != "common (white) quality" {
		t.Errorf("white item: %q", why)
	}
	carried := base
	carried.Route = "110->116"
	if _, why := valueLine(carried, in, gearSalesOf(116, 5, 0, 48000, 50000, 51000)); !strings.HasPrefix(why, "carried to 116") {
		t.Errorf("110→116: %q", why)
	}
	capped := in
	capped.ItemCap = func(int) int64 { return 0 }
	if _, why := valueLine(base, capped, five); why != "no price worth paying" {
		t.Errorf("item cap reached: %q", why)
	}
}

func TestValueLinesKeepsTheBestRoutePerScanHouse(t *testing.T) {
	rows := []ValueRow{
		{Route: "110->116", ItemID: 9, Name: "Ring", List: 40000, Deposit: 100, PSell8h: 0.4, StrictSales: 5, HistSource: "variant"},
		{Route: "110->110", ItemID: 9, Name: "Ring", List: 20000, Deposit: 20, PSell8h: 0.4, StrictSales: 6, HistSource: "variant"},
		{Route: "116->110", ItemID: 9, Name: "Ring", List: 20000, Deposit: 20, PSell8h: 0.4, StrictSales: 6, HistSource: "variant"},
	}
	var ss []GearSale
	ss = append(ss, gearSalesOf(116, 9, 0, 39000, 40000, 41000)...)
	ss = append(ss, gearSalesOf(110, 9, 0, 19000, 20000, 20000, 21000, 22000)...)
	lines, dropped := valueLines(rows, valueInputs{IntervalH: 8, Now: testNow, Sales: ss})
	if dropped["carried to 116 (the plan's gear screen)"] != 1 || len(lines) != 2 {
		t.Fatalf("lines %+v, dropped %v", lines, dropped)
	}
	if lines[0].ScanHouse != 110 || lines[0].Route != "110->110" || lines[1].ScanHouse != 116 || lines[1].Route != "116->110" {
		t.Errorf("lines %+v", lines)
	}
	tsv := valuesTSV(lines)
	if !strings.Contains(tsv, "110\t9\t9\t9\tRing\t") || !strings.Contains(tsv, "116\t9\t9\t9\tRing\t") {
		t.Errorf("tsv %q", tsv)
	}
}

func TestImportBargains(t *testing.T) {
	in := `{"name":"Bargains: Dec 6, 15:04","created":1796598240,"house":110,"items":[{"id":15156,"key":"15156:12751","name":"Nocturnal Cap of the Bandit","cap":16698,"list":33396,"sell":110}]}
{"name":"Bargains: Dec 6, 15:30","created":1796599800,"house":116,"items":[]}
`
	lists, err := parseBargainLists(strings.NewReader(in))
	if err != nil || len(lists) != 2 {
		t.Fatalf("%v %v", lists, err)
	}
	dir := t.TempDir()
	n, err := importBargains(dir, lists)
	if err != nil || n != 1 {
		t.Fatalf("wrote %d, %v (an empty list writes nothing)", n, err)
	}
	if n, _ := importBargains(dir, lists); n != 0 {
		t.Errorf("a second import wrote %d", n)
	}
	paths, _ := filepath.Glob(filepath.Join(dir, "*-bargains.json"))
	if len(paths) != 1 {
		t.Fatalf("records %v", paths)
	}
	b, _ := os.ReadFile(paths[0])
	var rec struct {
		Name    string `json:"name"`
		Created int64  `json:"created"`
		Items   []struct {
			Method   string `json:"method"`
			Key      string `json:"key"`
			MaxUnit  int64  `json:"max_unit"`
			ListUnit int64  `json:"list_unit"`
		} `json:"items"`
	}
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatal(err)
	}
	if rec.Name != "Bargains: Dec 6, 15:04" || len(rec.Items) != 1 || rec.Items[0].Method != "bargain" ||
		rec.Items[0].MaxUnit != 16698 || rec.Items[0].ListUnit != 33396 || rec.Items[0].Key != "15156:12751" {
		t.Errorf("record %s", b)
	}
	recs, err := readPlanRecords(dir)
	if err != nil || len(recs) != 1 || planEntries(recs, time.Unix(1796598240+60, 0))["15156:12751"].sellHouse != 110 {
		t.Errorf("advice can't read it: %v %v", recs, err)
	}
}
