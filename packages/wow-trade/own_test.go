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
`)
	entries, err := parseJournal(jsonl)
	if err != nil {
		t.Fatal(err)
	}
	own := ownHistory(entries, map[string]int{}, now)
	b := own[274971]
	if b == nil {
		t.Fatal("seller invoices not joined by name")
	}
	if b.Sold[HouseBlackwater] != 21 || b.Failed[0] != 1 {
		t.Errorf("sold/failed: %+v %+v", b.Sold, b.Failed)
	}
	st, n := b.SellThrough(HouseBlackwater)
	if n != 22 || st != 21.0/22 {
		t.Errorf("sell-through %v of %d", st, n)
	}
	// 18 of the second post are still up; the first post was used up.
	if got := b.ListedAt(HouseBlackwater); got != 18 {
		t.Errorf("listed = %d", got)
	}
	// A post older than a day has ended, whatever the log says.
	if got := own[13423].ListedAt(HouseBlackwater); got != 0 {
		t.Errorf("old post counted as listed: %d", got)
	}
	if _, ok := own[0]; ok {
		t.Error("unknown names must be skipped")
	}
	// With houses on failures, sell-through is per house.
	h := 110
	entries = append(entries, Entry{Section: "Failures", ItemID: ptr(274971), Count: 5, Time: ts(2), House: &h})
	b = ownHistory(entries, map[string]int{}, now)[274971]
	if st, n := b.SellThrough(HouseAlliance); n != 5 || st != 0 {
		t.Errorf("per-house: %v of %d", st, n)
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
