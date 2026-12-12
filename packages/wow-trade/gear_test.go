package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const candCSV = `route,vid,item_id,bonus,name,suffix,suffix_source,req,quality,slot,buy,list_price,net,deposit,deposit_est,p_sell_8h,break_even,exp_profit,d_any,d_top_at_price,top_spec,emp_8h,strict_sales,sales_8h,new_listings,hist_source,sale_min,sale_p25,sale_med,sale_max,n_now_dest,roi_8h
110->116,5,1121,0,Feet of the Lynx,—,none,17,UNCOMMON,FEET,49800.0,79447.5,17730.375,1075.0,False,0.35,0.057,2000.0,0.01,0.002,DRUID.FERAL,0.2,7,3,15,variant,46950.0,79447.5,95598.0,199999.0,2,0.04
110->110,9,6543,12761,Willow Bracers,of Shadow Wrath,suffix_stats:wowhead_exact,13,UNCOMMON,WRIST,8200.0,16939.5,7892.5,29.4,True,0.21,0.0037,1500.0,0.01,0.002,MAGE.FIRE,0.3,15,4,13,variant,9899.0,15000.0,16940.0,27655.0,6,0.18
`

func TestParseCandidates(t *testing.T) {
	cs, err := parseCandidates(strings.NewReader(candCSV))
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 2 {
		t.Fatalf("%+v", cs)
	}
	a, b := cs[0], cs[1]
	if a.Route != "110->116" || a.ItemID != 1121 || a.Bonus != 0 || a.Buy != 49800 || a.StrictSales != 7 || a.DepositEst || a.Req != 17 {
		t.Errorf("a: %+v", a)
	}
	if b.Bonus != 12761 || b.Suffix != "of Shadow Wrath" || !b.DepositEst || b.SaleMed != 16940 || b.NNowDest != 6 {
		t.Errorf("b: %+v", b)
	}
	if cs, err := parseCandidates(strings.NewReader("")); err != nil || cs != nil {
		t.Errorf("empty file: %v %v", cs, err)
	}
}

func i64(n int64) *int64 { return &n }

func TestScanMatch(t *testing.T) {
	scan := []ScanPrice{
		{Key: "6543", ItemID: 6543, LastMin: i64(21200), LastSeenDay: 2528},
		{Key: "gr:6543:1", ItemID: 6543, Suffix: "of Intellect", SuffixIndex: 1, LastMin: i64(10555), LastSeenDay: 2528},
		{Key: "gr:6543:14", ItemID: 6543, Suffix: "of Intellect", SuffixIndex: 14, LastMin: i64(5896), LastSeenDay: 2528},
		{Key: "gr:6543:45", ItemID: 6543, Suffix: "of Shadow Wrath", SuffixIndex: 45, LastMin: i64(21200), LastSeenDay: 2527},
		{Key: "gr:6543:#99", ItemID: 6543, Suffix: "#99", SuffixIndex: 99, LastMin: i64(100), LastSeenDay: 2528},
		{Key: "1121", ItemID: 1121, LastMin: i64(50000), LastSeenDay: 2528},
	}
	cases := []struct {
		c    GearCand
		want string
	}{
		{GearCand{ItemID: 6543, Bonus: 12761, Suffix: "of Shadow Wrath"}, "gr:6543:45"},
		{GearCand{ItemID: 6543, Bonus: 12729, Suffix: "of Intellect"}, "gr:6543:14"}, // the bonus id's own index
		{GearCand{ItemID: 6543, Bonus: 12905, Suffix: "of Intellect"}, "gr:6543:1"},  // neither: the higher price
		{GearCand{ItemID: 6543, Bonus: 12749, Suffix: "bonus 12749"}, ""},            // index 52 not in the scan
		{GearCand{ItemID: 1121, Bonus: 0, Suffix: "—"}, "1121"},
		{GearCand{ItemID: 6543, Bonus: 0}, "6543"},
	}
	for _, c := range cases {
		got := scanMatch(scan, c.c)
		key := ""
		if got != nil {
			key = got.Key
		}
		if key != c.want {
			t.Errorf("%+v: %q, want %q", c.c, key, c.want)
		}
	}
}

