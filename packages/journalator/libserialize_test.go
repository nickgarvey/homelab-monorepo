package main

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func mustJSON(t *testing.T, v Value) string {
	t.Helper()
	j, err := toJSON(v)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(j)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func b(parts ...any) []byte {
	var out []byte
	for _, p := range parts {
		switch p := p.(type) {
		case int:
			out = append(out, byte(p))
		case string:
			out = append(out, p...)
		case []byte:
			out = append(out, p...)
		}
	}
	return out
}

func tag(n int) int { return n * 8 }

// Hand-built streams for every type byte, including the 24-bit forms that
// the Lua fixture does not reach.
func TestDeserializeTags(t *testing.T) {
	long := strings.Repeat("z", 70000)
	cases := []struct {
		name string
		in   []byte
		want string // JSON of the values
	}{
		{"embedded 7-bit", b(1, 0x01, 0xff), `[0,127]`},
		{"embedded 12-bit", b(1, 0x04|0x10, 0x00, 0x04|0x08|0xf0, 0xff), `[1,-4095]`},
		{"nil", b(1, tag(tagNil)), `[null]`},
		{"int16", b(1, tag(tagNum16Pos), 0x12, 0x34, tag(tagNum16Neg), 0x12, 0x34), `[4660,-4660]`},
		{"int24", b(1, tag(tagNum24Pos), 1, 0, 0, tag(tagNum24Neg), 1, 0, 0), `[65536,-65536]`},
		{"int32", b(1, tag(tagNum32Pos), 1, 0, 0, 0, tag(tagNum32Neg), 0xff, 0xff, 0xff, 0xff), `[16777216,-4294967295]`},
		{"int64", b(1, tag(tagNum64Pos), 0x20, 0, 0, 0, 0, 0, 0, tag(tagNum64Neg), 0, 0, 1, 0, 0, 0, 0), `[9007199254740992,-4294967296]`},
		{"float", b(1, tag(tagFloat), 0x40, 0x09, 0x21, 0xfb, 0x54, 0x44, 0x2d, 0x18), `[3.141592653589793]`},
		{"float zero", b(1, tag(tagFloat), 0x80, 0, 0, 0, 0, 0, 0, 0), `[-0]`},
		{"float inf", b(1, tag(tagFloat), 0xff, 0xf0, 0, 0, 0, 0, 0, 0), `["-Infinity"]`},
		{"float nan", b(1, tag(tagFloat), 0x7f, 0xf8, 0, 0, 0, 0, 0, 1), `["NaN"]`},
		// Exponent 0 is read as 2^-1023 * 1.mantissa, not as a subnormal.
		{"float exponent 0", b(1, tag(tagFloat), 0, 0x08, 0, 0, 0, 0, 0, 0), `[1.668805393880401e-308]`},
		{"float string", b(1, tag(tagFloatStrPos), 3, "0.5", tag(tagFloatStrNeg), 4, "2.25"), `[0.5,-2.25]`},
		{"bools", b(1, tag(tagTrue), tag(tagFalse)), `[true,false]`},
		{"embedded string", b(1, 3<<4|2, "abc"), `["abc"]`},
		{"str8", b(1, tag(tagStr8), 3, "xyz"), `["xyz"]`},
		{"str16", b(1, tag(tagStr16), 0, 4, "wxyz"), `["wxyz"]`},
		{"str24", b(1, tag(tagStr24), 1, 0x11, 0x70, long), `["` + long + `"]`},
		{"embedded table", b(1, 1<<4|1<<2|2, 1<<4|2, "k", 0x03), `[{"k":1}]`},
		{"table8", b(1, tag(tagTable8), 1, 1<<4|2, "k", 0x05), `[{"k":2}]`},
		{"table16", b(1, tag(tagTable16), 0, 1, 1<<4|2, "k", 0x07), `[{"k":3}]`},
		{"table24", b(1, tag(tagTable24), 0, 0, 1, 1<<4|2, "k", 0x09), `[{"k":4}]`},
		{"embedded array", b(1, 2<<4|2<<2|2, 0x03, 0x05), `[[1,2]]`},
		{"array8", b(1, tag(tagArray8), 1, 0x03), `[[1]]`},
		{"array16", b(1, tag(tagArray16), 0, 1, 0x03), `[[1]]`},
		{"array24", b(1, tag(tagArray24), 0, 0, 1, 0x03), `[[1]]`},
		// Embedded mixed: low 2 bits of the count are arrayCount-1, high 2 mapCount-1.
		{"embedded mixed", b(1, (1<<2|0)<<4|3<<2|2, 0x0b, 1<<4|2, "a", 0x03, 1<<4|2, "b", 0x05), `[{"1":5,"a":1,"b":2}]`},
		{"mixed8", b(1, tag(tagMixed8), 1, 1, 0x0b, 1<<4|2, "a", 0x03), `[{"1":5,"a":1}]`},
		{"mixed16", b(1, tag(tagMixed16), 0, 1, 0, 1, 0x0b, 1<<4|2, "a", 0x03), `[{"1":5,"a":1}]`},
		{"mixed24", b(1, tag(tagMixed24), 0, 0, 1, 0, 0, 1, 0x0b, 1<<4|2, "a", 0x03), `[{"1":5,"a":1}]`},
		// Strings of up to two bytes are not remembered: ref 1 is "abc".
		{"string refs", b(1, 2<<4|2, "ab", 3<<4|2, "abc", tag(tagStringRef8), 1, tag(tagStringRef16), 0, 1, tag(tagStringRef24), 0, 0, 1),
			`["ab","abc","abc","abc","abc"]`},
		{"table refs", b(1, 2<<4|2<<2|2, tag(tagTableRef8), 1, 1<<4|2<<2|2, 0x03, tag(tagTableRef16), 0, 2, tag(tagTableRef24), 0, 0, 1), ""},
		{"map nil value", b(1, 1<<4|1<<2|2, 1<<4|2, "k", tag(tagNil)), `[[]]`},
		{"version 2", b(2, 0x03), `[1]`},
		{"no values", b(1), `[]`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			vals, err := Deserialize(c.in)
			if err != nil {
				t.Fatal(err)
			}
			if c.name == "table refs" {
				// The ref returns the very table that was read: a table
				// containing itself cannot be printed, so check identity.
				outer := vals[0].(*Table)
				inner := outer.Get(int64(2)).(*Table)
				if outer.Get(int64(1)) != outer || vals[1] != inner || vals[2] != outer || inner.Get(int64(1)) != int64(1) {
					t.Fatalf("table refs resolved wrongly: %#v", vals)
				}
				return
			}
			if got := mustJSON(t, tableOf(vals)); got != c.want {
				t.Errorf("got %s, want %s", got, c.want)
			}
		})
	}
}

