package main

import (
	"strings"
	"testing"
	"time"
)

func TestAdviseCancelCommodity(t *testing.T) {
	// Savory Stag Sliders on 116, 2026-12-08: 274 units ahead at 4.7 an hour.
	a := liveAuction{ID: 1, ItemID: 250065, Key: "250065", House: 116, Units: 32, Price: 1999, Deposit: 4800, LeftH: 4.6}
	p := cancelPosition{House: 116, AuctionID: 1, Kind: "commodities", Price: 1999, Quantity: 32, Ahead: 274, Cheapest: 1959}
	m := MarketRow{Buys: 470, Hours: 100}
	adv := &Advice{Key: "250065", Action: "list", House: 116, Price: 1959}

	c := adviseCancel(a, p, adv, m, 0)
	if c == nil || c.Action != "reprice" || c.NewPrice != 1959 || c.NewHouse != 116 {
		t.Fatalf("stuck behind a cheaper floor: %+v", c)
	}
	// About 7 units (1.5h × 4.7) at 19s 59c less 15%.
	if c.Gain < 11000 || c.Gain > 12000 {
		t.Errorf("gain %d", c.Gain)
	}

	// At the floor already, behind newer listings at our price: repost.
	p2 := p
	p2.Cheapest = 1999
	if c := adviseCancel(a, p2, adv, m, 0); c == nil || c.Action != "repost" || c.NewPrice != 1999 {
		t.Errorf("repost: %+v", c)
	}

	// A floor more than 3% under the advice's price is not chased.
	p3 := p
	p3.Cheapest = 1500
	if c := adviseCancel(a, p3, adv, m, 0); c == nil || c.Action != "keep" || !strings.Contains(c.Why, "not chased") {
		t.Errorf("dump: %+v", c)
	}

	// Reaches the front before it expires: keep.
	p4 := p
	p4.Ahead = 10
	if c := adviseCancel(a, p4, adv, m, 0); c == nil || c.Action != "keep" {
		t.Errorf("short queue: %+v", c)
	}
	// At the front: nothing to say.
	p5 := p
	p5.Ahead = 0
	if c := adviseCancel(a, p5, adv, m, 0); c != nil {
		t.Errorf("front: %+v", c)
	}
	// Under 2h left: relisted at the check.
	b := a
	b.LeftH = 1
	if c := adviseCancel(b, p, adv, m, 0); c != nil {
		t.Errorf("expiring: %+v", c)
	}
	// No buys: no gain from the front.
	if c := adviseCancel(a, p, adv, MarketRow{}, 0); c == nil || c.Action != "keep" {
		t.Errorf("no buys: %+v", c)
	}
	// Under the click-worth minimum: keep.
	small := a
	small.Units = 2
	if c := adviseCancel(small, p, adv, MarketRow{Buys: 10, Hours: 100}, 0); c == nil || c.Action != "keep" || !strings.Contains(c.Why, "under the") {
		t.Errorf("small: %+v", c)
	}
	mv := &Advice{Key: "250065", Action: "list", House: 110, Price: 2500, Why: "move to 110"}
	// The advice moves it: never a cancel; it moves at expiry.
	if c := adviseCancel(a, p, mv, m, 0); c == nil || c.Action != "keep" || !strings.Contains(c.Why, "waits for it to expire") {
		t.Errorf("move: %+v", c)
	}
	// The advice stops it.
	if c := adviseCancel(a, p4, &Advice{Action: "stop", Why: "stop listing"}, m, 0); c == nil || c.Action != "stop" {
		t.Errorf("stop: %+v", c)
	}
}

