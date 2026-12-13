package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

// entry builds a journal entry; nested tables come from map and slice
// values.
func entry(section string, fields map[string]any) Entry {
	var conv func(v any) Value
	conv = func(v any) Value {
		switch x := v.(type) {
		case int:
			return int64(x)
		case map[string]any:
			t := NewTable()
			for k, v := range x {
				_ = t.Set(k, conv(v))
			}
			return t
		case []any:
			t := NewTable()
			for i, v := range x {
				_ = t.Set(int64(i+1), conv(v))
			}
			return t
		}
		return v
	}
	return Entry{Section: section, Fields: conv(fields).(*Table)}
}

func link(id int, name string) string {
	return "|cnIQ1:|Hitem:" + itoa(int64(id)) + "::::::::1:1491:::::::::|h[" + name + "]|h|r"
}

func TestLedgerEvents(t *testing.T) {
	bank := map[string]any{"character": "Bank Alt"}
	main := map[string]any{"character": "Main"}
	ore := link(100, "Ore")
	gem := link(200, "Gem")
	entries := []Entry{
		// Main mails the bank alt 5g and 4 gems.
		entry("BasicMailSent", map[string]any{"time": 1000, "source": main, "recipient": "Bank-Alt", "money": 50000, "sendCost": 30,
			"items": []any{map[string]any{"itemLink": gem, "quantity": 4}}}),
		entry("Invoices", map[string]any{"time": 1100, "source": bank, "invoiceType": "buyer", "itemName": "Ore", "itemLink": ore, "count": 10, "value": 1000}),
		entry("Posting", map[string]any{"time": 1200, "source": bank, "itemName": "Ore", "itemLink": ore, "count": 10, "buyout": 3000, "deposit": 100}),
		entry("Invoices", map[string]any{"time": 1300, "source": bank, "invoiceType": "seller", "itemName": "Ore", "count": 6, "value": 1800, "consignment": 90, "deposit": 50}),
		entry("Failures", map[string]any{"time": 1400, "source": bank, "failedType": "expired", "itemName": "Ore", "itemLink": ore, "count": 4}),
		// Back to Main: 2 ore, 1 gem and 2g; then a flight.
		entry("BasicMailSent", map[string]any{"time": 1500, "source": bank, "recipient": "Main", "money": 20000, "sendCost": 60,
			"items": []any{map[string]any{"itemLink": ore, "quantity": 2}, map[string]any{"itemLink": gem, "quantity": 1}}}),
		entry("Taxis", map[string]any{"time": 1600, "source": bank, "money": 630}),
		// Main's own business is not the bank alt's.
		entry("Taxis", map[string]any{"time": 1700, "source": main, "money": 999}),
	}
	opts := options{character: "bank alt", events: true, now: time.Unix(2000, 0)}
	var out bytes.Buffer
	if err := ledger(&out, entries, nil, nil, nil, opts); err != nil {
		t.Fatal(err)
	}
	var kinds []string
	var gold, deposit int64
	lotUnits := map[float64]float64{}
	for _, l := range jsonLines(t, out.String()) {
		m := l.(map[string]any)
		switch m["type"] {
		case "lot":
			lotUnits[m["id"].(float64)] = m["units"].(float64)
		case "event":
			kinds = append(kinds, m["kind"].(string))
			gold += int64(m["gold"].(float64))
			deposit += int64(m["deposit"].(float64))
			switch m["kind"] {
			case "sale":
				if m["gross"] != 1800.0 || m["cut"] != 90.0 || m["deposit"] != -60.0 || m["deposit_gain"] != -10.0 || m["gold"] != 1760.0 {
					t.Errorf("sale = %v", m)
				}
			case "failure":
				if m["deposit"] != -40.0 {
					t.Errorf("failure = %v", m)
				}
			case "mail_in":
				if m["gold"] != 50000.0 || m["counterparty"] != "Main" || m["own"] != true || m["units"] != 4.0 {
					t.Errorf("mail_in = %v", m)
				}
			case "mail_out":
				p := m["pieces"].([]any)
				if m["gold"] != -20000.0 || m["own"] != true || len(p) != 2 {
					t.Errorf("mail_out = %v", m)
				}
			}
		}
	}
	want := "mail_in buy post sale failure mail_out postage taxi"
	if got := strings.Join(kinds, " "); got != want {
		t.Errorf("kinds = %s, want %s", got, want)
	}
	// 5g in, -1000 buy, -100 deposit, +1760 sale, -2g mailed, -60 postage, -630 taxi.
	if want := int64(50000 - 1000 - 100 + 1760 - 20000 - 60 - 630); gold != want {
		t.Errorf("gold = %d, want %d", gold, want)
	}
	if deposit != 0 {
		t.Errorf("deposits left = %d, want 0", deposit)
	}
	if len(lotUnits) != 2 {
		t.Errorf("lots = %v, want the gems and the ore", lotUnits)
	}
}

func TestLedgerEventsNeedCharacter(t *testing.T) {
	if _, err := parseFlags("ledger", []string{"--events"}, time.Now()); err == nil {
		t.Error("--events without --character: no error")
	}
}