// tableOf wraps values in an array table for printing, keeping nils.
func tableOf(vals []Value) []any {
	out := make([]any, len(vals))
	for i, v := range vals {
		j, _ := toJSON(v)
		out[i] = j
	}
	return out
}

func TestDeserializeErrors(t *testing.T) {
	for name, in := range map[string][]byte{
		"empty":        {},
		"version 3":    b(3),
		"short int":    b(1, tag(tagNum32Pos), 1, 2),
		"short string": b(1, tag(tagStr8), 5, "ab"),
		"bad ref":      b(1, tag(tagStringRef8), 1),
		"bad tableref": b(1, tag(tagTableRef8), 9),
		"nil key":      b(1, 1<<4|1<<2|2, tag(tagNil), 0x03),
		"nan key":      b(1, 1<<4|1<<2|2, tag(tagFloat), 0x7f, 0xf8, 0, 0, 0, 0, 0, 0, 0x03),
		"bad float":    b(1, tag(tagFloatStrPos), 1, "x"),
	} {
		if _, err := Deserialize(in); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestStringToFloat(t *testing.T) {
	bits := func(f float64) []byte {
		u := math.Float64bits(f)
		out := make([]byte, 8)
		for i := range out {
			out[i] = byte(u >> (56 - 8*i))
		}
		return out
	}
	for _, f := range []float64{1, -1, 0.1, 1e300, -1e-300, math.MaxFloat64, math.Inf(1)} {
		if got := stringToFloat(bits(f)); got != f {
			t.Errorf("stringToFloat(%v) = %v", f, got)
		}
	}
}
