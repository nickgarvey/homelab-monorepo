package main

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestFlagRule(t *testing.T) {
	oneListing(t)
	base := func() FlagItem {
		return FlagItem{Key: "1", ItemID: 1, Name: "Thing", Units: 10, Listed: 10, UnitCost: 1000, Here: 116,
			VendorSell: 100, Market: map[int]MarketRow{}, Own: map[int]ItemHouse{}}
	}
	ladder := func(price, qty int64) []Level { return []Level{{price, qty}} }

	// Move (commodity): 116 sells 2 per 8h against our 10 at 15s, the front
	// of the queue (p 0.2; our record there, 1 sold in 4, is not used: a
	// commodity's chance is the market's). Net is against the 1s vendor
	// price, not the 10s cost (spent either way), and a commodity's
	// deposit there is the faction rate:
	// 10 × (0.2 × 1175 − 0.8 × 20) = 2190; 110 sells
	// 24 per 8h against 5 at the floor of 14s: p 0.95,
	// 10 × (0.95 × 1230 − 0.05 × 20) = 11675.
	it := base()
	it.ListPrice = 1500
	it.Drain, it.DrainDays = 600, 2
	it.Market[116] = MarketRow{Kind: "commodity", Floor: 1500, Ladder: ladder(1500, 12), Units: 40, Buys: 30, Hours: 120}
	it.Market[110] = MarketRow{Kind: "commodity", Floor: 1400, Ladder: ladder(1400, 5), Units: 50, Buys: 360, Hours: 120}
	it.Own[116] = ItemHouse{House: ref(116), Listings: 4, Net: 1275}
	it.OwnST = map[int]OwnSellThrough{116: {Listings: 4, Sold: 1, Expired: 3, Cancelled: 1}}
	f := flagItem(it, 8)
	if f == nil || strings.Join(f.Flags, ",") != "move" {
		t.Fatalf("move: %+v", f)
	}
	here, other := f.Outlook[0], f.Outlook[1]
	if here.House != 116 || here.PSource != "market" || here.Expected != 2190 || other.House != 110 || other.Expected != 11675 || other.PSell != 0.95 {
		t.Errorf("outlook %+v / %+v", here, other)
	}
	// The headline is the real drain (6s over 2 days), the opportunity apart.
	if f.GoldPerDay != 300 || f.GainIfMoved != 11675-2190 || !strings.Contains(f.Action, "move to 110") {
		t.Errorf("gold/day %d gain %d action %q", f.GoldPerDay, f.GainIfMoved, f.Action)
	}

	// Stop: both houses pay less after the cut than the 1s vendor price; no
	// deposits lost yet, so no drain.
	it = base()
	it.Market[116] = MarketRow{Kind: "commodity", Floor: 110, Ladder: ladder(110, 5), Buys: 120, Hours: 120}
	it.Market[110] = MarketRow{Kind: "commodity", Floor: 100, Ladder: ladder(100, 5), Buys: 120, Hours: 120}
	f = flagItem(it, 8)
	if f == nil || strings.Join(f.Flags, ",") != "stop" || f.GoldPerDay != 0 || !strings.Contains(f.Action, "vendor for 10s") {
		t.Fatalf("stop: %+v", f)
	}

	// Fine where it is: no flag.
	it = base()
	it.Market[116] = MarketRow{Kind: "commodity", Floor: 3000, Ladder: ladder(3000, 5), Buys: 300, Hours: 120}
	it.Market[110] = MarketRow{Kind: "commodity", Floor: 1200, Ladder: ladder(1200, 5), Buys: 300, Hours: 120}
	if f = flagItem(it, 8); f != nil {
		t.Errorf("no flag expected: %+v", f)
	}

	// Draining: fine now, but 2s of deposits lost against 50c net so far.
	it.Own[116] = ItemHouse{House: ref(116), Listings: 2, DepositsLost: 200, Net: 50, SellThrough: ref(0.5)}
	it.Drain, it.DrainDays = 200, 0.5 // under a day: counted as one
	f = flagItem(it, 8)
	if f == nil || strings.Join(f.Flags, ",") != "draining" || f.GoldPerDay != 200 {
		t.Fatalf("draining: %+v", f)
	}
	// Under DrainMin it is noise.
	it.Own[116] = ItemHouse{House: ref(116), Listings: 2, DepositsLost: 40, Net: 0}
	if f = flagItem(it, 8); f != nil {
		t.Errorf("tiny deposits flagged: %+v", f)
	}

	// Held, never posted: no move; stop only when both houses lose.
	it = base()
	it.Here, it.Listed = 0, 0
	it.Market[116] = MarketRow{Kind: "commodity", Floor: 1100, Ladder: ladder(1100, 5), Buys: 120, Hours: 120}
	it.Market[110] = MarketRow{Kind: "commodity", Floor: 3000, Ladder: ladder(3000, 5), Buys: 120, Hours: 120}
	if f = flagItem(it, 8); f != nil {
		t.Errorf("held item with a good house flagged: %+v", f)
	}
}

