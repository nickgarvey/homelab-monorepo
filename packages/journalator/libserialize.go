package main

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Deserialize is LibSerialize:DeserializeValue (LibSerialize 1.x,
// serialization versions 1 and 2): it returns every value in the input.
//
// Each object starts with a type byte:
//
//	NNNN NNN1  a 7-bit non-negative integer
//	CCCC TT10  string/table/array/mixed (TT) with a 4-bit count (CCCC)
//	NNNN S100  a 12-bit integer, sign S, upper 8 bits in the next byte
//	TTTT T000  a 5-bit reader index (the tag* constants), then its payload
//
// Strings longer than two bytes and every table are remembered in order of
// appearance, so later STRINGREF/TABLEREF objects can name them by 1-based
// index.
func Deserialize(input []byte) ([]Value, error) {
	return deserialize(input, nil)
}

func deserialize(input []byte, seen map[int]int) ([]Value, error) {
	d := &deserializer{in: input, seen: seen}
	version, err := d.byte()
	if err != nil {
		return nil, err
	}
	if version > 2 {
		return nil, fmt.Errorf("unknown serialization version %d", version)
	}
	var out []Value
	for d.pos < len(d.in) {
		v, err := d.object()
		if err != nil {
			return nil, fmt.Errorf("at byte %d: %w", d.pos, err)
		}
		out = append(out, v)
	}
	return out, nil
}

// Reader indices of the TTTT T000 form.
const (
	tagNil = iota
	tagNum16Pos
	tagNum16Neg
	tagNum24Pos
	tagNum24Neg
	tagNum32Pos
	tagNum32Neg
	tagNum64Pos
	tagNum64Neg
	tagFloat
	tagFloatStrPos
	tagFloatStrNeg
	tagTrue
	tagFalse
	tagStr8
	tagStr16
	tagStr24
	tagTable8
	tagTable16
	tagTable24
	tagArray8
	tagArray16
	tagArray24
	tagMixed8
	tagMixed16
	tagMixed24
	tagStringRef8
	tagStringRef16
	tagStringRef24
	tagTableRef8
	tagTableRef16
	tagTableRef24
)

// Embedded-count types of the CCCC TT10 form.
const (
	embString = iota
	embTable
	embArray
	embMixed
)

var errShort = errors.New("input ends inside an object")

type deserializer struct {
	in         []byte
	pos        int
	stringRefs []string
	tableRefs  []*Table
	// seen, when not nil, counts the type bytes read by form: tagged
	// objects by reader index, and embedded ones as -1 (7-bit), -2 (12-bit)
	// and -10 - their embedded type.
	seen map[int]int
}

func (d *deserializer) bytes(n int) ([]byte, error) {
	if n < 0 || len(d.in)-d.pos < n {
		return nil, errShort
	}
	b := d.in[d.pos : d.pos+n]
	d.pos += n
	return b, nil
}

func (d *deserializer) byte() (int, error) {
	b, err := d.bytes(1)
	if err != nil {
		return 0, err
	}
	return int(b[0]), nil
}

// uint reads an n-byte big-endian unsigned integer (n is 1-4 or 7).
func (d *deserializer) uint(n int) (int64, error) {
	b, err := d.bytes(n)
	if err != nil {
		return 0, err
	}
	var v int64
	for _, c := range b {
		v = v<<8 | int64(c)
	}
	return v, nil
}

func (d *deserializer) object() (Value, error) {
	value, err := d.byte()
	if err != nil {
		return nil, err
	}
	if d.seen != nil {
		switch {
		case value%2 == 1:
			d.seen[-1]++
		case value%4 == 2:
			d.seen[-10-(value-2)/4%4]++
		case value%8 == 4:
			d.seen[-2]++
		default:
			d.seen[value/8]++
		}
	}
	switch {
	case value%2 == 1:
		return int64((value - 1) / 2), nil
	case value%4 == 2:
		typ := (value - 2) / 4
		count := typ / 4
		switch typ % 4 {
		case embString:
			return d.str(count)
		case embTable:
			return d.table(count, nil)
		case embArray:
			return d.array(count, nil)
		default:
			return d.mixed(int64(count%4+1), int64(count/4+1))
		}
	case value%8 == 4:
		hi, err := d.byte()
		if err != nil {
			return nil, err
		}
		packed := int64(hi*256 + value)
		if value%16 == 12 {
			return -(packed - 12) / 16, nil
		}
		return (packed - 4) / 16, nil
	}
	return d.tagged(value / 8)
}

func (d *deserializer) tagged(tag int) (Value, error) {
	widths := [...]int{1, 2, 3}
	switch tag {
	case tagNil:
		return nil, nil
	case tagNum16Pos, tagNum16Neg, tagNum24Pos, tagNum24Neg, tagNum32Pos, tagNum32Neg, tagNum64Pos, tagNum64Neg:
		n := [...]int{2, 3, 4, 7}[(tag-tagNum16Pos)/2]
		v, err := d.uint(n)
		if err != nil {
			return nil, err
		}
		if (tag-tagNum16Pos)%2 == 1 {
			v = -v
		}
		return v, nil
	case tagFloat:
		b, err := d.bytes(8)
		if err != nil {
			return nil, err
		}
		return stringToFloat(b), nil
	case tagFloatStrPos, tagFloatStrNeg:
		n, err := d.byte()
		if err != nil {
			return nil, err
		}
		b, err := d.bytes(n)
		if err != nil {
			return nil, err
		}
		f, err := luaToNumber(string(b))
		if err != nil {
			return nil, err
		}
		if tag == tagFloatStrNeg {
			f = -f
		}
		return f, nil
	case tagTrue:
		return true, nil
	case tagFalse:
		return false, nil
	case tagStr8, tagStr16, tagStr24:
		n, err := d.uint(widths[tag-tagStr8])
		if err != nil {
			return nil, err
		}
		return d.str(int(n))
	case tagTable8, tagTable16, tagTable24:
		n, err := d.uint(widths[tag-tagTable8])
		if err != nil {
			return nil, err
		}
		return d.table(int(n), nil)
	case tagArray8, tagArray16, tagArray24:
		n, err := d.uint(widths[tag-tagArray8])
		if err != nil {
			return nil, err
		}
		return d.array(int(n), nil)
	case tagMixed8, tagMixed16, tagMixed24:
		w := widths[tag-tagMixed8]
		a, err := d.uint(w)
		if err != nil {
			return nil, err
		}
		m, err := d.uint(w)
		if err != nil {
			return nil, err
		}
		return d.mixed(a, m)
	case tagStringRef8, tagStringRef16, tagStringRef24:
		i, err := d.uint(widths[tag-tagStringRef8])
		if err != nil {
			return nil, err
		}
		if i < 1 || i > int64(len(d.stringRefs)) {
			return nil, fmt.Errorf("string reference %d of %d", i, len(d.stringRefs))
		}
		return d.stringRefs[i-1], nil
	case tagTableRef8, tagTableRef16, tagTableRef24:
		i, err := d.uint(widths[tag-tagTableRef8])
		if err != nil {
			return nil, err
		}
		if i < 1 || i > int64(len(d.tableRefs)) {
			return nil, fmt.Errorf("table reference %d of %d", i, len(d.tableRefs))
		}
		return d.tableRefs[i-1], nil
	}
	return nil, fmt.Errorf("unknown type index %d", tag)
}

func (d *deserializer) str(n int) (Value, error) {
	b, err := d.bytes(n)
	if err != nil {
		return nil, err
	}
	s := string(b)
	if n > 2 {
		d.stringRefs = append(d.stringRefs, s)
	}
	return s, nil
}

// newTable allocates a table and records it for TABLEREF.
func (d *deserializer) newTable() *Table {
	t := NewTable()
	d.tableRefs = append(d.tableRefs, t)
	return t
}

func (d *deserializer) table(n int, t *Table) (*Table, error) {
	if t == nil {
		t = d.newTable()
	}
	for range n {
		k, err := d.object()
		if err != nil {
			return nil, err
		}
		v, err := d.object()
		if err != nil {
			return nil, err
		}
		if err := t.Set(k, v); err != nil {
			return nil, err
		}
	}
	return t, nil
}

func (d *deserializer) array(n int, t *Table) (*Table, error) {
	if t == nil {
		t = d.newTable()
	}
	for i := 1; i <= n; i++ {
		v, err := d.object()
		if err != nil {
			return nil, err
		}
		if err := t.Set(int64(i), v); err != nil {
			return nil, err
		}
	}
	return t, nil
}

func (d *deserializer) mixed(arrayCount, mapCount int64) (*Table, error) {
	t := d.newTable()
	if _, err := d.array(int(arrayCount), t); err != nil {
		return nil, err
	}
	return d.table(int(mapCount), t)
}

// stringToFloat is LibSerialize's StringToFloat: a big-endian IEEE 754
// double, with exponent 0 read as a normal number (LibSerialize writes
// subnormals as zero) and every NaN made the same NaN.
func stringToFloat(b []byte) float64 {
	sign := 1.0
	if b[0] > 0x7f {
		sign = -1
	}
	expo := int(b[0]&0x7f)<<4 | int(b[1]>>4)
	var mant uint64
	mant = uint64(b[1] & 0x0f)
	for _, c := range b[2:8] {
		mant = mant<<8 | uint64(c)
	}
	switch {
	case mant == 0 && expo == 0:
		return math.Copysign(0, sign)
	case expo == 0x7ff:
		if mant == 0 {
			return math.Inf(int(sign))
		}
		return math.NaN()
	}
	return sign * math.Ldexp(1+float64(mant)/4503599627370496.0, expo-0x3ff)
}

// luaToNumber is Lua's tonumber on a string, for the decimal and hex forms
// that tostring produces.
func luaToNumber(s string) (float64, error) {
	t := strings.TrimSpace(s)
	if h, ok := strings.CutPrefix(strings.ToLower(t), "0x"); ok {
		u, err := strconv.ParseUint(h, 16, 64)
		if err == nil {
			return float64(u), nil
		}
	}
	f, err := strconv.ParseFloat(t, 64)
	if err != nil {
		return 0, fmt.Errorf("float string %q is not a number", s)
	}
	return f, nil
}
