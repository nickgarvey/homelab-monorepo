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

func TestAdviseCancelCommodity(t *testing.T) {
	noRepostFilter(t)
	// Savory Stag Sliders on 116, 2026-12-08: 274 units ahead at 4.7 an hour.
	a := liveAuction{ID: 1, ItemID: 250065, Key: "250065", House: 116, Units: 32, Price: 1999, Deposit: 4800, LeftH: 4.6}
	p := cancelPosition{House: 116, AuctionID: 1, Kind: "commodities", Price: 1999, Quantity: 32, Ahead: 274, Cheapest: 1959}
	m := MarketRow{Buys: 470, Hours: 100}
	adv := &Advice{Key: "250065", Action: "list", House: 116, Price: 1959}

	c := adviseCancel(a, p, adv, m, 0, 0, vendorOnly)
	if c == nil || c.Action != "reprice" || c.NewPrice != 1959 || c.NewHouse != 116 {
		t.Fatalf("stuck behind a cheaper floor: %+v", c)
	}
	// About 7 units (1.5h × 4.7) at 19s 59c less 15%: 7.05 × 1665 = 11738.
	if c.Gain < 11300 || c.Gain > 12100 {
		t.Errorf("gain %d", c.Gain)
	}

	// At the floor already, behind newer listings at our price: repost.
	p2 := p
	p2.Cheapest = 1999
	if c := adviseCancel(a, p2, adv, m, 0, 0, vendorOnly); c == nil || c.Action != "repost" || c.NewPrice != 1999 {
		t.Errorf("repost: %+v", c)
	}

	// A floor more than 3% under the advice's price is not chased.
	p3 := p
	p3.Cheapest = 1500
	if c := adviseCancel(a, p3, adv, m, 0, 0, vendorOnly); c == nil || c.Action != "keep" || !strings.Contains(c.Why, "not chased") {
		t.Errorf("dump: %+v", c)
	}

	// Reaches the front before it expires: keep.
	p4 := p
	p4.Ahead = 10
	if c := adviseCancel(a, p4, adv, m, 0, 0, vendorOnly); c == nil || c.Action != "keep" {
		t.Errorf("short queue: %+v", c)
	}
	// At the front: nothing to say.
	p5 := p
	p5.Ahead = 0
	if c := adviseCancel(a, p5, adv, m, 0, 0, vendorOnly); c != nil {
		t.Errorf("front: %+v", c)
	}
	// Under 2h left: relisted at the check.
	b := a
	b.LeftH = 1
	if c := adviseCancel(b, p, adv, m, 0, 0, vendorOnly); c != nil {
		t.Errorf("expiring: %+v", c)
	}
	// No buys: no gain from the front.
	if c := adviseCancel(a, p, adv, MarketRow{}, 0, 0, vendorOnly); c == nil || c.Action != "keep" {
		t.Errorf("no buys: %+v", c)
	}
	// Under the click-worth minimum: keep.
	small := a
	small.Units = 2
	if c := adviseCancel(small, p, adv, MarketRow{Buys: 10, Hours: 100}, 0, 0, vendorOnly); c == nil || c.Action != "keep" || !strings.Contains(c.Why, "under the") {
		t.Errorf("small: %+v", c)
	}
	// It would net 16s 65c a unit: reposted when it cost less, left when more.
	if c := adviseCancel(a, p, adv, m, 0, 1600, vendorOnly); c == nil || c.Action != "reprice" {
		t.Errorf("over cost: %+v", c)
	}
	if c := adviseCancel(a, p, adv, m, 0, 1700, vendorOnly); c == nil || c.Action != "keep" || c.NewPrice != 0 || !strings.Contains(c.Why, "under its cost") {
		t.Errorf("under cost: %+v", c)
	}
	mv := &Advice{Key: "250065", Action: "list", House: 110, Price: 2500, Why: "move to 110"}
	// The advice moves it: never a cancel; it moves at expiry.
	if c := adviseCancel(a, p, mv, m, 0, 0, vendorOnly); c == nil || c.Action != "keep" || !strings.Contains(c.Why, "waits for it to expire") {
		t.Errorf("move: %+v", c)
	}
	// The advice stops it.
	if c := adviseCancel(a, p4, &Advice{Action: "stop", Why: "stop listing"}, m, 0, 0, vendorOnly); c == nil || c.Action != "stop" {
		t.Errorf("stop: %+v", c)
	}
}