func TestFlagRuleAuctions(t *testing.T) {
	oneListing(t)
	// One piece of gear bought for 3g, listed on 116 at 8g 79s, own p 0.
	gear := func() FlagItem {
		return FlagItem{Key: "10331", ItemID: 10331, Name: "Scarlet Gauntlets", Units: 1, Listed: 1, UnitCost: 30000,
			Here: 116, ListPrice: 87900, VendorSell: 2000, Market: map[int]MarketRow{},
			Own:   map[int]ItemHouse{116: {House: ref(116), Listings: 3}},
			OwnST: map[int]OwnSellThrough{116: {Listings: 3, Expired: 1, Cancelled: 2}}}
	}
	// 110: two sales of the key only: not enough evidence, no move.
	it := gear()
	it.Market[110] = MarketRow{Kind: "auction", Floor: 61000, Ladder: []Level{{61000, 1}, {70000, 2}}, Buys: 2, Sales: 2, SaleMedian: 35000, Hours: 120}
	f := flagItem(it, 8)
	if f == nil || strings.Join(f.Flags, ",") != "stop" || f.Outlook[1].Known ||
		!strings.Contains(f.Outlook[1].Note, "not enough evidence on 110") || !strings.Contains(f.Action, "not enough evidence on 110") {
		t.Fatalf("thin evidence: %+v", f)
	}

	// 110: 30 sales over 120h, half at 3g 50s and half at 4g 50s, a median
	// of 4g: priced at the median, the 15 sales at or above it are 1 per 8h,
	// nothing at or below it, p = min(0.6, 1 / 1).
	it = gear()
	it.Market[110] = MarketRow{Kind: "auction", Floor: 61000, Ladder: []Level{{61000, 1}, {70000, 2}}, Buys: 30, Sales: 30, SaleMedian: 40000, Hours: 120,
		SalePrices: prices(15, 35000, 15, 45000)}
	f = flagItem(it, 8)
	o := f.Outlook[1]
	if !o.Known || o.Price != 40000 || o.PSell != 0.6 || o.NetUnit != 38000-2000 {
		t.Fatalf("110 outlook: %+v", o)
	}
	// 0.6 × 36000 − 0.4 × 400 = 21440 per listing: net is against the 20s
	// vendor price; the 3g paid is spent either way.
	if strings.Join(f.Flags, ",") != "move" || o.Expected != 21440 || f.GoldPerDay != 0 {
		t.Errorf("move: %+v", f)
	}
	// Copies at or below the price share the sales: 3 copies, all 30 sales
	// at or above 3g → 2 / 4 = 0.5.
	it.Market[110] = MarketRow{Kind: "auction", Floor: 30000, Ladder: []Level{{30000, 3}}, Buys: 30, Sales: 30, SaleMedian: 40000, Hours: 120,
		SalePrices: prices(15, 35000, 15, 45000)}
	if o := flagItem(it, 8).Outlook[1]; o.Price != 30000 || o.PSell != 0.5 {
		t.Errorf("copies: %+v", o)
	}
}

// Recipe: Superior Spellblasting Potion on 116, 2026-12-04: bought for
// 1g55s, listed at 8g99s99c (the only copy), six sales of 1g44s-4g20s, no
// own history. At 8g99s nothing sells and the listing expects a loss; at
// the median sale it pays. A high first price is the user's call (the
// step-down lowers it), so it is not a stop.
func TestFlagAuctionListedHigh(t *testing.T) {
	oneListing(t)
	it := FlagItem{Key: "250980", ItemID: 250980, Name: "Spellblasting", Units: 1, Listed: 1, UnitCost: 15500,
		Here: 116, ListPrice: 89999, VendorSell: 0,
		Market: map[int]MarketRow{
			116: {Kind: "auction", Floor: 89999, Ladder: []Level{{89999, 1}}, Sales: 6, Buys: 6, Hours: 168,
				SaleMedian: 22600, SalePrices: []int64{14400, 20000, 20100, 25000, 40100, 42000}},
			110: {Kind: "auction", Floor: 15500, Ladder: []Level{{15500, 6}}, Sales: 12, Buys: 12, Hours: 168,
				SaleMedian: 10400, SalePrices: prices(11, 10000, 1, 42000)},
		},
		Own: map[int]ItemHouse{}, OwnST: map[int]OwnSellThrough{}}
	if f := flagItem(it, 8); f != nil {
		t.Errorf("listed high but sells at the median: flagged %v (%s); outlook %+v", f.Flags, f.Action, f.Outlook)
	}
	// With the user's own history saying it doesn't sell on 116, 110's 1g 4s
	// median beats holding it, but by about 14s over the horizon (1 sale at
	// or above it in a week): under the 35s a move must gain, no flag.
	it.OwnST[116] = OwnSellThrough{Listings: 3, Expired: 3}
	if f := flagItem(it, 8); f != nil && strings.Contains(strings.Join(f.Flags, ","), "move") {
		t.Errorf("a move gaining under 35s: %+v", f)
	}
	// Where 110 sells it often at that price, the move pays: the 1g 55s paid
	// is spent either way.
	m := it.Market[110]
	m.SalePrices, m.Sales, m.Buys = prices(2, 10000, 10, 42000), 12, 12
	it.Market[110] = m
	if f := flagItem(it, 8); f == nil || strings.Join(f.Flags, ",") != "move" || !strings.Contains(f.Action, "move to 110") {
		t.Errorf("own history of 0 sold: want move, got %+v", f)
	}
	// Unless those expiries are the step-down at work: still stepping, the
	// own history at that house doesn't judge it yet.
	it.Stepping = true
	if f := flagItem(it, 8); f != nil {
		t.Errorf("stepping down: flagged %v (%s)", f.Flags, f.Action)
	}
}

