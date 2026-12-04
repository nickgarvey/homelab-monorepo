package main

import (
	"strings"
	"testing"
	"time"
)

func TestFlagRule(t *testing.T) {
	now := time.Date(2026, 12, 4, 6, 0, 0, 0, time.UTC)
	base := func() FlagItem {
		return FlagItem{Key: "1", ItemID: 1, Name: "Thing", Units: 10, Listed: 10, UnitCost: 1000, Here: 116,
			VendorSell: 100, First: now.Add(-48 * time.Hour), Market: map[int]MarketRow{}, Own: map[int]ItemHouse{}}
	}

	// Move: our 116 listing at 15s has sold 1 in 4 listings (own p 0.25):
	// 10 × (0.25 × 275 − 0.75 × 100) = −62.5 → −63 (rounded half away);
	// 110 sells 24 per 8h against 5 at the floor of 14s: p 0.95,
	// 10 × (0.95 × 330 − 0.05 × 20) = 3125.
	it := base()
	it.ListPrice = 1500
	it.Market[116] = MarketRow{Floor: 1500, FloorUnits: 12, Units: 40, Buys: 30, Hours: 120}
	it.Market[110] = MarketRow{Floor: 1400, FloorUnits: 5, Units: 50, Buys: 360, Hours: 120}
	it.Own[116] = ItemHouse{House: ref(116), Listings: 4, SellThrough: ref(0.25), Net: 1275}
	f := flagItem(it, 8, now)
	if f == nil || strings.Join(f.Flags, ",") != "move" {
		t.Fatalf("move: %+v", f)
	}
	here, other := f.Outlook[0], f.Outlook[1]
	if here.House != 116 || here.PSource != "own" || here.Expected != -63 || other.House != 110 || other.Expected != 3125 || other.PSell != 0.95 {
		t.Errorf("outlook %+v / %+v", here, other)
	}
	// (3125 − 0) per 8h listing → ×3 per day.
	if f.GoldPerDay != 9375 || !strings.Contains(f.Action, "move to 110") {
		t.Errorf("gold/day %d action %q", f.GoldPerDay, f.Action)
	}

	// Stop: both houses under cost.
	it = base()
	it.Market[116] = MarketRow{Floor: 1100, FloorUnits: 5, Buys: 120, Hours: 120}
	it.Market[110] = MarketRow{Floor: 900, FloorUnits: 5, Buys: 120, Hours: 120}
	f = flagItem(it, 8, now)
	if f == nil || strings.Join(f.Flags, ",") != "stop" || f.GoldPerDay <= 0 || !strings.Contains(f.Action, "vendor for 10s") {
		t.Fatalf("stop: %+v", f)
	}

	// Fine where it is: no flag.
	it = base()
	it.Market[116] = MarketRow{Floor: 3000, FloorUnits: 5, Buys: 300, Hours: 120}
	it.Market[110] = MarketRow{Floor: 1200, FloorUnits: 5, Buys: 300, Hours: 120}
	if f = flagItem(it, 8, now); f != nil {
		t.Errorf("no flag expected: %+v", f)
	}

	// Draining: fine now, but 2s of deposits lost against 50c net so far.
	it.Own[116] = ItemHouse{House: ref(116), Listings: 2, DepositsLost: 200, Net: 50, SellThrough: ref(0.5)}
	f = flagItem(it, 8, now)
	if f == nil || strings.Join(f.Flags, ",") != "draining" || f.GoldPerDay != 75 {
		t.Fatalf("draining: %+v", f)
	}
	// Under DrainMin it is noise.
	it.Own[116] = ItemHouse{House: ref(116), Listings: 2, DepositsLost: 40, Net: 0}
	if f = flagItem(it, 8, now); f != nil {
		t.Errorf("tiny deposits flagged: %+v", f)
	}

	// Held, never posted: no move; stop only when both houses lose.
	it = base()
	it.Here, it.Listed = 0, 0
	it.Market[116] = MarketRow{Floor: 1100, FloorUnits: 5, Buys: 120, Hours: 120}
	it.Market[110] = MarketRow{Floor: 3000, FloorUnits: 5, Buys: 120, Hours: 120}
	if f = flagItem(it, 8, now); f != nil {
		t.Errorf("held item with a good house flagged: %+v", f)
	}
}

func TestParsePosts(t *testing.T) {
	in := `{"section":"Posting","item_id":5,"key":"5","count":2,"deposit":200,"buyout":3000,"house":116,"duration_h":8,"time":10}
{"section":"Posting","item_id":5,"key":"5","count":1,"deposit":20,"buyout":2500,"house":110,"duration_h":8,"time":20}
{"section":"Posting","item_id":6,"key":"6:123","count":1,"deposit":0,"buyout":0,"house":null,"duration_h":null,"time":5}
`
	ps, err := parsePosts(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	p := ps["5"]
	// 20c for one unit at 20% (110, 8h) → vendor 1s; newest post on 110 at 25s.
	if p == nil || p.vendorSell != 100 || p.lastHouse != 110 || p.lastUnit != 2500 {
		t.Errorf("posts[5] = %+v", p)
	}
	if ps["6:123"] == nil {
		t.Error("suffixed key missing")
	}
}
