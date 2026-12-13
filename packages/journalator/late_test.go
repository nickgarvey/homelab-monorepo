package main

import (
	"bytes"
	"testing"
	"time"
)

// ledgerOf runs the ledger with events over entries of one item, and returns
// the own-stock units, the units still held or listed, and the event lines.
func ledgerOf(t *testing.T, entries []Entry, data *ItemData) (own, left float64, events []map[string]any) {
	t.Helper()
	var out bytes.Buffer
	opts := options{character: "Bank", events: true, now: time.Unix(1000000, 0)}
	if err := ledger(&out, entries, data, nil, nil, opts); err != nil {
		t.Fatal(err)
	}
	for _, l := range jsonLines(t, out.String()) {
		m := l.(map[string]any)
		switch m["type"] {
		case "lot":
			left += m["held"].(float64) + m["listed"].(float64)
		case "event":
			events = append(events, m)
			if m["kind"] == "own_stock" {
				own += m["units"].(float64)
			}
		}
	}
	return own, left, events
}

func stew(section string, at, count int, more map[string]any) Entry {
	f := map[string]any{"time": at, "source": map[string]any{"character": "Bank"}, "itemName": "Stew", "itemLink": link(100, "Stew"), "count": count}
	for k, v := range more {
		f[k] = v
	}
	return entry(section, f)
}

var (
	buyer   = map[string]any{"invoiceType": "buyer", "value": 1000}
	expired = map[string]any{"failedType": "expired"}
	cancel  = map[string]any{"failedType": "cancelled"}
)

func TestPostLoggedBeforeItsSource(t *testing.T) {
	// 16 of the 176 bought are posted before the purchase is logged; the
	// expired 176 are posted as 161 before the expiry is logged, and 15 after.
	own, left, events := ledgerOf(t, []Entry{
		stew("Posting", 1000, 16, nil),
		stew("Invoices", 1095, 176, buyer),
		stew("Posting", 1140, 160, nil),
		stew("Posting", 50000, 161, nil),
		stew("Failures", 50003, 176, expired),
		stew("Posting", 50030, 15, nil),
	}, nil)
	if own != 0 || left != 176 {
		t.Errorf("own stock %v, left %v; want 0, 176", own, left)
	}
	// The purchase comes first, at the post's time.
	if events[0]["kind"] != "buy" || events[0]["time"] != 1000.0 {
		t.Errorf("first event = %v", events[0])
	}
}

func TestOwnStockStays(t *testing.T) {
	for name, entries := range map[string][]Entry{
		// The failure is of the post itself.
		"cancelled at once": {stew("Posting", 1000, 5, nil), stew("Failures", 1060, 5, cancel)},
		// The purchase is too late to have supplied the post.
		"bought later": {stew("Posting", 1000, 5, nil), stew("Invoices", 1000+lateWindow+1, 5, buyer)},
	} {
		if own, _, _ := ledgerOf(t, entries, nil); own != 5 {
			t.Errorf("%s: own stock %v, want 5", name, own)
		}
	}
}

func TestFailureOfAnotherPost(t *testing.T) {
	// Two 8h posts; the sale was from the second but is taken from the
	// first, so the first's expiry finds only 4 units in posts that have run
	// out. The rest come from the second post.
	data := &ItemData{Sell: map[int64]int64{100: 10}}
	post := func(at, n int) Entry { return stew("Posting", at, n, map[string]any{"deposit": 10 * n}) }
	own, left, _ := ledgerOf(t, []Entry{
		stew("Invoices", 900, 20, buyer),
		post(1000, 10),
		post(20000, 10),
		stew("Invoices", 21000, 6, map[string]any{"invoiceType": "seller", "value": 1000, "consignment": 150}),
		stew("Failures", 30000, 10, expired),
	}, data)
	if own != 0 || left != 14 {
		t.Errorf("own stock %v, left %v; want 0, 14", own, left)
	}
}