func TestParsePosts(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	in := `{"section":"Posting","item_id":5,"key":"5","count":2,"deposit":200,"buyout":3000,"house":116,"duration_h":8,"time":999000}
{"section":"Failures","item_id":5,"key":"5","count":2,"house":116,"time":999500}
{"section":"Posting","item_id":5,"key":"5","count":1,"deposit":20,"buyout":2500,"house":110,"duration_h":8,"time":999600}
{"section":"Failures","item_id":5,"key":"5","count":1,"house":116,"time":100}
{"section":"Posting","item_id":6,"key":"6:123","count":1,"deposit":0,"buyout":0,"house":null,"duration_h":null,"time":5}
`
	ps, err := parsePosts(strings.NewReader(in), now)
	if err != nil {
		t.Fatal(err)
	}
	p := ps["5"]
	// 20c for one unit at 20% (110, 8h) → vendor 1s; newest post on 110 at
	// 25s; the expiry of the 2 units on 116 lost 2 × 1s; the old failure is
	// outside the window.
	if p == nil || p.vendorSell != 100 || p.lastHouse != 110 || p.lastUnit != 2500 || p.drain[116] != 200 || p.firstPost[116] != 999000 {
		t.Errorf("posts[5] = %+v", p)
	}
	if ps["6:123"] == nil {
		t.Error("suffixed key missing")
	}
}

// prices is n1 sales at p1 then n2 at p2.
func prices(n1 int, p1 int64, n2 int, p2 int64) []int64 {
	var out []int64
	for i := 0; i < n1; i++ {
		out = append(out, p1)
	}
	for i := 0; i < n2; i++ {
		out = append(out, p2)
	}
	return out
}

// Formula: Enchant Gloves - Mining on 116, 2026-12-04: 25 sales of the key
// in a week at 75s to 2g 99c, the user's copy listed at 3g 14s 80c. Counting
// every sale gave 25 / 168h x 8h = 1.2 per listing and p at the 60% cap;
// no buyer paid 3g 14s 80c, so p is 0.
func TestAuctionPAtOurPrice(t *testing.T) {
	ps := []int64{7500, 7588, 7588, 7588, 7588, 7588, 7588, 7588, 7588, 7758, 7758, 7945, 8858, 8858, 8858, 8858,
		9900, 9900, 9900, 10000, 10000, 10000, 10000, 29890, 29890}
	it := FlagItem{Key: "11150", ItemID: 11150, Name: "Formula: Enchant Gloves - Mining", Units: 1, Listed: 1, UnitCost: 745,
		Here: 116, ListPrice: 31480, VendorSell: 250, Own: map[int]ItemHouse{}, OwnST: map[int]OwnSellThrough{},
		Market: map[int]MarketRow{116: {Kind: "auction", Floor: 31490, Ladder: []Level{{31490, 1}, {31500, 1}, {39890, 1}},
			Buys: 25, Sales: 25, SaleMedian: 8858, Hours: 168, SalePrices: ps}}}
	if o := outlook(it, 116, 8); !o.Known || o.PSell != 0 || o.Price != 31480 {
		t.Errorf("at 3g 14s 80c: %+v", o)
	}
	// Judged from the other house, it is priced at the median, 88s 58c: the
	// 13 sales at or above it are 0.62 per 8h with no copy at or below it,
	// so p is at the 60% cap.
	it.Here, it.ListPrice = 110, 0
	if o := outlook(it, 116, 8); o.Price != 8858 || o.PSell != 0.6 {
		t.Errorf("at the median: %+v", o)
	}
}

// Pattern: Bottomless Reagent Bag, 2026-12-04: bought for 1g 10s, no sales
// on 116 at 8g 60s, 110's sales at 2g. Merchants won't buy recipes, so
// holding gets nothing: listing on 110 below cost still beats it.
func TestFlagUnvendorable(t *testing.T) {
	oneListing(t)
	it := FlagItem{Key: "254140", ItemID: 254140, Name: "Pattern: Bottomless Reagent Bag", Units: 1, Listed: 0, UnitCost: 10990,
		Here: 116, VendorSell: 7500, Unvendorable: true,
		Market: map[int]MarketRow{
			116: {Kind: "auction", Floor: 86000, Ladder: []Level{{86000, 1}}, Sales: 3, Buys: 3, Hours: 120, SaleMedian: 86000, SalePrices: []int64{86000, 86000, 86000}},
			110: {Kind: "auction", Floor: 20000, Ladder: []Level{{20000, 1}}, Sales: 10, Buys: 10, Hours: 120, SaleMedian: 20000, SalePrices: prices(10, 20000, 0, 0)},
		},
		Own: map[int]ItemHouse{}, OwnST: map[int]OwnSellThrough{116: {Listings: 3, Expired: 3}}}
	f := flagItem(it, 8)
	if f == nil || !hasName(f.Flags, "move") || strings.Contains(f.Action, "vendor") {
		t.Fatalf("unvendorable recipe: %+v", f)
	}
	// When no house pays, the stop says hold, never vendor.
	it.Market[110] = MarketRow{Kind: "auction", Sales: 10, Buys: 10, Hours: 120, SaleMedian: 1, SalePrices: prices(10, 1, 0, 0), Floor: 1, Ladder: []Level{{1, 50}}}
	if f := flagItem(it, 8); f == nil || !hasName(f.Flags, "stop") || !strings.Contains(f.Action, "hold (merchants won't buy it)") || strings.Contains(f.Action, "vendor for") {
		t.Errorf("unvendorable stop: %+v", f)
	}
	if a := adviseItem(it, flagItem(it, 8), nil, nil, nil, 8); a == nil || a.Vendor != 0 {
		t.Errorf("advice vendor price: %+v", a)
	}
}

