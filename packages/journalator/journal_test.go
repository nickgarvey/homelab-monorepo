package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

const fixture = "testdata/Journalator.lua"

// TestFixtureArchives decodes the synthetic Journalator.lua and compares
// each record with the JSON that make-fixture.lua wrote from the source
// tables.
func TestFixtureArchives(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"raw", fixture}, &out); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("testdata/Journalator.expected.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	got, exp := jsonLines(t, out.String()), jsonLines(t, string(want))
	if !reflect.DeepEqual(got, exp) {
		t.Errorf("raw output differs from Journalator.expected.jsonl\ngot:  %s\nwant: %s", out.String(), want)
	}
}

func jsonLines(t *testing.T, s string) []any {
	t.Helper()
	var out []any
	sc := bufio.NewScanner(strings.NewReader(s))
	sc.Buffer(nil, 1<<24)
	for sc.Scan() {
		var v any
		if err := json.Unmarshal(sc.Bytes(), &v); err != nil {
			t.Fatalf("%v: %s", err, sc.Text())
		}
		out = append(out, v)
	}
	return out
}

func TestDump(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"dump", "--section", "invoices,Taxis", fixture}, &out); err != nil {
		t.Fatal(err)
	}
	lines := jsonLines(t, out.String())
	if len(lines) != 4 {
		t.Fatalf("%d lines, want 4:\n%s", len(lines), out.String())
	}
	first := lines[0].(map[string]any)
	for k, v := range map[string]any{
		"section": "Invoices", "store": "RawData", "archive": "Logs-1789910000",
		"invoiceType": "buyer", "value": 250.0, "item_id": 2589.0,
		"time": 1789913600.0, "time_utc": "2026-09-20T14:13:20Z",
	} {
		if first[k] != v {
			t.Errorf("first entry %s = %v, want %v", k, first[k], v)
		}
	}
	if src, _ := first["source"].(map[string]any); src["character"] != "Testchar" {
		t.Errorf("source = %v", first["source"])
	}
	if !strings.HasPrefix(out.String(), `{"section":"Invoices","store":"RawData","archive":"Logs-1789910000",`) {
		t.Errorf("fields out of order: %.100s", out.String())
	}
	taxi := lines[3].(map[string]any)
	if taxi["section"] != "Taxis" || taxi["item_id"] != nil {
		t.Errorf("taxi entry: %v", taxi)
	}

	out.Reset()
	if err := run([]string{"dump", fixture, "--since", "2026-09-21T13:00:00Z"}, &out); err != nil {
		t.Fatal(err)
	}
	for _, l := range jsonLines(t, out.String()) {
		if l.(map[string]any)["time"].(float64) < 1790000000-3600 {
			t.Errorf("--since kept %v", l)
		}
	}
	if n := len(jsonLines(t, out.String())); n != 10 {
		t.Errorf("--since kept %d entries, want 10", n)
	}
}

func TestSummary(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"summary", fixture}, &out); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{
		"Invoices                        3  2026-09-20 14:13:20  2026-09-21 14:18:20\n",
		"Trades                          0\n",
		"spent (2 buyer invoices)                                750  7s 50c",
		"received (1 seller invoices, value - cut)               950  9s 50c",
		"deposits paid (posting)                                 170  1s 70c",
		"deposits returned (seller invoices)                      60  60c",
		"deposits lost (3 failures)                              110  1s 10c",
		"net (received - spent - deposits lost)                   90  90c",
		"2 failed units had no earlier posting",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("summary lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "Version") {
		t.Errorf("summary lists the Version number as a section:\n%s", s)
	}
}