func TestEvalGear(t *testing.T) {
	cs, err := parseCandidates(strings.NewReader(candCSV))
	if err != nil {
		t.Fatal(err)
	}
	lynx, bracers := cs[0], cs[1]
	to116 := gearParams{HouseAlliance, HouseBlackwater, 8}
	info := &ScanInfo{Realm: ScanRealmAlliance, NewestDay: 2528, NewestDate: "2026-12-03"}
	scan := []ScanPrice{{Key: "1121", ItemID: 1121, LastMin: i64(48000), LastSeenDay: 2528, LastSeenDate: "2026-12-03"}}
	real := func(prices ...int64) []GearSale {
		var out []GearSale
		for _, p := range prices {
			out = append(out, GearSale{House: 116, ItemID: 1121, UnitPrice: p})
		}
		return out
	}

	pick, d, drop := evalGear(lynx, to116, real(46950, 79447, 95598, 120000), scan, info, OwnSellThrough{}, 0)
	if pick == nil {
		t.Fatalf("dropped: %+v", drop)
	}
	// List 7g94s48c: 6g75s30c after the cut, less the scan's 4g80s.
	if pick.Method != "gear" || pick.Key != "1121" || pick.Cost != 48000 || pick.ListPrice != 79448 ||
		pick.NetUnit != 19530 || pick.DepositUnit != 1075 || pick.BuyHouse != 110 || pick.SellHouse != 116 {
		t.Errorf("pick: %+v", pick)
	}
	if d.Genuine != 4 || d.SaleMed != 87522 || d.ScanKey != "1121" || pick.PSellSource != "market" || pick.PSell != 0.26 || pick.Listings != 3 {
		t.Errorf("detail: %+v", d)
	}

	// Death Bindings: the "sales" at 15-16g were one seller's cancels.
	fake := real(150897, 160897, 160900)
	for i := range fake {
		fake[i].SameSeller = true
	}
	fake[2].CheaperNow = true
	if p, _, drop := evalGear(lynx, to116, fake, scan, info, OwnSellThrough{}, 0); p != nil || !strings.Contains(drop.Reason, "0 of 3 sales look real") {
		t.Errorf("reposts: %v %+v", p, drop)
	}
	// Under 35s at the 25th percentile, so list at the median.
	cheap := lynx
	cheap.List, cheap.PSell = 60000, 0.35
	if p, _, _ := evalGear(cheap, to116, real(46950, 60000, 95598, 120000), scan, info, OwnSellThrough{}, 0); p == nil || p.ListPrice != 77799 ||
		!strings.Contains(strings.Join(p.Flags, ","), "median") {
		t.Errorf("median listing: %+v", p)
	}
	// A rare seller (2% per listing): the buy limit falls under the price.
	low := lynx
	low.Emp8h = 0.02
	if p, _, drop := evalGear(low, to116, real(46950, 79447, 95598, 120000), scan, info, OwnSellThrough{}, 0); p != nil || !strings.Contains(drop.Reason, "over the limit") {
		t.Errorf("low expected: %v %+v", p, drop)
	}
	// The scan's price rose past the limit, or the scan didn't see it today.
	high := []ScanPrice{{Key: "1121", ItemID: 1121, LastMin: i64(70000), LastSeenDay: 2528}}
	if p, _, drop := evalGear(lynx, to116, real(46950, 79447, 95598), high, info, OwnSellThrough{}, 0); p != nil || !strings.Contains(drop.Reason, "over the buy limit") {
		t.Errorf("scan price: %v %+v", p, drop)
	}
	old := []ScanPrice{{Key: "1121", ItemID: 1121, LastMin: i64(40000), LastSeenDay: 2526, LastSeenDate: "2026-12-01"}}
	if p, _, drop := evalGear(lynx, to116, real(46950, 79447, 95598), old, info, OwnSellThrough{}, 0); p != nil || !strings.Contains(drop.Reason, "not seen in the latest scan") {
		t.Errorf("old scan: %v %+v", p, drop)
	}
	if p, _, drop := evalGear(lynx, to116, real(46950, 79447, 95598), nil, info, OwnSellThrough{}, 0); p != nil || !strings.Contains(drop.Reason, "not in the Auctionator scan") {
		t.Errorf("no scan line: %v %+v", p, drop)
	}
	grey := lynx
	grey.Quality = "POOR"
	if p, _, drop := evalGear(grey, to116, real(46950, 79447, 95598, 120000), scan, info, OwnSellThrough{}, 0); p != nil || drop.Reason != "poor quality" {
		t.Errorf("grey item: %+v %+v", p, drop)
	}
	white := lynx
	white.Quality = "COMMON"
	if p, _, drop := evalGear(white, to116, real(46950, 79447, 95598, 120000), scan, info, OwnSellThrough{}, 0); p != nil || drop.Reason != "common (white) quality" {
		t.Errorf("white item: %+v %+v", p, drop)
	}
	if p, _, drop := evalGear(lynx, to116, real(46950, 79447, 95598), scan, info, OwnSellThrough{}, 1); p != nil || !strings.Contains(drop.Reason, "already listed") {
		t.Errorf("listed: %v %+v", p, drop)
	}
	// Listed far above what similar gear sells for: dropped (Mighty Armsplints of the Prophet,
	// 2026-12-06, listed at 55g against a 3g peer price). Within 1.25x it stays, with the
	// peer price in its flags.
	peer := lynx
	peer.PeerFair, peer.PeerLevel = 50000, 0
	if p, _, drop := evalGear(peer, to116, real(46950, 79447, 95598, 120000), scan, info, OwnSellThrough{}, 0); p != nil ||
		!strings.Contains(drop.Reason, "over 1.25× the peer price 5g (the item's suffixes)") {
		t.Errorf("over the peer price: %v %+v", p, drop)
	}
	peer.PeerFair = 65000
	if p, _, drop := evalGear(peer, to116, real(46950, 79447, 95598, 120000), scan, info, OwnSellThrough{}, 0); p == nil ||
		!strings.Contains(strings.Join(p.Flags, ","), "peer price 6g 50s (the item's suffixes)") {
		t.Errorf("within the peer price: %+v %+v", p, drop)
	}
	// The network price limits it the same way.
	peer.NetFair = 50000
	if p, _, drop := evalGear(peer, to116, real(46950, 79447, 95598, 120000), scan, info, OwnSellThrough{}, 0); p != nil ||
		!strings.Contains(drop.Reason, "over 1.25× the network price 5g") {
		t.Errorf("over the network price: %v %+v", p, drop)
	}
	peer.NetFair = 70000
	if p, _, drop := evalGear(peer, to116, real(46950, 79447, 95598, 120000), scan, info, OwnSellThrough{}, 0); p == nil ||
		!strings.Contains(strings.Join(p.Flags, ","), "network price 7g") {
		t.Errorf("within the network price: %+v %+v", p, drop)
	}
	// No scan at all: kept, flagged unchecked.
	if p, _, _ := evalGear(lynx, to116, real(46950, 79447, 95598), nil, nil, OwnSellThrough{}, 0); p == nil || p.Cost != 49800 ||
		!strings.Contains(strings.Join(p.Flags, ","), "unchecked") {
		t.Errorf("unchecked: %+v", p)
	}

	// Same-house resale: 5% cut, faction deposit, needs 5 real sales.
	to110 := gearParams{HouseAlliance, HouseAlliance, 8}
	bscan := []ScanPrice{{Key: "gr:6543:45", ItemID: 6543, Suffix: "of Shadow Wrath", SuffixIndex: 45, LastMin: i64(8200), LastSeenDay: 2528}}
	sales := []GearSale{}
	for _, p := range []int64{9899, 15000, 16940, 20000, 27655} {
		sales = append(sales, GearSale{House: 110, ItemID: 6543, Bonus: 12761, UnitPrice: p})
	}
	p, _, drop := evalGear(bracers, to110, sales, bscan, info, OwnSellThrough{}, 0)
	if p == nil {
		t.Fatalf("resale dropped: %+v", drop)
	}
	if p.Key != "6543:12761" || p.SellHouse != 110 || p.DepositUnit != 29 || p.NetUnit != 16093-8200 ||
		p.Name != "Willow Bracers of Shadow Wrath" {
		t.Errorf("resale: %+v", p)
	}
	if p, _, drop := evalGear(bracers, to110, sales[:4], bscan, info, OwnSellThrough{}, 0); p != nil || !strings.Contains(drop.Reason, "4 of 4") {
		t.Errorf("too few resale sales: %v %+v", p, drop)
	}
}