// A cheap-deposit item that sells fine by the numbers is still flagged once
// it has been posted 3 days without a sale.
func TestFlagStale(t *testing.T) {
	oneListing(t)
	it := FlagItem{Key: "1", ItemID: 1, Name: "Thing", Units: 10, Listed: 10, Here: 116, VendorSell: 1,
		Market: map[int]MarketRow{116: {Kind: "commodity", Floor: 3000, Ladder: []Level{{3000, 5}}, Buys: 300, Hours: 120}},
		Own:    map[int]ItemHouse{}}
	it.UnsoldDays = 2.9
	if f := flagItem(it, 8); f != nil {
		t.Errorf("under 3 days: %+v", f)
	}
	it.UnsoldDays = 3.2
	if f := flagItem(it, 8); f == nil || strings.Join(f.Flags, ",") != "stale" || !strings.Contains(f.Action, "3.2 days without a sale") {
		t.Errorf("stale: %+v", f)
	}
}

// oneListing judges with a horizon of one listing, so a test checks the
// per-listing arithmetic alone.
func oneListing(t *testing.T) {
	old := HorizonH
	HorizonH = 0
	t.Cleanup(func() { HorizonH = old })
}

// Wicked Smoothie, 2026-12-04: 10 bought on 110 at 15s 75c and listed on 116
// at 31s 25c, under the 35s 25c floor; 110 has 589 at 15s 50c. Nothing on
// 116 is ahead of a listing under the floor, and over the 24h horizon (12
// listings of 2h) 116's double price wins: no move back to 110 at cost.
func TestFlagSmoothieHorizon(t *testing.T) {
	it := FlagItem{Key: "249876", ItemID: 249876, Name: "Wicked Smoothie", Units: 10, Listed: 10, UnitCost: 1575,
		Here: 116, ListPrice: 3125, VendorSell: 1,
		Market: map[int]MarketRow{
			116: {Kind: "commodity", Floor: 3525, Ladder: []Level{{3525, 200}, {3600, 305}}, Units: 505, Buys: 100, Hours: 168},
			110: {Kind: "commodity", Floor: 1550, Ladder: []Level{{1550, 589}}, Units: 589, Buys: 3000, Hours: 168},
		},
		Own: map[int]ItemHouse{}, OwnST: map[int]OwnSellThrough{}}
	o := outlook(it, 116, 2)
	// 100 buys over 168h is 1.19 per 2h, none ahead: p = 1.19 / 10.
	if o.PSell != 0.12 || o.Listings != 12 || o.PSellHorizon != 0.78 {
		t.Errorf("116 outlook: %+v", o)
	}
	if f := flagItem(it, 2); f != nil && hasName(f.Flags, "move") {
		t.Errorf("moved back to 110 at cost: %s; outlook %+v", f.Action, f.Outlook)
	}
	// Expected is over the 12 listings: 10 × (0.78 × net − Σ(0.88^k) × 1c).
	pSold, fails := horizonOutcome(0.12, 12)
	if want := int64(math.Round(10 * (pSold*float64(o.NetUnit) - fails*1))); o.Expected != want {
		t.Errorf("expected %d, want %d", o.Expected, want)
	}
}

// Plans: Thorium Bracers on 110, 2026-12-04: a week of sales from 50s to
// 2g, the last two days at 1g 50s-2g, 40 copies from 1g 47s 80c. The week's
// median (99s) would undercut the cheapest copy by half; the recent sales
// say what sells now.
func TestFlagRecentSales(t *testing.T) {
	oneListing(t)
	m := MarketRow{Kind: "auction", Floor: 14780, Ladder: []Level{{14780, 40}}, Units: 40, Sales: 9, Buys: 9, Hours: 168,
		SaleMedian: 9900, SalePrices: []int64{5000, 5600, 6300, 9900, 9900, 10000, 15000, 15100, 19600},
		RecentPrices: []int64{15000, 15100, 19600}}
	it := FlagItem{Key: "12684", ItemID: 12684, Name: "Plans: Thorium Bracers", Units: 1, Here: 116, VendorSell: 3000, Unvendorable: true,
		Market: map[int]MarketRow{110: m}, Own: map[int]ItemHouse{}, OwnST: map[int]OwnSellThrough{}}
	if o := outlook(it, 110, 2); o.Price != 14780 {
		t.Errorf("priced at %d, want the 1g 47s 80c floor (recent median 1g 51s is above it)", o.Price)
	}
	if got := expectedSale(m, 0); got != 15100 {
		t.Errorf("expected sale %d, want the recent median 1g 51s", got)
	}
	// With no recent list, the week's sales stand.
	m.RecentPrices = nil
	if got := expectedSale(m, 0); got != 9900 {
		t.Errorf("week's expected sale %d", got)
	}
}

