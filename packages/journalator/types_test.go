package main

import (
	"bytes"
	"compress/flate"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"testing"
)

// TestFixtureTypes decodes testdata/types.txt, which make-fixture.lua wrote
// with the addon's LibSerialize and LibDeflate, and checks it against the
// same values built here.
func TestFixtureTypes(t *testing.T) {
	enc, err := os.ReadFile("testdata/types.txt")
	if err != nil {
		t.Fatal(err)
	}
	vals, err := unarchive(string(enc))
	if err != nil {
		t.Fatal(err)
	}
	if len(vals) != 5 || vals[1] != nil || vals[2] != true || vals[3] != int64(-5) || vals[4] != "tail" {
		t.Fatalf("top-level values: %#v", vals[1:])
	}
	got := vals[0].(*Table)

	arr := func(vs ...Value) *Table {
		tb := NewTable()
		for i, v := range vs {
			tb.Set(int64(i+1), v)
		}
		return tb
	}
	seq := func(n int, f func(i int) Value) *Table {
		tb := NewTable()
		for i := 1; i <= n; i++ {
			tb.Set(int64(i), f(i))
		}
		return tb
	}
	ident := func(i int) Value { return int64(i) }
	mapN := func(n int) *Table {
		tb := NewTable()
		for i := 1; i <= n; i++ {
			tb.Set(fmt.Sprintf("k%d", i), int64(i))
		}
		return tb
	}
	mixed := func(a, m int) *Table {
		tb := seq(a, ident)
		for i := 1; i <= m; i++ {
			tb.Set(fmt.Sprintf("m%d", i), int64(-i))
		}
		return tb
	}
	obj := func(kv ...Value) *Table {
		tb := NewTable()
		for i := 0; i < len(kv); i += 2 {
			tb.Set(kv[i], kv[i+1])
		}
		return tb
	}
	p53 := int64(1) << 53
	shared := obj("shared", true)
	want := obj(
		"ints", arr(int64(0), int64(1), int64(127), int64(128), int64(-1), int64(-4095), int64(4095),
			int64(4096), int64(-4096), int64(65535), int64(65536), int64(-65536),
			int64(16777215), int64(16777216), int64(-16777216), int64(4294967295),
			int64(4294967296), int64(-4294967296), p53, -p53),
		"floats", arr(0.5, -0.25, 1.5e-5, math.Pi, -1.2345e-300, math.Inf(1), math.Inf(-1), 123456.789),
		"bools", arr(true, false),
		"strings", arr("", "ab", "abc", strings.Repeat("s", 15), strings.Repeat("m", 16),
			strings.Repeat("l", 300), strings.Repeat("x", 70000)),
		"maps", obj("small", mapN(15), "m8", mapN(20), "m16", mapN(300)),
		"arrays", obj("small", seq(15, ident), "a8", seq(20, ident), "a16", seq(300, ident),
			"a24", seq(70000, func(i int) Value { return int64(i % 100) })),
		"mixed", obj("small", mixed(4, 4), "m8", mixed(10, 10), "m16", mixed(300, 2)),
		"strrefs", seq(600, func(i int) Value { return fmt.Sprintf("str%03d", (i-1)%300) }),
		"tablerefs", seq(302, func(i int) Value {
			switch i {
			case 301:
				return arr(int64(1))
			case 302:
				return arr(int64(300))
			}
			return arr(int64(i))
		}),
		"holes", obj(int64(1), int64(1), int64(3), int64(3)),
		"keys", obj(1.5, "float", true, "bool", int64(-7), "negative", int64(100000), "big"),
		"shared1", shared,
		"shared2", shared,
	)
	if g, w := mustJSON(t, got), mustJSON(t, want); g != w {
		for _, k := range want.Keys() {
			if a, b := mustJSON(t, got.Get(k)), mustJSON(t, want.Get(k)); a != b {
				t.Errorf("%v: got %.200s, want %.200s", k, a, b)
			}
		}
		t.Fatal("decoded fixture differs")
	}
	if got.Get("shared1") != got.Get("shared2") {
		t.Error("shared1 and shared2 are not the same table")
	}
	refs := getTable(got, "tablerefs")
	if refs.Get(int64(301)) != refs.Get(int64(1)) || refs.Get(int64(302)) != refs.Get(int64(300)) {
		t.Error("table refs did not resolve to the earlier tables")
	}
}

// TestFixtureCoverage checks that types.txt reaches every type byte the
// encoder writes for data of this size; the 24-bit table, mixed and ref
// forms are covered by TestDeserializeTags instead.
func TestFixtureCoverage(t *testing.T) {
	enc, err := os.ReadFile("testdata/types.txt")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := decodeForPrint(strings.TrimSpace(string(enc)))
	if err != nil {
		t.Fatal(err)
	}
	serialized, err := io.ReadAll(flate.NewReader(bytes.NewReader(raw)))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[int]int{}
	if _, err := deserialize(serialized, seen); err != nil {
		t.Fatal(err)
	}
	want := map[int]string{
		-1: "7-bit int", -2: "12-bit int",
		-10 - embString: "embedded string", -10 - embTable: "embedded table",
		-10 - embArray: "embedded array", -10 - embMixed: "embedded mixed",
		tagNil: "NIL", tagNum16Pos: "NUM_16_POS", tagNum16Neg: "NUM_16_NEG",
		tagNum24Pos: "NUM_24_POS", tagNum24Neg: "NUM_24_NEG", tagNum32Pos: "NUM_32_POS",
		tagNum32Neg: "NUM_32_NEG", tagNum64Pos: "NUM_64_POS", tagNum64Neg: "NUM_64_NEG",
		tagFloat: "NUM_FLOAT", tagFloatStrPos: "NUM_FLOATSTR_POS", tagFloatStrNeg: "NUM_FLOATSTR_NEG",
		tagTrue: "BOOL_T", tagFalse: "BOOL_F",
		tagStr8: "STR_8", tagStr16: "STR_16", tagStr24: "STR_24",
		tagTable8: "TABLE_8", tagTable16: "TABLE_16",
		tagArray8: "ARRAY_8", tagArray16: "ARRAY_16", tagArray24: "ARRAY_24",
		tagMixed8: "MIXED_8", tagMixed16: "MIXED_16",
		tagStringRef8: "STRINGREF_8", tagStringRef16: "STRINGREF_16",
		tagTableRef8: "TABLEREF_8", tagTableRef16: "TABLEREF_16",
	}
	for k, name := range want {
		if seen[k] == 0 {
			t.Errorf("types.txt has no %s", name)
		}
	}
}