// TestGearSalesSQL runs sql/gear_sales.sql on a work.duckdb with the Death
// Bindings pattern from 116 on 2026-12-02/03 and one clean sale.
func TestGearSalesSQL(t *testing.T) {
	if _, err := exec.LookPath("duckdb"); err != nil {
		if os.Getenv("WOW_TRADE_NEED_DUCKDB") != "" {
			t.Fatal("duckdb not on PATH")
		}
		t.Skip("duckdb not on PATH")
	}
	db := filepath.Join(t.TempDir(), "work.duckdb")
	script := `SET TimeZone='UTC';
CREATE TABLE auctions AS SELECT house, auction_id, item_id, bonus, first_seen::TIMESTAMPTZ AS first_seen,
  last_seen::TIMESTAMPTZ AS last_seen, unit_price::BIGINT AS unit_price, sale_strict FROM (VALUES
  (116, 1, 286981, 0, '2026-12-02 11:04:29+00', '2026-12-02 22:04:29+00', 160900, true),
  (116, 2, 286981, 0, '2026-12-02 14:04:28+00', '2026-12-02 21:04:29+00', 40899, false),
  (116, 3, 286981, 0, '2026-12-02 18:04:29+00', '2026-12-03 01:04:31+00', 40899, false),
  (116, 4, 286981, 0, '2026-12-03 15:04:29+00', '2026-12-03 16:04:29+00', 20897, false),
  (116, 5, 286981, 0, '2026-12-03 16:04:29+00', '2026-12-03 18:04:29+00', 160897, true),
  (116, 6, 286981, 0, '2026-12-03 16:04:29+00', '2026-12-03 18:04:29+00', 150897, true),
  (116, 7, 1121, 0, '2026-12-03 01:00:00+00', '2026-12-03 03:00:00+00', 79447, true),
  (116, 8, 1121, 0, '2026-12-03 01:00:00+00', '2026-12-03 09:00:00+00', 99900, false),
  (116, 9, 1121, 0, '2026-12-03 05:00:00+00', '2026-12-03 06:00:00+00', 89900, true),
  (116, 10, 1121, 0, '2026-12-03 07:00:00+00', '2026-12-03 08:00:00+00', 85000, false),
  (110, 11, 1121, 0, '2026-12-03 01:00:00+00', '2026-12-03 02:00:00+00', 50000, true),
  (110, 12, 11992, 12751, '2026-12-10 05:53:42+00', '2026-12-10 06:53:39+00', 81500, true),
  (110, 13, 11992, 12755, '2026-12-10 06:53:39+00', '2026-12-10 06:53:39+00', 81500, false),
  (110, 14, 11992, 12726, '2026-12-11 01:00:00+00', '2026-12-11 05:30:06+00', 40000, true),
  (110, 15, 11992, 12724, '2026-12-11 01:00:00+00', '2026-12-11 05:30:06+00', 40000, true)
) t(house, auction_id, item_id, bonus, first_seen, last_seen, unit_price, sale_strict);`
	cmd := exec.Command("duckdb", "-bail", db)
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v: %s", err, out)
	}
	var rows []GearSale
	if err := runSQLOnDB(db, "gear_sales.sql", map[string]any{
		"items": []int{286981, 1121, 11992}, "repost_h": GearRepostH, "ending": GearRepostEnding,
	}, &rows); err != nil {
		t.Fatal(err)
	}
	got := map[int64]GearSale{}
	for _, r := range rows {
		got[r.AuctionID] = r
	}
	if len(rows) != 9 {
		t.Fatalf("rows: %+v", rows)
	}
	// 160900 vanished beside the 40899 copies: not the cheapest, and the same ending.
	if s := got[1]; !s.CheaperNow || !s.SameSeller || s.genuine() {
		t.Errorf("160900: %+v", s)
	}
	// 160897 beside 150897; both beside the 20897 copy two hours before.
	if s := got[5]; !s.CheaperNow || !s.SameSeller {
		t.Errorf("160897: %+v", s)
	}
	if s := got[6]; s.CheaperNow || !s.SameSeller || s.genuine() {
		t.Errorf("150897: %+v", s)
	}
	// 7.94g: the cheapest, nothing cheaper after, no other copy at its ending: real.
	if s := got[7]; !s.genuine() {
		t.Errorf("79447: %+v", s)
	}
	// 8.99g: an 8.50g copy two hours later.
	if s := got[9]; !s.CheaperAfter || s.genuine() {
		t.Errorf("89900: %+v", s)
	}
	if s := got[11]; s.House != 110 || !s.genuine() {
		t.Errorf("110 sale: %+v", s)
	}
	// Vermilion Band of the Bandit at 8.15g beside the Knight at 8.15g: one
	// seller's wall of suffixes.
	if s := got[12]; !s.SameSeller || s.genuine() {
		t.Errorf("81500 wall: %+v", s)
	}
	// Two suffixes at a round 4g: a common price, not one seller.
	if s := got[14]; !s.genuine() {
		t.Errorf("40000: %+v", s)
	}
}