// Plans: Thorium Bracers, last posted on 116 at 7g 99s and now held: 116
// sells it at 4g-5g, so it is priced there at the recent median, not at
// the 7g 99s ask the house shows.
func TestFlagUnlistedPricedAtSales(t *testing.T) {
	oneListing(t)
	m := MarketRow{Kind: "auction", Floor: 79890, Ladder: []Level{{79890, 4}}, Units: 4, Sales: 16, Buys: 16, Hours: 168,
		SaleMedian: 45000, SalePrices: []int64{40000, 40000, 45000, 45000, 50000, 50000},
		RecentPrices: []int64{40000, 45000, 45000, 50000}}
	it := FlagItem{Key: "12684", ItemID: 12684, Name: "Plans: Thorium Bracers", Units: 1, Here: 116, VendorSell: 3000, Unvendorable: true,
		Market: map[int]MarketRow{116: m}, Own: map[int]ItemHouse{}, OwnST: map[int]OwnSellThrough{}}
	if o := outlook(it, 116, 2); o.Price != 45000 {
		t.Errorf("held, priced at %d on 116; want the recent median 4g 50s", o.Price)
	}
	// Listed there, our own price stands.
	it.Listed, it.ListPrice = 1, 79900
	if o := outlook(it, 116, 2); o.Price != 79900 {
		t.Errorf("listed, priced at %d", o.Price)
	}
}

// Herb Pouch on 116, 2026-12-06: the user had sold 3 of 3 there and the
// house had no copy listed after the last one sold. Our own sell-through
// sets p, but the price comes from the house's recent sales (95s 88c),
// not from the empty floor, which read as "no price" and flagged a move
// to 110 at 11s 53c.
func TestFlagOwnRecordEmptyHouse(t *testing.T) {
	oneListing(t)
	m := MarketRow{Kind: "auction", Floor: 0, Sales: 22, Buys: 22, Hours: 166,
		SaleMedian: 8772, SalePrices: []int64{5089, 5091, 9045, 9588, 9588, 10000},
		RecentPrices: []int64{5091, 9045, 9588, 9588, 9588, 10000, 10000, 10000}}
	it := FlagItem{Key: "22250", ItemID: 22250, Name: "Herb Pouch", Units: 1, Here: 116, VendorSell: 625,
		Market: map[int]MarketRow{116: m}, Own: map[int]ItemHouse{},
		OwnST: map[int]OwnSellThrough{116: {Listings: 4, Sold: 3, Cancelled: 1}}}
	o := outlook(it, 116, 8)
	if !o.Known || o.Price != 9588 || o.PSource != "own" || o.PSell != 1 {
		t.Errorf("outlook %+v; want priced at the recent median 95s 88c with own p 100%%", o)
	}
	// Too few sales and nothing listed: not enough evidence, not a price of 0.
	m.Sales, m.SalePrices, m.RecentPrices = 2, []int64{9588, 10000}, nil
	it.Market[116] = m
	if o := outlook(it, 116, 8); o.Known || !strings.Contains(o.Note, "not enough evidence") {
		t.Errorf("thin history: %+v", o)
	}
}

// Mithril Tube, 2026-12-07: 7 listed on 116 at 45s 34c, where it sold
// well. 110's floor had been 17-20s all week; at 10:00 UTC a
// buyout put it at 1g 9s, and by 14:00 it was 65s 66c. Priced at that, 110
// looked better and the flags said to move. Priced at its earlier daily
// floor, 18s, it doesn't.
func TestFlagOtherHouseReset(t *testing.T) {
	oneListing(t)
	it := FlagItem{Key: "10559", ItemID: 10559, Name: "Mithril Tube", Units: 7, Listed: 7, UnitCost: 2005, Here: 116, ListPrice: 4534,
		VendorSell: 750, Market: map[int]MarketRow{}, Own: map[int]ItemHouse{},
		OwnST: map[int]OwnSellThrough{116: {Listings: 3, Sold: 4, Expired: 0}}}
	it.Market[116] = MarketRow{Kind: "commodity", Floor: 4534, Ladder: []Level{{4534, 7}}, Units: 20, Buys: 200, Hours: 168}
	it.Market[110] = MarketRow{Kind: "commodity", Floor: 6566, Ladder: []Level{{6566, 3}}, Units: 3, Buys: 200, Hours: 168,
		PriorFloor: 1800, PriorDays: 5}
	f := flagItem(it, 8)
	if f != nil && hasName(f.Flags, "move") {
		t.Fatalf("reset on 110 read as a move: %+v", f)
	}
	if f != nil {
		for _, o := range f.Outlook {
			if o.House == 110 && (o.Price != 1800 || !strings.Contains(o.Note, "earlier daily floor")) {
				t.Errorf("110 priced at %d (%s), want the earlier 18s", o.Price, o.Note)
			}
		}
	}
	// Without the earlier floors it is the move the flags gave.
	it.Market[110] = MarketRow{Kind: "commodity", Floor: 6566, Ladder: []Level{{6566, 3}}, Units: 3, Buys: 200, Hours: 168}
	if f := flagItem(it, 8); f == nil || !hasName(f.Flags, "move") {
		t.Errorf("no earlier floor: want the move, got %+v", f)
	}
	// A floor within 1.35x of the earlier one stands.
	it.Market[110] = MarketRow{Kind: "commodity", Floor: 2400, Ladder: []Level{{2400, 3}}, Units: 3, Buys: 200, Hours: 168,
		PriorFloor: 1800, PriorDays: 5}
	if f := flagItem(it, 8); f != nil {
		for _, o := range f.Outlook {
			if o.House == 110 && (o.Price != 2400 || o.Note != "") {
				t.Errorf("settled floor repriced: %+v", o)
			}
		}
	}
}