func TestAHTotalsPartial(t *testing.T) {
	entry := func(section string, kv ...Value) Entry {
		tb := NewTable()
		for i := 0; i < len(kv); i += 2 {
			tb.Set(kv[i], kv[i+1])
		}
		src := NewTable()
		src.Set("character", "C")
		src.Set("realm", "R")
		tb.Set("source", src)
		tb.Set("itemName", "Thing")
		return Entry{Section: section, Fields: tb}
	}
	tot := ahTotals([]Entry{
		entry("Posting", "time", int64(1), "count", int64(3), "deposit", int64(100)),
		entry("Posting", "time", int64(2), "count", int64(4), "deposit", int64(40)),
		entry("Invoices", "time", int64(3), "invoiceType", "seller", "count", int64(2), "value", int64(10), "consignment", int64(1), "deposit", int64(66)),
		entry("Failures", "time", int64(4), "count", int64(3)),
		entry("Failures", "time", int64(5), "count", int64(4)),
	})
	// The first failure takes the posting's last unit (34 of 100 left) and
	// two of the second's (20 of 40); the second takes the remaining two
	// (20), and two units have no posting.
	if tot.DepositsLost != 74 || tot.Unmatched != 2 || tot.Received != 9 {
		t.Errorf("totals: %+v", tot)
	}
}

func TestStats(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"stats", "testdata/Journalator_Statistics.lua"}, &out); err != nil {
		t.Fatal(err)
	}
	want := `{"item":"2592","item_id":2592,"realm":"TestRealm","stats":{"failures":1,"successes":0,"totalBought":{"count":0,"value":0},"totalSold":{"count":0,"value":0}}}
{"item":"Linen Cloth","realm":"TestRealm","stats":{"failures":0,"lastSold":{"time":1790000300,"value":600},"successes":2,"totalBought":{"count":0,"value":0},"totalSold":{"count":40,"value":1200}}}
`
	if out.String() != want {
		t.Errorf("stats:\n%s\nwant:\n%s", out.String(), want)
	}
}

func TestResolvePath(t *testing.T) {
	dir := t.TempDir()
	sv := dir + "/WTF/Account/ACCT/SavedVariables"
	if err := os.MkdirAll(sv, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(sv+"/Journalator.lua", nil, 0o644)
	for _, p := range []string{dir, sv, sv + "/Journalator.lua"} {
		got, err := resolvePath(p, "Journalator.lua")
		if err != nil || got != sv+"/Journalator.lua" {
			t.Errorf("resolvePath(%s) = %s, %v", p, got, err)
		}
	}
	t.Setenv("JOURNALATOR_WOW_DIR", dir)
	if got, err := resolvePath("", "Journalator.lua"); err != nil || got != sv+"/Journalator.lua" {
		t.Errorf("default path = %s, %v", got, err)
	}
	os.MkdirAll(dir+"/WTF/Account/OTHER/SavedVariables", 0o755)
	os.WriteFile(dir+"/WTF/Account/OTHER/SavedVariables/Journalator.lua", nil, 0o644)
	if _, err := resolvePath(dir, "Journalator.lua"); err == nil {
		t.Error("two accounts: no error")
	}
}

func TestParseSince(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	for in, want := range map[string]time.Time{
		"2026-11-28":           time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC),
		"2026-11-28T10:00:00Z": time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC),
		"36h":                  now.Add(-36 * time.Hour),
		"7d":                   now.AddDate(0, 0, -7),
	} {
		got, err := parseSince(in, now)
		if err != nil || !got.Equal(want) {
			t.Errorf("parseSince(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	if _, err := parseSince("yesterday", now); err == nil {
		t.Error("parseSince(yesterday) succeeded")
	}
}

func TestMoney(t *testing.T) {
	for c, want := range map[int64]string{0: "0c", 5: "5c", 105: "1s 05c", 10203: "1g 02s 03c", -6595: "-65s 95c"} {
		if got := money(c); got != want {
			t.Errorf("money(%d) = %q, want %q", c, got, want)
		}
	}
}

func TestItemID(t *testing.T) {
	if id, ok := itemID("|cnIQ1:|Hitem:2589::::::::21:1490:::::::::|h[Linen Cloth]|h|r"); !ok || id != 2589 {
		t.Errorf("itemID = %d, %v", id, ok)
	}
	if _, ok := itemID("|Hbattlepet:1|h"); ok {
		t.Error("battle pet link gave an item id")
	}
}
