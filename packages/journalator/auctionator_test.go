package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

const aucFixture = "testdata/Auctionator.lua"

// TestCBORTypes decodes cbor-types.hex and compares it with the JSON that
// make-auctionator-fixture.lua wrote from LibCBOR's decoding of it.
func TestCBORTypes(t *testing.T) {
	h, err := os.ReadFile("testdata/cbor-types.hex")
	if err != nil {
		t.Fatal(err)
	}
	b, err := hex.DecodeString(strings.TrimSpace(string(h)))
	if err != nil {
		t.Fatal(err)
	}
	v, err := decodeCBOR(b)
	if err != nil {
		t.Fatal(err)
	}
	j, err := toJSON(v)
	if err != nil {
		t.Fatal(err)
	}
	gotJSON, _ := json.Marshal(j)
	wantJSON, err := os.ReadFile("testdata/cbor-types.json")
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	json.Unmarshal(gotJSON, &got)
	if err := json.Unmarshal(wantJSON, &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("decoded CBOR differs from cbor-types.json\ngot:  %s\nwant: %s", gotJSON, wantJSON)
	}
}

func TestCBORErrors(t *testing.T) {
	for _, in := range []string{
		"",       // nothing
		"19ff",   // uint16 cut short
		"6261",   // text string cut short
		"a201",   // map cut short
		"0101",   // a second item
		"ff",     // a lone break
		"82ff",   // break in a definite array
		"bf01ff", // break after a map key
		"5f01ff", // integer chunk in an indefinite string
		"1c",     // reserved additional information
		"a1f601", // nil map key
	} {
		b, _ := hex.DecodeString(in)
		if v, err := decodeCBOR(b); err == nil {
			t.Errorf("decodeCBOR(%s) = %#v, want an error", in, v)
		}
	}
}

// TestAuctionatorDecode compares each item record LoadAuctionator decodes
// from the fixture with the record as LibCBOR decoded it.
func TestAuctionatorDecode(t *testing.T) {
	f, err := LoadAuctionator(aucFixture)
	if err != nil {
		t.Fatal(err)
	}
	days := func(m map[int64]int64) map[string]int64 {
		out := make(map[string]int64, len(m))
		for d, v := range m {
			out[strconv.FormatInt(d, 10)] = v
		}
		return out
	}
	var out bytes.Buffer
	for _, r := range f.Realms {
		for _, it := range r.Items {
			rec := map[string]any{"realm": r.Name, "key": it.Key,
				"a": days(it.Available), "h": days(it.High), "l": days(it.Low)}
			if it.HasMin {
				rec["m"] = it.Min
			}
			if err := writeJSONLine(&out, rec); err != nil {
				t.Fatal(err)
			}
		}
	}
	want, err := os.ReadFile("testdata/Auctionator.expected.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	project := func(lines []any) []string {
		var out []string
		for _, l := range lines {
			m := l.(map[string]any)
			p := map[string]any{}
			for _, k := range []string{"realm", "key", "m", "a", "h", "l"} {
				if v, ok := m[k]; ok {
					p[k] = v
				}
			}
			b, _ := json.Marshal(p)
			out = append(out, string(b))
		}
		sort.Strings(out)
		return out
	}
	got, exp := project(jsonLines(t, out.String())), project(jsonLines(t, string(want)))
	if !reflect.DeepEqual(got, exp) {
		t.Errorf("decoded records differ from Auctionator.expected.jsonl\ngot:\n%s\nwant:\n%s",
			strings.Join(got, "\n"), strings.Join(exp, "\n"))
	}
}

func aucRun(t *testing.T, args ...string) []map[string]any {
	t.Helper()
	var out bytes.Buffer
	if err := runAuctionator(args, &out, time.Date(2026, 11, 29, 12, 0, 0, 0, time.Local)); err != nil {
		t.Fatal(err)
	}
	var lines []map[string]any
	for _, l := range jsonLines(t, out.String()) {
		lines = append(lines, l.(map[string]any))
	}
	return lines
}

