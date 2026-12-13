package main

import (
	"math"
	"testing"
)

func TestParseLuaValue(t *testing.T) {
	cases := []struct{ in, want string }{
		{`nil`, `null`},
		{`true`, `true`},
		{`false`, `false`},
		{`42`, `42`},
		{`-7`, `-7`},
		{`1.5`, `1.5`},
		{`-2.5e3`, `-2500`},
		{`0x1F`, `31`},
		{`"a\"b\\c\n\t\65\066\x43"`, `"a\"b\\c\n\tABC"`},
		{`'it''s'`, ``}, // two strings in a row is not one value
		{`'single "quoted"'`, `"single \"quoted\""`},
		{"[[long\nstring]]", `"long\nstring"`},
		{"[==[\nwith ]] inside]==]", `"with ]] inside"`},
		{`"\195\169"`, `"é"`},
		{`{}`, `[]`},
		{`{1, 2, 3,}`, `[1,2,3]`},
		{"{\n\"a\", -- [1]\n\"b\", -- [2]\n}", `["a","b"]`},
		{`{["k"] = 1, x = "y"; [3] = true}`, `{"3":true,"k":1,"x":"y"}`},
		{`{[1] = "a", [2] = "b"}`, `["a","b"]`},
		{`{"a", [5] = "e", "b"}`, `{"1":"a","2":"b","5":"e"}`},
		{`{[1.5] = 1, [true] = 2}`, `{"1.5":1,"true":2}`},
		{`{["n"] = nil, ["m"] = 1}`, `{"m":1}`},
		{`{ nested = { deeper = { 1 } } }`, `{"nested":{"deeper":[1]}}`},
		{"--[[ block\ncomment ]] 5", `5`},
		{`math.huge`, `"Infinity"`},
		{`-math.huge`, `"-Infinity"`},
	}
	for _, c := range cases {
		v, err := ParseLuaValue(c.in)
		if c.want == "" {
			if err == nil {
				t.Errorf("ParseLuaValue(%q) succeeded", c.in)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseLuaValue(%q): %v", c.in, err)
			continue
		}
		if got := mustJSON(t, v); got != c.want {
			t.Errorf("ParseLuaValue(%q) = %s, want %s", c.in, got, c.want)
		}
	}
}

func TestParseLuaErrors(t *testing.T) {
	for _, in := range []string{`{`, `{1 2}`, `"unterminated`, "\"new\nline\"", `{[nil] = 1}`, `foo`, `{["a"] 1}`, `"\300"`} {
		if _, err := ParseLuaValue(in); err == nil {
			t.Errorf("ParseLuaValue(%q) succeeded", in)
		}
	}
}

func TestParseSavedVariables(t *testing.T) {
	g, err := ParseSavedVariables("\ufeff\nA = {\n[\"x\"] = 1,\n}\nB = nil\nC = \"s\";\nD = -0.5\n")
	if err != nil {
		t.Fatal(err)
	}
	if mustJSON(t, g["A"]) != `{"x":1}` || g["B"] != nil || g["C"] != "s" || g["D"] != -0.5 {
		t.Errorf("globals: %#v", g)
	}
	if _, ok := g["B"]; !ok {
		t.Error("B = nil is missing")
	}
	if v, _ := ParseLuaValue("-math.huge"); v != math.Inf(-1) {
		t.Errorf("-math.huge = %v", v)
	}
}
