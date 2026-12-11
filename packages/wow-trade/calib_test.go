package main

import (
	"math"
	"testing"
	"time"
)

func ip(n int) *int { return &n }

func TestMatchPosts(t *testing.T) {
	base := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC).Unix()
	h := int64(3600)
	post := func(at int64, price int64, n int) Entry {
		return Entry{Section: "Posting", ItemID: ip(1), Count: n, Time: base + at, Buyout: price, House: ip(116), DurationH: 8}
	}
	sale := func(at int64, price int64, n int) Entry {
		// 15% cut: Blackwater.
		v := price * int64(n)
		return Entry{Section: "Invoices", InvoiceType: "seller", ItemID: ip(1), Count: n, Time: base + at, Value: v, Consignment: v * 15 / 100}
	}
	fail := func(at int64, kind string, n int) Entry {
		return Entry{Section: "Failures", FailedType: kind, ItemID: ip(1), Count: n, Time: base + at, House: ip(116)}
	}
	entries := []Entry{
		post(0, 100, 5),   // a: 3 sold, 2 expired
		post(1*h, 90, 4),  // b: cancelled whole
		post(2*h, 100, 2), // c: 2 sold
		sale(3*h, 100, 2), // within c's listing: the newest at 100
		sale(4*h, 100, 3), // c is full: a
		fail(2*h+600, "cancelled", 4),
		fail(9*h, "expired", 2), // only a has ended by then
	}
	posts := matchPosts(entries)
	if len(posts) != 3 {
		t.Fatalf("posts: %d", len(posts))
	}
	got := [][2]int64{}
	for _, p := range posts {
		got = append(got, [2]int64{p.Sold, p.Expired})
	}
	want := [][2]int64{{3, 2}, {0, 0}, {2, 0}}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("post %d: sold, expired %v, want %v", i, got[i], want[i])
		}
	}
	if posts[1].rem != 0 {
		t.Errorf("cancel left %d units on b", posts[1].rem)
	}
}

func TestFitMarket(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	var posts []*ownPost
	feats := map[int]postFeature{}
	// Shares sold on the line 0.6 + 0.15 x, 20 units a post.
	for i := 0; i < 100; i++ {
		x := -2 + 4*float64(i)/99
		y := 0.6 + 0.15*x
		sold := int64(math.Round(y * 20))
		posts = append(posts, &ownPost{House: 116, ItemID: i, Time: now.Add(-30 * time.Hour), Qty: 20, DurH: 8, Sold: sold, Expired: 20 - sold})
		feats[i] = postFeature{Idx: i, Buys: 20 * math.Exp(x), Ahead: 0, Pairs: 120}
	}
	// Left out: too old, still up, too little market data.
	posts = append(posts,
		&ownPost{House: 116, Time: now.Add(-FitWindow - time.Hour), Qty: 20, DurH: 8, Sold: 0, Expired: 20},
		&ownPost{House: 116, Time: now.Add(-2 * time.Hour), Qty: 20, DurH: 8, Sold: 0, Expired: 20},
		&ownPost{House: 116, Time: now.Add(-30 * time.Hour), Qty: 20, DurH: 8, Sold: 0, Expired: 20})
	feats[100] = postFeature{Idx: 100, Buys: 20, Pairs: 120}
	feats[101] = postFeature{Idx: 101, Buys: 20, Pairs: 120}
	feats[102] = postFeature{Idx: 102, Buys: 20, Pairs: FitMinPairs - 1}

	f := fitMarket(posts, feats, now)[116]
	if !f.OK || f.Units != 2000 || f.Posts != 100 {
		t.Fatalf("fit %+v", f)
	}
	if math.Abs(f.A-0.6) > 0.01 || math.Abs(f.B-0.15) > 0.01 {
		t.Errorf("a, b = %.3f, %.3f, want 0.6, 0.15", f.A, f.B)
	}
	// ln(buys ÷ (ahead + qty)) = 0: p = a.
	if p := f.P(10, 4, 6); math.Abs(p-f.A) > 1e-9 {
		t.Errorf("P at ratio 1: %.3f", p)
	}
	if p := f.P(0, 0, 3); p != FitPMin {
		t.Errorf("P with no buys: %.3f, want the floor %.2f", p, FitPMin)
	}
	if p := f.P(1e6, 0, 1); p != MaxPSell {
		t.Errorf("P with heavy buys: %.3f, want the cap %.2f", p, MaxPSell)
	}

	// Too few units: no fit, and the capped ratio stands in.
	small := fitMarket(posts[:10], feats, now)[116]
	if small.OK {
		t.Errorf("fit on %d units", small.Units)
	}
	if p, src := pSellMarket(map[int]MarketFit{116: small}, 116, 10, 0, 5); p != MaxPSell || src != "market" {
		t.Errorf("fallback: %.2f %s", p, src)
	}
	if _, src := pSellMarket(map[int]MarketFit{116: f}, 116, 10, 0, 5); src != "market fit" {
		t.Errorf("source %s", src)
	}
}