func TestAuctionatorPrices(t *testing.T) {
	lines := aucRun(t, "prices", "--items", "10560,15520,2589", aucFixture)
	if len(lines) != 6 {
		t.Fatalf("%d lines, want 6: %v", len(lines), lines)
	}
	want := []map[string]any{
		{"realm": "Test Alliance", "key": "10560", "item_id": 10560.0, "last_min": 2394.0,
			"last_min_text": "23s 94c", "last_seen_day": 2524.0, "last_seen_date": "2026-11-29",
			"day": 2524.0, "date": "2026-11-29", "available": 818.0, "low": 2394.0, "low_text": "23s 94c",
			"high": 2394.0, "high_text": "23s 94c"},
		{"realm": "Test Alliance", "key": "gr:15520:of Nature Protection", "item_id": 15520.0,
			"suffix": "of Nature Protection", "last_min": 2048.0, "last_min_text": "20s 48c",
			"last_seen_day": 2524.0, "last_seen_date": "2026-11-29", "day": 2524.0, "date": "2026-11-29",
			"available": 2.0, "low": 3389.0, "low_text": "33s 89c", "high": 3389.0, "high_text": "33s 89c"},
		{"realm": "Test Horde", "key": "2589", "item_id": 2589.0, "last_min": 500.0, "last_min_text": "5s 00c",
			"last_seen_day": 2524.0, "last_seen_date": "2026-11-29", "day": 2524.0, "date": "2026-11-29",
			"available": 20.0, "low": 500.0, "low_text": "5s 00c", "high": 600.0, "high_text": "6s 00c"},
		// A realm in Auctionator 358's parts format, with a suffix index.
		{"realm": "Test Parts", "key": "10560", "item_id": 10560.0, "last_min": 2500.0,
			"last_min_text": "25s 00c", "last_seen_day": 2526.0, "last_seen_date": "2026-12-01",
			"day": 2526.0, "date": "2026-12-01", "available": 5.0, "low": 2500.0, "low_text": "25s 00c",
			"high": 2500.0, "high_text": "25s 00c"},
		{"realm": "Test Parts", "key": "2589", "item_id": 2589.0, "last_min": 480.0,
			"last_min_text": "4s 80c", "last_seen_day": 2526.0, "last_seen_date": "2026-12-01",
			"day": 2526.0, "date": "2026-12-01", "available": 11.0, "low": 480.0, "low_text": "4s 80c",
			"high": 480.0, "high_text": "4s 80c"},
		{"realm": "Test Parts", "key": "gr:15520:28", "item_id": 15520.0, "suffix": "of Nature Protection",
			"suffix_index": 28.0, "last_min": 4100.0, "last_min_text": "41s 00c", "last_seen_day": 2526.0,
			"last_seen_date": "2026-12-01", "day": 2526.0, "date": "2026-12-01", "available": 1.0,
			"low": 4100.0, "low_text": "41s 00c", "high": 4100.0, "high_text": "41s 00c"},
	}
	for i := range want {
		if !reflect.DeepEqual(lines[i], want[i]) {
			t.Errorf("line %d:\ngot:  %v\nwant: %v", i, lines[i], want[i])
		}
	}

	// An older day, by number and by date, and only items seen on it.
	for _, day := range []string{"2522", "2026-11-27"} {
		lines = aucRun(t, "prices", "--realm", "test alliance", "--day", day, aucFixture)
		if len(lines) != 1 || lines[0]["key"] != "10560" {
			t.Fatalf("--day %s: %v", day, lines)
		}
		if lines[0]["low"] != 2765.0 || lines[0]["high"] != 3554.0 || lines[0]["available"] != 408.0 {
			t.Errorf("--day %s: %v", day, lines[0])
		}
		// 9061 has an available count on 2522 but no price, so it is left out.
	}
	lines = aucRun(t, "prices", "--day", "today", "--items", "g:12345:200,p:39", aucFixture)
	if len(lines) != 1 || lines[0]["key"] != "p:39" || lines[0]["pet_species"] != 39.0 {
		t.Errorf("--day today: %v", lines)
	}
}

func TestAuctionatorHistory(t *testing.T) {
	lines := aucRun(t, "history", "--realm", "Test Alliance", "10560", aucFixture)
	if len(lines) != 2 || lines[0]["day"] != 2524.0 || lines[1]["day"] != 2522.0 ||
		lines[1]["low"] != 2765.0 || lines[1]["date"] != "2026-11-27" {
		t.Errorf("history: %v", lines)
	}
	if err := runAuctionator([]string{"history", "424242", aucFixture}, &bytes.Buffer{}, time.Now()); err == nil {
		t.Error("history of a missing item: no error")
	}
}