func TestAdviseCancelAuction(t *testing.T) {
	a := liveAuction{ID: 2, ItemID: 9848, Key: "9848:12758", House: 110, Units: 1, Price: 30000, Deposit: 950, LeftH: 20}
	p := cancelPosition{House: 110, AuctionID: 2, Kind: "auctions", Price: 30000, Quantity: 1, Cheapest: 25000, Below: 1}
	adv := &Advice{Key: "9848:12758", Action: "list", House: 110, Price: 24000}

	c := adviseCancel(a, p, adv, MarketRow{}, 500)
	if c == nil || c.Action != "reprice" || c.NewPrice != 24999 {
		t.Fatalf("undercut above the advice's price: %+v", c)
	}
	// 20h as the cheapest ~67% vs ~10% as it is, on a ~2g 33s net.
	if c.Gain < 10000 {
		t.Errorf("gain %d", c.Gain)
	}
	// The cheaper copy is under the advice's price: hold.
	p2 := p
	p2.Cheapest = 10000
	if c := adviseCancel(a, p2, adv, MarketRow{}, 500); c == nil || c.Action != "keep" || !strings.Contains(c.Why, "sells after them") {
		t.Errorf("under the floor: %+v", c)
	}
	// Not undercut: nothing to say.
	p3 := p
	p3.Below = 0
	if c := adviseCancel(a, p3, adv, MarketRow{}, 500); c != nil {
		t.Errorf("cheapest: %+v", c)
	}
	// Under 4h left: relisted at the check.
	b := a
	b.LeftH = 3
	if c := adviseCancel(b, p, adv, MarketRow{}, 500); c != nil {
		t.Errorf("expiring: %+v", c)
	}
	// A cheap piece: the gain is under the minimum.
	cheap := a
	cheap.Price = 6000
	p4 := cancelPosition{House: 110, AuctionID: 2, Kind: "auctions", Price: 6000, Quantity: 1, Cheapest: 5500, Below: 1}
	if c := adviseCancel(cheap, p4, &Advice{Action: "list", House: 110, Price: 5000}, MarketRow{}, 500); c == nil || c.Action != "keep" {
		t.Errorf("cheap: %+v", c)
	}
}

func TestLiveAuctionsAndTSV(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	i64 := func(v int64) *int64 { return &v }
	f := func(v float64) *float64 { return &v }
	s := func(v string) *string { return &v }
	n := func(v int) *int { return &v }
	hs := []Holding{
		{Character: "Bankalt-Gur", Location: "auction", House: n(116), ItemID: n(9172), Key: s("9172:"), Count: n(2),
			UnitBuyout: i64(22396), Status: s("active"), TimeLeftS: f(7200), AuctionID: i64(7), Updated: i64(now.Unix() - 3600)},
		{Character: "Bankalt-Gur", Location: "auction", House: n(116), ItemID: n(1), Status: s("sold"), TimeLeftS: f(7200), AuctionID: i64(8), Updated: i64(now.Unix())},
		{Character: "Fug Gur", Location: "auction", House: n(116), ItemID: n(1), Status: s("active"), TimeLeftS: f(7200), AuctionID: i64(9), Updated: i64(now.Unix())},
		{Character: "Bankalt-Gur", Location: "auction", House: n(116), ItemID: n(1), Status: s("active"), TimeLeftS: f(60), AuctionID: i64(10), Updated: i64(now.Unix() - 3600)},
	}
	live := liveAuctions(hs, now)
	if len(live) != 1 || live[0].ID != 7 || live[0].Key != "9172" || live[0].LeftH != 1 {
		t.Fatalf("live: %+v", live)
	}
	tsv := cancelTSV([]CancelAdvice{
		{AuctionID: 7, ItemID: 9172, Action: "repost", NewHouse: 116, NewPrice: 22396, Gain: 10366, Why: "34 \"units\"\tahead"},
		{AuctionID: 8, ItemID: 1, Action: "keep"},
	})
	want := "# auction id\titem id\taction\thouse\tnew price\tgain (copper)\twhy\n7\t9172\trepost\t116\t22396\t10366\t34 'units' ahead\n"
	if tsv != want {
		t.Errorf("tsv:\n%q\nwant\n%q", tsv, want)
	}
}

func TestAdviseCancelAuctionMove(t *testing.T) {
	// Blueprint: Anvil on 116, 2026-12-08: undercut by 1c, flagged to 110.
	a := liveAuction{ID: 3, ItemID: 273086, Key: "273086", House: 116, Units: 1, Price: 22543, Deposit: 375, LeftH: 5}
	p := cancelPosition{House: 116, AuctionID: 3, Kind: "auctions", Price: 22543, Quantity: 1, Cheapest: 22542, Below: 1}
	mv := &Advice{Key: "273086", Action: "list", House: 110, Price: 8000}
	if c := adviseCancel(a, p, mv, MarketRow{}, 0); c == nil || c.Action != "keep" || !strings.Contains(c.Why, "waits for it to expire") {
		t.Errorf("auction move: %+v", c)
	}
}
