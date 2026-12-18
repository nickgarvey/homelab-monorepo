package main

import (
	"strings"
	"testing"
)

func TestPricing(t *testing.T) {
	ip := func(v int) *int { return &v }
	i64 := func(v int64) *int64 { return &v }
	f64 := func(v float64) *float64 { return &v }
	const t0 = 1797312000
	es := []Entry{
		// Two copies of Recipe: Mightfish Steak posted on 116 a minute apart,
		// at 3g 40s and 3g 49s 99c; the dearer one sells first, the other
		// expires after its 8h.
		{Section: "Posting", ItemID: ip(13948), Key: "13948", ItemName: "Recipe: Mightfish Steak", Count: 1, Time: t0 + 10, Buyout: 34000, House: ip(116), DurationH: 8},
		{Section: "Posting", ItemID: ip(13948), Key: "13948", ItemName: "Recipe: Mightfish Steak", Count: 1, Time: t0 + 70, Buyout: 34999, House: ip(116), DurationH: 8},
		{Section: "Invoices", InvoiceType: "seller", ItemID: ip(13948), Key: "13948", Count: 1, Time: t0 + 3*3600, Value: 34999, House: ip(116)},
		{Section: "Failures", FailedType: "expired", ItemID: ip(13948), Key: "13948", Count: 1, Time: t0 + 8*3600 + 20, House: ip(116)},
		// A suffixed ring on 110, cancelled; a buyer invoice plays no part.
		{Section: "Posting", ItemID: ip(11984), Key: "11984:12721", ItemName: "Cobalt Ring of the Monkey", Count: 1, Time: t0 + 100, Buyout: 20000, House: ip(110), DurationH: 8},
		{Section: "Failures", FailedType: "cancelled", ItemID: ip(11984), Key: "11984:12721", Count: 1, Time: t0 + 3600, House: ip(110)},
		{Section: "Invoices", InvoiceType: "buyer", ItemID: ip(11984), Count: 1, Time: t0 + 200, Value: 100},
		// Still listed.
		{Section: "Posting", ItemID: ip(5750), Key: "5750", ItemName: "Warchief's Girdle", Count: 1, Time: t0 + 300, Buyout: 6070, House: ip(110), DurationH: 8},
	}
	logs := []PostLog{
		{T: t0 + 5, Item: 13948, House: 116, Hours: 8, Posted: 34000, PostedP: 0.4, Cost: 20989, Deposit: 5000, Advice: 42750,
			Suggested: i64(34999), SuggestedEV: f64(504), Free: i64(34999), FreeEV: f64(504)},
		{T: t0 + 65, Item: 13948, House: 116, Hours: 8, Posted: 34999, PostedP: 0.4, Cost: 20989, Deposit: 5000, Advice: 42750,
			Suggested: i64(34999), SuggestedEV: f64(504), Free: i64(34999), FreeEV: f64(504)},
		{T: t0 + 100, Item: 11984, Suffix: 12721, House: 110, Posted: 20000, PostedP: 0.15, Cost: 15000, Deposit: 300,
			Suggested: i64(20000), SuggestedEV: f64(-100), Free: i64(17999), FreeEV: f64(150)},
		{T: t0 + 300, Item: 5750, House: 110, Posted: 6070, PostedP: 0.5, Suggested: i64(6070)},
		{T: t0 + 900, Item: 5750, House: 110, Posted: 9999},
	}
	r := &PricingReport{Posts: pricePosts(logs, matchOutcomes(es))}
	summarisePricing(r)
	want := []struct {
		outcome  string
		followed bool
		realised int64
	}{
		{"expired", false, -5000},
		{"sold", true, 29749 - 20989},
		{"cancelled", true, -300},
		{"open", true, 0},
		{"unmatched", false, 0},
	}
	for i, w := range want {
		p := r.Posts[i]
		if p.Outcome != w.outcome || p.Followed != w.followed || p.Realised != w.realised {
			t.Errorf("post %d: %s followed=%v realised=%d, want %s %v %d", i, p.Outcome, p.Followed, p.Realised, w.outcome, w.followed, w.realised)
		}
	}
	if h := r.Posts[1].HoursToSale; h != 3 {
		t.Errorf("hours to sale %v, want 3", h)
	}
	if r.Unmatched != 1 || r.Followed.Posts != 3 || r.Overridden.Posts != 1 {
		t.Errorf("unmatched %d, followed %d, overridden %d", r.Unmatched, r.Followed.Posts, r.Overridden.Posts)
	}
	if g := r.Followed; g.Sold != 1 || g.Cancelled != 1 || g.Open != 1 || g.SoldShare != 1 || g.PerResolve != (8760-300)/2 {
		t.Errorf("followed group %+v", g)
	}
	if r.FloorBound != 1 || r.FloorGap != 250 {
		t.Errorf("floor bound %d, gap %v; want 1, 250", r.FloorBound, r.FloorGap)
	}
	var b PricingBucket
	for _, x := range r.Buckets {
		if x.Lo == 0.3 {
			b = x
		}
	}
	if b.Posts != 2 || b.SoldShare != 0.5 || b.MeanP != 0.4 {
		t.Errorf("0.3-0.45 band %+v, want 2 posts, half sold", b)
	}
	var sb strings.Builder
	writePricingMarkdown(&sb, r)
	if !strings.Contains(sb.String(), "| Recipe: Mightfish Steak | 116 | 4g 27s 50c | 3g 49s 99c | 3g 49s 99c | 3g 49s 99c | 0.40 | 0 | sold | 3.0 | 87s 60c |") {
		t.Errorf("markdown:\n%s", sb.String())
	}
}

func TestKeyHasSuffix(t *testing.T) {
	for _, c := range []struct {
		key    string
		suffix int
		want   bool
	}{{"11984:12721", 12721, true}, {"11984:1491;12721", 12721, true}, {"11984:12718", 12721, false}, {"11984", 12721, false}, {"11984", 0, true}} {
		if got := keyHasSuffix(c.key, c.suffix); got != c.want {
			t.Errorf("keyHasSuffix(%q, %d) = %v", c.key, c.suffix, got)
		}
	}
}
