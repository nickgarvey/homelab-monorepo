package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

const ledgerFixture = "testdata/ledger/Journalator.lua"

func TestLinkKey(t *testing.T) {
	for link, want := range map[string]string{
		"|cnIQ1:|Hitem:2589::::::::21:1490:::::::::|h[Linen Cloth]|h|r":                                     "2589",
		"|cnIQ2:|Hitem:14165:8481:::::::22:1490::1:1:12731:1:28:5246:::::|h[Pagan Britches of Stamina]|h|r": "14165:12731",
		"|cnIQ2:|Hitem:9771:8481:::::::24:1490:::1:12731::::::|h[Greenweave Gloves of Stamina]|h|r":         "9771:12731",
		"item:5::::::::::::2:7:8": "5:7,8",
	} {
		if got, ok := linkKey(link); !ok || got != want {
			t.Errorf("linkKey(%q) = %q, %v; want %q", link, got, ok, want)
		}
	}
	if _, ok := linkKey("|Hbattlepet:1|h"); ok {
		t.Error("battle pet link gave a key")
	}
}

// dumpLines runs dump on the ledger fixture and indexes the lines by
// character, section, item and minutes after the fixture's start.
func dumpLines(t *testing.T, args ...string) map[string]map[string]any {
	t.Helper()
	var out bytes.Buffer
	if err := run(append([]string{"dump", ledgerFixture}, args...), &out); err != nil {
		t.Fatal(err)
	}
	lines := map[string]map[string]any{}
	for _, l := range jsonLines(t, out.String()) {
		m := l.(map[string]any)
		src := m["source"].(map[string]any)
		k := src["character"].(string) + " " + m["section"].(string) + " " + m["itemName"].(string) + " " + (time.Duration(int64(m["time"].(float64))-1800000000) * time.Second).Truncate(time.Minute).String()
		lines[k] = m
	}
	return lines
}

func TestDumpAnnotations(t *testing.T) {
	lines := dumpLines(t)
	nilHouse := any(nil)
	for k, want := range map[string]map[string]any{
		// A sale has only the item name; its id comes from another entry's link.
		"Bank Invoices Alpha 1h0m0s": {"item_id": 100.0, "key": "100", "item_id_source": "log", "house": 116.0, "house_source": "cut"},
		// The deposit fits only Blackwater's 8h rate.
		"Bank Posting Alpha 1m0s": {"item_id_source": "link", "house": 116.0, "house_source": "deposit", "duration_h": 8.0},
		// A vendor sell price of 0 fits every rate; the posts on either side are at 116.
		"Bank Posting Beta 2m0s":   {"house": 116.0, "house_source": "session", "duration_h": nilHouse},
		"Bank Failures Beta 10m0s": {"house": 116.0, "house_source": "post"},
		// 6c: both cuts are 0c, so the house comes from the post it sold from.
		"Bank Invoices Cnam 15m0s":      {"house": 116.0, "house_source": "post"},
		"Bank Invoices Mystery 10h0m0s": {"item_id": 400.0, "item_id_source": "item_data", "house": 110.0},
		"Bank Invoices Nowhere 10h0m0s": {"item_id": nil, "key": nil, "item_id_source": "unresolved", "house": 116.0},
		"Bank Invoices Alpha 0s":        {"house": nil, "house_source": nil},
		"Main Posting Alpha 0s":         {"house": 110.0, "duration_h": 8.0},
		"Main Invoices Alpha 1h0m0s":    {"house": 110.0, "house_source": "cut"},
		// The 110 post sold, so only the 116 one could expire.
		"Main Failures Alpha 9h0m0s": {"house": 116.0, "house_source": "post"},
		// Two running posts, one per house: unknown.
		"Main Failures Cnam 30m0s": {"house": nil, "house_source": nil},
		"Main Posting Cnam 1m0s":   {"house": 110.0, "duration_h": 2.0},
	} {
		got, ok := lines[k]
		if !ok {
			t.Errorf("no line %q", k)
			continue
		}
		for f, v := range want {
			if got[f] != v {
				t.Errorf("%s: %s = %v, want %v", k, f, got[f], v)
			}
		}
	}
}

func TestDumpWithoutItemData(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"dump", fixture}, &out); err != nil {
		t.Fatal(err)
	}
	for _, l := range jsonLines(t, out.String()) {
		m := l.(map[string]any)
		if m["section"] == "Posting" && m["house_source"] == "deposit" {
			t.Errorf("deposit house without item data: %v", m)
		}
	}
}

func TestCharacterFilter(t *testing.T) {
	lines := dumpLines(t, "--character", "bank")
	for k := range lines {
		if !strings.HasPrefix(k, "Bank ") {
			t.Errorf("--character bank kept %s", k)
		}
	}
	if len(lines) == 0 {
		t.Fatal("--character bank kept nothing")
	}
	var out bytes.Buffer
	if err := run([]string{"summary", ledgerFixture, "--character", "Main"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "received (1 seller invoices, value - cut)") {
		t.Errorf("summary --character Main:\n%s", out.String())
	}
}

func TestStatsCharacter(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"Journalator.lua"} {
		b := readFile(t, "testdata/ledger/"+f)
		writeFile(t, dir+"/"+f, b)
	}
	writeFile(t, dir+"/Journalator_Statistics.lua", []byte("JOURNALATOR_STATISTICS = {[\"Items\"] = {}}\n"))
	var out bytes.Buffer
	if err := run([]string{"stats", dir, "--character", "Main"}, &out); err != nil {
		t.Fatal(err)
	}
	want := `{"item":"Alpha","realm":"R","character":"Main","stats":{"successes":1,"failures":1,"totalBought":{"count":0,"value":0},"totalSold":{"count":2,"value":1000},"minSold":500,"maxSold":500,"lastSold":{"time":1800003600,"value":500}}}
{"item":"Cnam","realm":"R","character":"Main","stats":{"successes":0,"failures":1,"totalBought":{"count":0,"value":0},"totalSold":{"count":0,"value":0}}}
`
	if out.String() != want {
		t.Errorf("stats --character Main:\n%s\nwant:\n%s", out.String(), want)
	}
}
