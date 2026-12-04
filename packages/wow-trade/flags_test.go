package main

import (
	"strings"
	"testing"
	"time"
)

func TestFlagRule(t *testing.T) {
	base := func() FlagItem {
		return FlagItem{Key: "1", ItemID: 1, Name: "Thing", Units: 10, Listed: 10, UnitCost: 1000, Here: 116,
			VendorSell: 100, Market: map[int]MarketRow{}, Own: map[int]ItemHouse{}}
	}
	ladder := func(price, qty int64) []Level { return []Level{{price, qty}} }

	// Move (commodity): our 116 listing at 15s has sold 1 in 4 listings (own
	// p 0.25): 10 × (0.25 × 275 − 0.75 × 100) = −62.5 → −63; 110 sells 24 per
	// 8h against 5 at the floor of 14s: p 0.95, 10 × (0.95 × 330 − 0.05 × 20) = 3125.
	it := base()
	it.ListPrice = 1500
	it.Drain, it.DrainDays = 600, 2
	it.Market[116] = MarketRow{Kind: "commodity", Floor: 1500, Ladder: ladder(1500, 12), Units: 40, Buys: 30, Hours: 120}
	it.Market[110] = MarketRow{Kind: "commodity", Floor: 1400, Ladder: ladder(1400, 5), Units: 50, Buys: 360, Hours: 120}
	it.Own[116] = ItemHouse{House: ref(116), Listings: 4, Net: 1275}
	it.OwnST = map[int]OwnSellThrough{116: {Listings: 4, Sold: 1, Expired: 2, Cancelled: 1}}
	f := flagItem(it, 8)
	if f == nil || strings.Join(f.Flags, ",") != "move" {
		t.Fatalf("move: %+v", f)
	}
	here, other := f.Outlook[0], f.Outlook[1]
	if here.House != 116 || here.PSource != "own" || here.Expected != -63 || other.House != 110 || other.Expected != 3125 || other.PSell != 0.95 {
		t.Errorf("outlook %+v / %+v", here, other)
	}
	// The headline is the real drain (6s over 2 days), the opportunity apart.
	if f.GoldPerDay != 300 || f.GainIfMoved != 3125+63 || !strings.Contains(f.Action, "move to 110") {
		t.Errorf("gold/day %d gain %d action %q", f.GoldPerDay, f.GainIfMoved, f.Action)
	}

	// Stop: both houses under cost; no deposits lost yet, so no drain.
	it = base()
	it.Market[116] = MarketRow{Kind: "commodity", Floor: 1100, Ladder: ladder(1100, 5), Buys: 120, Hours: 120}
	it.Market[110] = MarketRow{Kind: "commodity", Floor: 900, Ladder: ladder(900, 5), Buys: 120, Hours: 120}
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

	// 110: 30 sales over 120h = 2 per 8h, at a median 4g: priced at the
	// median, nothing at or below it, p = min(0.6, 2 / 1).
	it = gear()
	it.Market[110] = MarketRow{Kind: "auction", Floor: 61000, Ladder: []Level{{61000, 1}, {70000, 2}}, Buys: 30, Sales: 30, SaleMedian: 40000, Hours: 120}
	f = flagItem(it, 8)
	o := f.Outlook[1]
	if !o.Known || o.Price != 40000 || o.PSell != 0.6 || o.NetUnit != 38000-30000 {
		t.Fatalf("110 outlook: %+v", o)
	}
	// 0.6 × 8000 − 0.4 × 400 = 4640 per listing.
	if strings.Join(f.Flags, ",") != "move" || o.Expected != 4640 || f.GoldPerDay != 0 {
		t.Errorf("move: %+v", f)
	}
	// Copies at or below the price share the sales: 3 copies → 2 / 4 = 0.5.
	it.Market[110] = MarketRow{Kind: "auction", Floor: 30000, Ladder: []Level{{30000, 3}}, Buys: 30, Sales: 30, SaleMedian: 40000, Hours: 120}
	if o := flagItem(it, 8).Outlook[1]; o.Price != 30000 || o.PSell != 0.5 {
		t.Errorf("copies: %+v", o)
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