func TestEvalGearDepositsAndHighEnd(t *testing.T) {
	cs, err := parseCandidates(strings.NewReader(candCSV))
	if err != nil {
		t.Fatal(err)
	}
	lynx := cs[0]
	to116 := gearParams{HouseAlliance, HouseBlackwater, 8}
	scan := []ScanPrice{{Key: "1121", ItemID: 1121, LastMin: i64(48000), LastSeenDay: 2528}}
	info := &ScanInfo{Realm: ScanRealmAlliance, NewestDay: 2528, NewestDate: "2026-12-03"}
	sales := []GearSale{{House: 116, ItemID: 1121, UnitPrice: 79447}, {House: 116, ItemID: 1121, UnitPrice: 95598}, {House: 116, ItemID: 1121, UnitPrice: 120000}}
	// A 1g deposit (vendor price) on 116: 3 deposits over 24h, 3g, over half of 1g95s net.
	dear := lynx
	dear.Deposit = 10000
	if p, _, drop := evalGear(dear, to116, sales, scan, info, OwnSellThrough{}, 0); p != nil || !strings.Contains(drop.Reason, "3 deposits") {
		t.Errorf("deposits: %v %+v", p, drop)
	}
	// The method: epics always, rares and unknown quality from level 45 (item level 50 with no level).
	for _, c := range []struct {
		q         string
		req, ilvl int
		want      string
	}{
		{"EPIC", 36, 41, "highend"}, {"RARE", 45, 50, "highend"}, {"RARE", 44, 60, "gear"},
		{"", 52, 57, "highend"}, {"UNCOMMON", 60, 65, "gear"}, {"RARE", 0, 50, "highend"}, {"RARE", 0, 45, "gear"},
	} {
		g := lynx
		g.Quality, g.Req, g.Ilvl = c.q, c.req, c.ilvl
		if got := gearMethod(g); got != c.want {
			t.Errorf("%+v: %s", c, got)
		}
		if p, _, _ := evalGear(g, to116, sales, scan, info, OwnSellThrough{}, 0); p != nil && p.Method != c.want {
			t.Errorf("%+v: pick method %s", c, p.Method)
		}
	}
}

