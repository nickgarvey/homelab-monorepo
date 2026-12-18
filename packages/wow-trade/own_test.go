package main

import (
	"strconv"
	"testing"
	"time"
)

func TestOwnHistory(t *testing.T) {
	now := time.Date(2026, 12, 4, 6, 0, 0, 0, time.UTC)
	ts := func(h float64) int64 { return now.Add(-time.Duration(h * float64(time.Hour))).Unix() }
	jsonl := []byte(`
{"section":"Posting","item_id":274971,"itemName":"Briny Seafood Stew","count":20,"time":` + strconv.FormatInt(ts(30), 10) + `}
{"section":"Invoices","invoiceType":"seller","itemName":"Briny Seafood Stew","count":19,"value":30400,"consignment":4560,"time":` + strconv.FormatInt(ts(26), 10) + `}
{"section":"Failures","failedType":"expired","item_id":274971,"itemName":"Briny Seafood Stew","count":1,"time":` + strconv.FormatInt(ts(22), 10) + `}
{"section":"Posting","item_id":274971,"itemName":"Briny Seafood Stew","count":20,"time":` + strconv.FormatInt(ts(5), 10) + `}
{"section":"Invoices","invoiceType":"seller","itemName":"Briny Seafood Stew","count":2,"value":3200,"consignment":480,"time":` + strconv.FormatInt(ts(3), 10) + `}
{"section":"Posting","item_id":13423,"itemName":"Stonescale Oil","count":5,"time":` + strconv.FormatInt(ts(40), 10) + `}
{"section":"Invoices","invoiceType":"buyer","item_id":13423,"itemName":"Stonescale Oil","count":30,"value":4000,"time":` + strconv.FormatInt(ts(41), 10) + `}
{"section":"Invoices","invoiceType":"seller","itemName":"Unknown Thing","count":1,"value":100,"consignment":5,"time":` + strconv.FormatInt(ts(1), 10) + `}
{"section":"Posting","item_id":1121,"key":"1121:12719","itemName":"Feet of the Lynx","count":1,"house":116,"time":` + strconv.FormatInt(ts(9), 10) + `}
`)
	entries, err := parseJournal(jsonl)
	if err != nil {
		t.Fatal(err)
	}
	own := ownHistory(entries, map[string]int{}, now, now.Add(-Lookback))
	b := own["274971"]
	if b == nil {
		t.Fatal("seller invoices not joined by name")
	}
	if b.Sold[HouseBlackwater] != 21 || b.Expired[0] != 1 || b.Posts[0] != 2 || b.HouseKnown {
		t.Errorf("stats: %+v", b)
	}
	// No entry carries a house: every house pooled.
	if st := b.SellThrough(HouseBlackwater); st.Resolved() != 22 || st.Rate() != 21.0/22 || st.Listings != 2 || !st.Enough() {
		t.Errorf("sell-through %+v", st)
	}
	// 18 of the second post are still up; the first post was used up.
	if got := b.ListedAt(HouseBlackwater); got != 18 {
		t.Errorf("listed = %d", got)
	}
	// A post older than a day has ended, whatever the log says.
	if got := own["13423"].ListedAt(HouseBlackwater); got != 0 {
		t.Errorf("old post counted as listed: %d", got)
	}
	if _, ok := own["0"]; ok {
		t.Error("unknown names must be skipped")
	}
	// Suffixed gear is kept by its key, and listed per item id.
	if own["1121:12719"] == nil || listedItem(own, 1121, HouseBlackwater) != 1 {
		t.Errorf("gear key: %+v", own["1121:12719"])
	}
	// With houses on failures, sell-through is per house.
	h := 110
	entries = append(entries, Entry{Section: "Failures", FailedType: "expired", ItemID: ptr(274971), Count: 5, Time: ts(2), House: &h})
	b = ownHistory(entries, map[string]int{}, now, now.Add(-Lookback))["274971"]
	if st := b.SellThrough(HouseAlliance); st.Resolved() != 5 || st.Rate() != 0 {
		t.Errorf("per-house: %+v", st)
	}
}