func TestAdviseCancelAuction(t *testing.T) {
	a := liveAuction{ID: 2, ItemID: 9848, Key: "9848:12758", House: 110, Units: 1, Price: 30000, Deposit: 950, LeftH: 20}
	p := cancelPosition{House: 110, AuctionID: 2, Kind: "auctions", Price: 30000, Quantity: 1, Cheapest: 25000, Below: 1}
	adv := &Advice{Key: "9848:12758", Action: "list", House: 110, Price: 24000}

	c := adviseCancel(a, p, adv, MarketRow{}, 500, 0, vendorOnly)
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
	if c := adviseCancel(a, p2, adv, MarketRow{}, 500, 0, vendorOnly); c == nil || c.Action != "keep" || !strings.Contains(c.Why, "sells after them") {
		t.Errorf("under the floor: %+v", c)
	}
	// Not undercut: nothing to say.
	p3 := p
	p3.Below = 0
	if c := adviseCancel(a, p3, adv, MarketRow{}, 500, 0, vendorOnly); c != nil {
		t.Errorf("cheapest: %+v", c)
	}
	// Under 4h left: relisted at the check.
	b := a
	b.LeftH = 3
	if c := adviseCancel(b, p, adv, MarketRow{}, 500, 0, vendorOnly); c != nil {
		t.Errorf("expiring: %+v", c)
	}
	// A cheap piece: the gain is under the minimum.
	cheap := a
	cheap.Price = 6000
	p4 := cancelPosition{House: 110, AuctionID: 2, Kind: "auctions", Price: 6000, Quantity: 1, Cheapest: 5500, Below: 1}
	if c := adviseCancel(cheap, p4, &Advice{Action: "list", House: 110, Price: 5000}, MarketRow{}, 500, 0, vendorOnly); c == nil || c.Action != "keep" {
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
	if c := adviseCancel(a, p, mv, MarketRow{}, 0, 0, vendorOnly); c == nil || c.Action != "keep" || !strings.Contains(c.Why, "waits for it to expire") {
		t.Errorf("auction move: %+v", c)
	}
}

func TestLogCancels(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cancel-log")
	now := time.Date(2026, 12, 16, 22, 0, 0, 0, time.UTC)
	for range 2 {
		if err := logCancels(dir, now, []CancelAdvice{{AuctionID: 7, Action: "repost", Ahead: 5}, {AuctionID: 8, Action: "keep"}}); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(filepath.Join(dir, "2026-12-16.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	var r cancelLogRow
	if len(lines) != 4 || json.Unmarshal([]byte(lines[0]), &r) != nil || r.T != now.Unix() || r.AuctionID != 7 || r.Ahead != 5 {
		t.Errorf("log: %q", b)
	}
}

// vendorOnly values a unit left to be relisted at nothing over its vendor
// price, so the tests above judge the rules apart from what relisting expects.
var vendorOnly = laterValue{Known: true}

func TestAdviseCancelLater(t *testing.T) {
	noRepostFilter(t)
	// Enchanted Thorium Bar on 116, 2026-12-18: 13 at 2g 70s, 236 units
	// ahead at 4.33 an hour, the cheapest other seller at 2g 60s.
	a := liveAuction{ID: 3, ItemID: 12655, Key: "12655", House: 116, Units: 13, Price: 27000, Deposit: 1300, LeftH: 7.6}
	p := cancelPosition{House: 116, AuctionID: 3, Kind: "commodities", Price: 27000, Quantity: 13, Ahead: 236, Cheapest: 26000}
	m := MarketRow{Buys: 433, Hours: 100}
	adv := &Advice{Key: "12655", Action: "list", House: 116, Price: 26000}

	// Against the vendor price: 6.5 units × 2g 16s.
	if c := adviseCancel(a, p, adv, m, 500, 0, vendorOnly); c == nil || c.Gain < 140000 || c.Gain > 141000 {
		t.Fatalf("vendor only: %+v", c)
	}
	// A unit relisted expects 1g 90s: 6.5 × 26s less 6.5 × 1s of deposits.
	c := adviseCancel(a, p, adv, m, 500, 0, laterValue{Known: true, Unit: 19000, Deposit: 100})
	if c == nil || c.Action != "reprice" || c.Gain < 16100 || c.Gain > 16400 || c.Later != 19000 {
		t.Fatalf("relisted at 1g 90s: %+v", c)
	}
	// Relisting expects about what it nets now: no gain, keep.
	if c := adviseCancel(a, p, adv, m, 500, 0, laterValue{Known: true, Unit: 21500, Deposit: 100}); c == nil || c.Action != "keep" {
		t.Errorf("relisted at its net: %+v", c)
	}
	// Nothing known of its later sales: keep, and say so.
	if c := adviseCancel(a, p, adv, m, 500, 0, laterValue{Note: "no price on 116"}); c == nil || c.Action != "keep" || !strings.Contains(c.Why, "unknown") {
		t.Errorf("unknown: %+v", c)
	}

	// An undercut auction: 67% to sell as the cheapest over 20h, 10% as it
	// is; relisted, a copy expects 1g 50s.
	b := liveAuction{ID: 4, ItemID: 9848, Key: "9848:12758", House: 110, Units: 1, Price: 30000, Deposit: 950, LeftH: 20}
	q := cancelPosition{House: 110, AuctionID: 4, Kind: "auctions", Price: 30000, Quantity: 1, Cheapest: 25000, Below: 1}
	badv := &Advice{Key: "9848:12758", Action: "list", House: 110, Price: 24000}
	l := laterValue{Known: true, Unit: 15000, Deposit: 950}
	c = adviseCancel(b, q, badv, MarketRow{}, 500, 0, l)
	pr, pk := hazardOver(0.054, 20), hazardOver(0.005, 20)
	want := pr*(float64(netUnit(24999, 110, 500))-15000) - pk*(float64(netUnit(30000, 110, 500)+950)-15000) - (1-pr)*950
	if c == nil || math.Abs(float64(c.Gain)-want) > 1 {
		t.Errorf("auction: %+v, want gain %.0f", c, want)
	}
}

// noRepostFilter turns off the value and queue filters of commodity reposts
// for a test of the rest of the rules.
func noRepostFilter(t *testing.T) {
	n, q := CancelMinNetUnit, CancelMinQueueRatio
	CancelMinNetUnit, CancelMinQueueRatio = 0, 0
	t.Cleanup(func() { CancelMinNetUnit, CancelMinQueueRatio = n, q })
}

func TestAdviseCancelRepostFilter(t *testing.T) {
	// Enchanted Thorium Bar: 54h of buys ahead, 7.6h left (7x), 2g 16s a unit.
	a := liveAuction{ID: 5, ItemID: 12655, Key: "12655", House: 116, Units: 13, Price: 27000, Deposit: 1300, LeftH: 7.6}
	p := cancelPosition{House: 116, AuctionID: 5, Kind: "commodities", Price: 27000, Quantity: 13, Ahead: 236, Cheapest: 26000}
	m := MarketRow{Buys: 433, Hours: 100}
	adv := &Advice{Key: "12655", Action: "list", House: 116, Price: 26000}
	l := laterValue{Known: true, Unit: 15000, Deposit: 100}
	if c := adviseCancel(a, p, adv, m, 500, 0, l); c == nil || c.Action != "keep" || !strings.Contains(c.Why, "under 20x") {
		t.Errorf("queue 7x its time left: %+v", c)
	}
	// 1,000 units ahead: 231h, 30x its time left.
	deep := p
	deep.Ahead = 1000
	if c := adviseCancel(a, deep, adv, m, 500, 0, l); c == nil || c.Action != "reprice" {
		t.Errorf("queue 30x its time left: %+v", c)
	}
	// The same queue on a cheap item: 85s a unit.
	cheap, cp := a, deep
	cheap.Price, cp.Price, cp.Cheapest = 10000, 10000, 10000
	if c := adviseCancel(cheap, cp, &Advice{Key: "12655", Action: "list", House: 116, Price: 10000}, m, 0, 0, l); c == nil || c.Action != "keep" || !strings.Contains(c.Why, "cheap items") {
		t.Errorf("cheap: %+v", c)
	}
}