func TestSplitGear(t *testing.T) {
	r := &MethodReport{Method: "gear", Notes: []string{"n"}, Details: map[string]any{"1": 1, "2": 2},
		Picks:   []*Pick{{Method: "gear", Key: "1"}, {Method: "highend", Key: "2"}},
		Dropped: []Dropped{{Name: "a", WindowBuys: 1}, {Name: "b", WindowBuys: 5}, {Name: "c", WindowBuys: 3}}}
	rs := splitGear(r, []string{"gear", "highend", "gear"})
	g, h := rs["gear"], rs["highend"]
	if len(g.Picks) != 1 || g.Picks[0].Key != "1" || len(g.Details) != 1 || g.Method != "gear" {
		t.Errorf("gear: %+v", g)
	}
	if len(h.Picks) != 1 || h.Picks[0].Key != "2" || h.Details["2"] != 2 || h.Method != "highend" || len(h.Notes) != 1 {
		t.Errorf("highend: %+v", h)
	}
	if len(g.Dropped) != 2 || g.Dropped[0].Name != "c" || len(h.Dropped) != 1 || h.Dropped[0].Name != "b" {
		t.Errorf("drops: %+v / %+v", g.Dropped, h.Dropped)
	}
}

func TestGearRoute(t *testing.T) {
	for route, want := range map[string][2]int{"110->116": {110, 116}, "110->110": {110, 110}, "116->110": {116, 110}} {
		if b, s := gearRoute(route); b != want[0] || s != want[1] {
			t.Errorf("%s: %d→%d", route, b, s)
		}
	}
}