// A held stack that sells at least half the time is listed however little
// a post expects. One that sells less often is stopped when a post expects
// under MinLowPPostValue; one already listed is not.
func TestFlagLowPostValue(t *testing.T) {
	oneListing(t)
	mk := func(units, listed, buys int64) FlagItem {
		return FlagItem{Key: "4", ItemID: 4, Name: "Cheap Stew", Units: units, Listed: listed, Here: 116, VendorSell: 10,
			Market: map[int]MarketRow{116: {Kind: "commodity", Floor: 500, Ladder: []Level{{500, 1}}, Buys: buys, Hours: 120}},
			Own:    map[int]ItemHouse{}}
	}
	// 3 units at 5s, p 0.95: 3 × (0.95 × 415 − 0.05 × 1) ≈ 11s 83c a post.
	if f := flagItem(mk(3, 0, 600), 8); f != nil {
		t.Errorf("3 held, p 0.95: want no flag: %+v", f)
	}
	// 17 units, about one bought per 8h: p 0.06 a unit, but a post sells
	// some with 1 − 0.94^17 ≈ 0.64, so it is listed (Crocolisk Steak,
	// 2026-12-07).
	if f := flagItem(mk(17, 0, 15), 8); f != nil && hasName(f.Flags, "stop") {
		t.Errorf("17 held, p 0.06 a unit: want no stop: %+v", f)
	}
	// 3 units at p 0.13 a unit: a post sells some with 0.35.
	f := flagItem(mk(3, 0, 6), 8)
	if f == nil || strings.Join(f.Flags, ",") != "stop" || !strings.Contains(f.Action, "under the 50s over 24h a post selling less than half the time must") || !strings.Contains(f.Action, "vendor for") {
		t.Fatalf("3 held, low p: %+v", f)
	}
	if f := flagItem(mk(3, 3, 6), 8); f != nil && hasName(f.Flags, "stop") {
		t.Errorf("all listed: no post to judge, want no stop: %+v", f)
	}
}

// A commodity sold out on its house is priced 30% over its earlier daily
// floor there, not left unknown: Lesser Arcane Elixir bought for 116 on
// 2026-12-07 was told to move to 110 while 116 had none listed.
func TestFlagSoldOutHouse(t *testing.T) {
	oneListing(t)
	it := FlagItem{Key: "250342", ItemID: 250342, Name: "Lesser Arcane Elixir", Units: 10, UnitCost: 1989, Here: 116, VendorSell: 100,
		Market: map[int]MarketRow{
			116: {Kind: "commodity", Buys: 120, Hours: 168, PriorFloor: 2999, PriorDays: 5},
			110: {Kind: "commodity", Floor: 2085, Ladder: []Level{{2085, 20}}, Units: 20, Buys: 200, Hours: 168},
		},
		Own: map[int]ItemHouse{}, OwnST: map[int]OwnSellThrough{116: {Listings: 4, Sold: 13}}}
	f := flagItem(it, 8)
	if f != nil && hasName(f.Flags, "move") {
		t.Fatalf("sold out on 116 read as a move to 110: %+v", f)
	}
	o := outlook(it, 116, 8)
	if !o.Known || o.Price != 3899 || !strings.Contains(o.Note, "none listed on 116") {
		t.Errorf("116 outlook %+v: want 30%% over the earlier 29s 99c, 38s 99c", o)
	}
	if a := adviseItem(it, f, nil, nil, nil, 8); a == nil || a.House != 116 || a.Price != 3899 {
		t.Errorf("advice %+v: want list on 116 at 38s 99c", a)
	}
	// With no earlier floor either, it stays unknown.
	m := it.Market[116]
	m.PriorFloor, m.PriorDays = 0, 0
	it.Market[116] = m
	if o := outlook(it, 116, 8); o.Known {
		t.Errorf("no floor at all: want unknown, got %+v", o)
	}
}

// The low-chance bar is over a day of relisting, not one listing: Viridian
// Band of the Monkey on 2026-12-07, one copy at 2g on 110 (p 0.14, net
// 1g 79s 38c, deposit 2s 12c), expects 23s a listing but about 60s over
// three 8h listings, so it is listed; at 24h listings it gets one try.
func TestPostRuleOverADay(t *testing.T) {
	day := dayValue(0.14, 1, 17938, 212, 8)
	if day < MinLowPPostValue || postShortfall(postChance(0.14, 1), day) != "" {
		t.Errorf("8h listings: a day expects %s, want listed", money(day))
	}
	day = dayValue(0.14, 1, 17938, 212, 24)
	if postShortfall(0.14, day) == "" {
		t.Errorf("one 24h listing: expects %s, want a stop", money(day))
	}
}

// Blueprint: Anvil on 116, 2026-12-08: sold by us at 2g 25s 43c, which the
// market's rule didn't count. Our sale joins the market's; one at the same
// price as a market sale is taken to be that one.
func TestWithOwnSales(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	m := MarketRow{Kind: "auction", Sales: 2, Buys: 2, Hours: 168, SalePrices: []int64{9000, 20000}, RecentPrices: []int64{20000}, SaleMedian: 14500}
	r := withOwnSales(m, []ownSale{{unit: 22543, t: now.Unix() - 3600}, {unit: 20000, t: now.Unix() - 7200}, {unit: 30000, t: now.Unix() - 4*86400}}, now)
	if r.Sales != 4 || r.Buys != 4 || len(r.SalePrices) != 4 || r.SalePrices[3] != 30000 || r.SalePrices[2] != 22543 {
		t.Errorf("sales: %+v", r)
	}
	if len(r.RecentPrices) != 2 || r.RecentPrices[1] != 22543 {
		t.Errorf("recent: %v", r.RecentPrices)
	}
	if r.SaleMedian != 21271 {
		t.Errorf("median %d", r.SaleMedian)
	}
	// Commodities and keys with no market hours are left alone.
	if c := withOwnSales(MarketRow{Kind: "commodity", Hours: 10}, []ownSale{{unit: 5, t: now.Unix()}}, now); c.Sales != 0 {
		t.Errorf("commodity: %+v", c)
	}
	if c := withOwnSales(MarketRow{Kind: "auction"}, []ownSale{{unit: 5, t: now.Unix()}}, now); c.Sales != 0 {
		t.Errorf("no hours: %+v", c)
	}
}