// Lobster Stew on 116, as the bank alt traded it on 2026-12-04: posted five
// times, cancelled twice to reprice (3 + 2 units), sold 3, none expired.
// Cancels are left out (the user, 2026-12-04: a repost costs about 1c and
// says nothing about whether the item sells), so every command takes
// 3 / (3 + 0) = 100%.
func TestOwnSellThroughLobsterStew(t *testing.T) {
	now := time.Date(2026, 12, 4, 7, 0, 0, 0, time.UTC)
	at := func(hhmm string) int64 {
		tm, _ := time.Parse("2006-01-02 15:04", "2026-12-04 "+hhmm)
		return tm.Unix()
	}
	h := 116
	e := func(section string, count int, t int64) Entry {
		return Entry{Section: section, ItemID: ptr(13933), Key: "13933", ItemName: "Lobster Stew", Count: count, Time: t, House: &h}
	}
	sale := e("Invoices", 3, at("04:08"))
	sale.InvoiceType, sale.Value, sale.Consignment = "seller", 7770, 1165
	cancel := func(n int, t int64) Entry { c := e("Failures", n, t); c.FailedType = "cancelled"; return c }
	entries := []Entry{
		e("Posting", 3, at("01:13")), cancel(3, at("03:05")), e("Posting", 3, at("03:05")),
		e("Posting", 2, at("04:07")), sale, cancel(2, at("05:13")), e("Posting", 2, at("05:14")), e("Posting", 1, at("06:04")),
	}
	own := ownHistory(entries, map[string]int{}, now, now.Add(-Lookback))
	st := own["13933"].SellThrough(HouseBlackwater)
	if st.Sold != 3 || st.Expired != 0 || st.Cancelled != 5 || st.Listings != 5 || st.Resolved() != 3 || st.Rate() != 1 || !st.Enough() || st.Poor() {
		t.Fatalf("Lobster Stew: %+v rate %v", st, st.Rate())
	}

	// carry: the pick's p is the own 100%.
	r := row(13933, "Lobster Stew", 2600, 700, 2)
	p, d := evalCarry(r, params, own["13933"], 0)
	if d != nil || p.PSell != 1 || p.PSellSource != "own" || p.Evidence.OwnResolved != 3 || *p.Evidence.OwnSellThrough != 1 {
		t.Fatalf("carry: %+v %+v", p, d)
	}
	// flags: a commodity takes the market's chance, not the record.
	it := FlagItem{Key: "13933", ItemID: 13933, Name: "Lobster Stew", Units: 3, Listed: 3, UnitCost: 695, Here: 116, ListPrice: 2589,
		VendorSell: 2, Market: map[int]MarketRow{116: {Kind: "commodity", Floor: 2589, Units: 10, Buys: 100, Hours: 168}},
		Own: map[int]ItemHouse{}, OwnST: map[int]OwnSellThrough{116: st}}
	if o := outlook(it, 116, 8); o.PSource != "market" {
		t.Errorf("flags: %+v", o)
	}
	// recipes and gear take the same record.
	rp, _, drop := evalRecipe(recipeRow(), RecipeParams{Src: 110, Dst: 116, IntervalH: 8, WindowH: 60}, nil, st, 0)
	if drop != nil || rp.PSell != 1 || rp.PSellSource != "own" {
		t.Errorf("recipes: %+v %+v", rp, drop)
	}
	// One listing, fewer than 3 units, or only cancels is not enough evidence.
	if (OwnSellThrough{Listings: 1, Sold: 5}).Enough() || (OwnSellThrough{Listings: 2, Sold: 2}).Enough() ||
		(OwnSellThrough{Listings: 4, Cancelled: 20}).Enough() {
		t.Error("thin evidence counted")
	}
}

func TestSaleHouse(t *testing.T) {
	if saleHouse(Entry{Value: 1000, Consignment: 150}) != HouseBlackwater || saleHouse(Entry{Value: 1000, Consignment: 50}) != HouseAlliance {
		t.Error("house from the cut")
	}
	h := 110
	if saleHouse(Entry{Value: 1000, Consignment: 150, House: &h}) != 110 {
		t.Error("explicit house wins")
	}
}

func ptr(i int) *int { return &i }