// A one-copy pick must still be on the collector's latest snapshot of the
// house it is bought on, at or under its buy limit.
func TestLiveDrop(t *testing.T) {
	lc := &LiveCopies{
		Price:    map[int]map[string]int64{HouseBlackwater: {"7409:12741": 5000, "3848": 2497}},
		Snapshot: map[int]string{HouseBlackwater: "2026-12-06T06:04:33Z", HouseAlliance: "2026-12-06T06:05:05Z"},
	}
	if why := liveDrop(lc, HouseBlackwater, "7409:12721", 9228); !strings.Contains(why, "not in the collector's latest snapshot of 116") {
		t.Errorf("sold Monkey boots: %q", why)
	}
	if why := liveDrop(lc, HouseBlackwater, "7409:12741", 4000); !strings.Contains(why, "over the buy limit") {
		t.Errorf("over the limit: %q", why)
	}
	if why := liveDrop(lc, HouseBlackwater, "3848", 4656); why != "" {
		t.Errorf("listed under the limit: %q", why)
	}
	if why := liveDrop(lc, HouseAlliance, "3848", 4656); !strings.Contains(why, "of 110") {
		t.Errorf("snapshot without the item: %q", why)
	}
	if liveDrop(nil, HouseAlliance, "3848", 1) != "" || liveDrop(&LiveCopies{}, HouseAlliance, "3848", 1) != "" {
		t.Error("no snapshot: unchecked")
	}
}

func TestTrainingNote(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "training.json")
	if got := trainingNote(p); got != "" {
		t.Errorf("missing file: %q", got)
	}
	os.WriteFile(p, []byte(`{
 "dnn-seed1": {"mode": "warm", "why": null, "start": "2026-12-09 17:00:00.123+00:00", "new_keys": 12, "epochs": 4},
 "dnn-seed2": {"mode": "warm", "why": null, "start": "2026-12-09 17:00:00+00:00", "new_keys": 12, "epochs": 5},
 "pricenet-seed1": {"mode": "fresh", "why": "the model code changed"}
}`), 0o644)
	want := "2 networks warm-started from 2026-12-09 17:00 UTC; trained fresh: pricenet-seed1 (the model code changed)"
	if got := trainingNote(p); got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}