func TestAuctionatorScanInfo(t *testing.T) {
	var out bytes.Buffer
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.Local)
	if err := runAuctionator([]string{"scan-info", aucFixture}, &out, now); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"today      scan day 2524 (2026-11-29)",
		"db version 8",
		"Test Alliance                  7  2524 (2026-11-29)    6",
		"Test Horde                     2  2524 (2026-11-29)    2",
		"Test Parts                     5  2526 (2026-12-01)    3",
		"Test Plain Parts               1  2524 (2026-11-29)    1",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("scan-info lacks %q:\n%s", want, out.String())
		}
	}
	if err := runAuctionator([]string{"scan-info", "--realm", "Nowhere", aucFixture}, &out, now); err == nil {
		t.Error("unknown realm: no error")
	}
}

func TestParseItemKey(t *testing.T) {
	cases := map[string]ItemKey{
		"10560":                         {Key: "10560", ItemID: 10560},
		"gr:15520:of Nature Protection": {Key: "gr:15520:of Nature Protection", ItemID: 15520, Suffix: "of Nature Protection"},
		"gr:15520:28":                   {Key: "gr:15520:28", ItemID: 15520, Suffix: "of Nature Protection", SuffixIndex: 28},
		"gr:4562:14":                    {Key: "gr:4562:14", ItemID: 4562, Suffix: "of Intellect", SuffixIndex: 14},
		"gr:4562:99":                    {Key: "gr:4562:99", ItemID: 4562, Suffix: "#99", SuffixIndex: 99},
		"g:12345:200":                   {Key: "g:12345:200", ItemID: 12345, ItemLevel: 200},
		"p:39":                          {Key: "p:39", PetSpecies: 39},
		"version":                       {Key: "version"},
	}
	for in, want := range cases {
		if got := ParseItemKey(in); got != want {
			t.Errorf("ParseItemKey(%q) = %+v, want %+v", in, got, want)
		}
	}
}

func TestScanDays(t *testing.T) {
	if got := scanDate(2524); got != "2026-11-29" {
		t.Errorf("scanDate(2524) = %s", got)
	}
	if got := scanDate(0); got != "2020-01-01" {
		t.Errorf("scanDate(0) = %s", got)
	}
	if got := dayOfDate(time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)); got != 2524 {
		t.Errorf("dayOfDate = %d", got)
	}
	for _, at := range []time.Time{
		time.Date(2026, 11, 29, 1, 30, 0, 0, time.Local),
		time.Date(2026, 11, 29, 22, 30, 0, 0, time.Local),
	} {
		if got := scanDay(at); got != 2524 {
			t.Errorf("scanDay(%v) = %d", at, got)
		}
	}
	if got := scanDay(time.Date(2026, 11, 28, 22, 30, 0, 0, time.Local)); got != 2523 {
		t.Errorf("scanDay before midnight = %d", got)
	}
}

// TestDecodeRealmLooseItems: items saved beside a parts table's parts are
// read too, merged with the parts' record of the same item.
func TestDecodeRealmLooseItems(t *testing.T) {
	tbl := func(kv ...any) *Table {
		out := NewTable()
		for i := 0; i < len(kv); i += 2 {
			if err := out.Set(kv[i], kv[i+1]); err != nil {
				t.Fatal(err)
			}
		}
		return out
	}
	part := tbl("version", int64(2),
		"1", tbl("m", int64(10), "h", tbl("5", int64(10))),
		"2", tbl("m", int64(20), "h", tbl("4", int64(20)), "l", tbl("4", int64(18))))
	realm := tbl(int64(1), part, "serialized", true,
		"2", tbl("m", int64(25), "h", tbl("4", int64(19), "6", int64(25)), "l", tbl("4", int64(17)), "a", tbl("6", int64(3))),
		"4", tbl("m", int64(40), "h", tbl("6", int64(40))))
	r, err := decodeRealm("PvP Neutral", realm)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]ItemPrices{}
	var keys []string
	for _, p := range r.Items {
		got[p.Key] = p
		keys = append(keys, p.Key)
	}
	if want := []string{"1", "2", "4"}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("keys %v, want %v", keys, want)
	}
	two := got["2"]
	if two.Min != 25 || two.High[4] != 20 || two.High[6] != 25 || two.Low[4] != 17 || two.Available[6] != 3 {
		t.Errorf("merged item 2 = %+v", two)
	}
	if got["4"].Min != 40 || got["1"].Min != 10 {
		t.Errorf("items 1, 4 = %+v, %+v", got["1"], got["4"])
	}
}