// Plans: Mithril Spurs on 116, 2026-12-08: listed at 4g 88s 50c over its
// sales (one of ours at 3g 99s), expecting a little there; 110's median
// 1g 98s. Judged at what sells on 116, as 110 is, it stays.
func TestFlagAuctionJudgedAtWhatSells(t *testing.T) {
	oneListing(t)
	it := FlagItem{Key: "7989", ItemID: 7989, Name: "Spurs", Units: 1, Listed: 1, UnitCost: 25000,
		Here: 116, ListPrice: 48850, VendorSell: 2500,
		Market: map[int]MarketRow{
			116: {Kind: "auction", Floor: 48848, Ladder: []Level{{48848, 4}, {48850, 1}}, Sales: 8, Buys: 8, Hours: 168,
				SaleMedian: 39900, SalePrices: []int64{35000, 38000, 39900, 39900, 40000, 42000, 49000, 50000},
				RecentPrices: []int64{38000, 39900, 40000}},
			110: {Kind: "auction", Floor: 22000, Ladder: []Level{{22000, 3}}, Sales: 12, Buys: 12, Hours: 168,
				SaleMedian: 19799, SalePrices: prices(6, 19000, 6, 21000), RecentPrices: []int64{19500, 19799, 20000}},
		},
		Own: map[int]ItemHouse{}, OwnST: map[int]OwnSellThrough{}}
	f := flagItem(it, 8)
	if f != nil && strings.Contains(strings.Join(f.Flags, ","), "move") {
		t.Errorf("judged at its listing only: %v (%s); outlook %+v", f.Flags, f.Action, f.Outlook)
	}
}

// A bargain copy held on 110 (Sage's Pants of the Eagle, 2026-12-09): the
// key's market gives a thin p, and the post rule stopped it; the bargain
// method's own copies on 110 sold 87 of 110, which judges it instead.
func TestFlagGearMethodSellThrough(t *testing.T) {
	it := FlagItem{Key: "6616:12718", ItemID: 6616, Name: "Sage's Pants of the Eagle", Units: 1, UnitCost: 2400,
		VendorSell: 2203, Market: map[int]MarketRow{}, Own: map[int]ItemHouse{}, OwnST: map[int]OwnSellThrough{}}
	it.Market[110] = MarketRow{Kind: "auction", Floor: 6999, Ladder: []Level{{6999, 1}, {8000, 3}}, Buys: 4, Sales: 4,
		SaleMedian: 6999, Hours: 168, SalePrices: []int64{6000, 6999, 7500, 8000}}
	o := outlook(it, HouseAlliance, 8)
	if o.PSource != "market" || o.PSell >= SurePostP {
		t.Fatalf("without the method's record: %+v", o)
	}
	it.Method = "bargain"
	it.MethodST = map[int]OwnSellThrough{110: {Listings: 122, Sold: 87, Expired: 23, Cancelled: 12}}
	o = outlook(it, HouseAlliance, 8)
	if o.PSource != "own (bargain)" || o.PSell != round2(87.0/110) {
		t.Fatalf("with the method's record: %+v", o)
	}
	if f := flagItem(it, 8); f != nil && hasFlag(f, "stop") {
		t.Errorf("stopped on the method's record: %+v", f)
	}
	// the key's own record, once it counts, comes first
	it.OwnST[110] = OwnSellThrough{Listings: 3, Sold: 0, Expired: 3}
	if o := outlook(it, HouseAlliance, 8); o.PSource != "own" || o.PSell != 0 {
		t.Errorf("key's own record: %+v", o)
	}
}

func TestMethodSellThrough(t *testing.T) {
	now := testNow
	recent := now.Add(-time.Hour).UTC().Format(time.RFC3339)
	old := now.Add(-8 * 24 * time.Hour).UTC().Format(time.RFC3339)
	lots := []Lot{
		{Method: "bargain", Houses: []int{110}, Listings: 2, Sold: 1, Expired: 1, LastEventUTC: recent},
		{Method: "bargain", Houses: []int{110}, Listings: 1, Sold: 1, LastEventUTC: recent},
		{Method: "bargain", Houses: []int{110, 116}, Listings: 3, Expired: 3, LastEventUTC: recent}, // moved: left out
		{Method: "bargain", Houses: []int{110}, Listings: 4, Expired: 4, LastEventUTC: old},         // over the lookback
		{Method: "carry", Houses: []int{116}, Listings: 5, Sold: 5, LastEventUTC: recent},           // not gear
		{Method: "gear", Houses: []int{116}, Listings: 1, Expired: 1, LastEventUTC: recent},
	}
	got := methodSellThrough(lots, now)
	if s := got["bargain"][110]; s.Listings != 3 || s.Sold != 2 || s.Expired != 1 {
		t.Errorf("bargain 110: %+v", s)
	}
	if s := got["gear"][116]; s.Listings != 1 || s.Expired != 1 {
		t.Errorf("gear 116: %+v", s)
	}
	if _, ok := got["carry"]; ok {
		t.Errorf("carry counted: %+v", got)
	}
}

// The method's record of the other house doesn't judge a listed item there.
func TestFlagGearMethodOnlyHere(t *testing.T) {
	it := FlagItem{Key: "13084", ItemID: 13084, Name: "Kaleidoscope Chain", Units: 1, Listed: 1, UnitCost: 65000, Here: 110,
		ListPrice: 73999, VendorSell: 1500, Market: map[int]MarketRow{}, Own: map[int]ItemHouse{}, OwnST: map[int]OwnSellThrough{},
		Method: "gear", MethodST: map[int]OwnSellThrough{110: {Listings: 50, Sold: 30, Expired: 14}, 116: {Listings: 50, Sold: 40, Expired: 10}}}
	it.Market[116] = MarketRow{Kind: "auction", Floor: 94899, Ladder: []Level{{94899, 1}}, Buys: 3, Sales: 3, SaleMedian: 94899, Hours: 168,
		SalePrices: []int64{90000, 94899, 99000}}
	if o := outlook(it, HouseBlackwater, 8); o.PSource != "market" {
		t.Errorf("116 judged on the method's record: %+v", o)
	}
	it.Here, it.Listed, it.ListPrice = 0, 0, 0
	if o := outlook(it, HouseBlackwater, 8); o.PSource != "own (gear)" {
		t.Errorf("unlisted: %+v", o)
	}
}

// Greater Nether Essence on 116, 2026-12-11: 2 listed at 2g 70s 93c with
// units under them, so the fit gave 3% there, and the flags said to move them
// to 110's 1g 82s 11c floor, their cost, while the plan bought more for 116
// at its 2g 40s floor. Judged at the floor on 116, as 110 is, they stay.
func TestFlagCommodityJudgedAtFloor(t *testing.T) {
	it := FlagItem{Key: "11175", ItemID: 11175, Name: "Greater Nether Essence", Units: 2, Listed: 2, UnitCost: 17300,
		Here: 116, ListPrice: 27093, VendorSell: 1,
		Market: map[int]MarketRow{
			116: {Kind: "commodity", Floor: 24000, Ladder: []Level{{24000, 2}, {25500, 30}, {26900, 40}, {27093, 2}}, Units: 74, Buys: 112, Hours: 168},
			110: {Kind: "commodity", Floor: 18211, Ladder: []Level{{18211, 3}}, Units: 3, Buys: 84, Hours: 168},
		},
		Own: map[int]ItemHouse{}, OwnST: map[int]OwnSellThrough{},
		Fits: map[int]MarketFit{116: {OK: true, A: 0.50, B: 0.171}}}
	f := flagItem(it, 8)
	if f != nil && strings.Contains(strings.Join(f.Flags, ","), "move") {
		t.Errorf("judged at its listing only: %v (%s); outlook %+v", f.Flags, f.Action, f.Outlook)
	}
	// A commodity's own record doesn't judge it, poor or not (Arcane
	// Crystal, 0 of 8 sold on 116, 2026-12-11): the market's chance does.
	st := it
	st.OwnST = map[int]OwnSellThrough{116: {Listings: 2, Expired: 8}}
	if o := outlook(st, 116, 8); o.PSource == "own" {
		t.Errorf("a commodity judged on its own record: %+v", o)
	}
	// Judged at its listing alone it moves: the case this guards.
	if o := outlook(it, 116, 8); o.Price != 27093 || o.PSell > 0.1 {
		t.Errorf("listing outlook %+v", o)
	}
}

// A sold auction's buyout is the whole sale's, and its units are gone though
// the ledger counts them listed until the seller's invoice comes: on
// 2026-12-12, 11 Mithril Tube listed at 69s 85c on 116 sold (6 and 5), and
// flags priced them at 3g 49s 25c a unit, the 5's total.
func TestFlagItemsSoldAuctions(t *testing.T) {
	ip := func(v int) *int { return &v }
	sp := func(v string) *string { return &v }
	cp := func(v int64) *int64 { return &v }
	lot := func(key string, listed int64) Lot {
		return Lot{Item: key, ItemID: ip(10559), Key: sp(key), Method: "carry", Units: listed, Listed: listed,
			UnitCost: 1800, Houses: []int{HouseBlackwater}}
	}
	auction := func(key string, n int, buyout int64, status string) Holding {
		return Holding{Character: BankAlt, Location: "auction", House: ip(HouseBlackwater), ItemID: ip(10559),
			Key: sp(key), Count: ip(n), UnitBuyout: cp(buyout), Status: sp(status)}
	}
	ledger := &Ledger{Lots: []Lot{lot("10559", 11), lot("10560", 4)}}
	hs := []Holding{
		auction("10559", 6, 41910, "sold"), auction("10559", 5, 34925, "sold"),
		auction("10560", 3, 900, "active"), auction("10560", 1, 2700, "sold"),
	}
	items, _ := flagItems(ledger, hs, Market{}, nil, nil, time.Unix(1800000000, 0))
	if len(items) != 1 || items[0].Key != "10560" {
		t.Fatalf("items = %+v, want only 10560: 10559 sold out", items)
	}
	if it := items[0]; it.Units != 3 || it.Listed != 3 || it.ListPrice != 900 {
		t.Errorf("10560: units %d, listed %d, price %d; want 3, 3, 900 (the sold one's total left out)", it.Units, it.Listed, it.ListPrice)
	}
}
