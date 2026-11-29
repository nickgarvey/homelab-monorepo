package main

import (
	"errors"
	"fmt"
	"math"
)

// decodeCBOR decodes one CBOR item (RFC 8949) into a Value, the way
// Auctionator's LibCBOR reads it:
//   - byte strings and text strings both become Lua strings;
//   - an array becomes a table with keys 1..n, a map a table with its keys;
//   - integers become int64 (float64 when they do not fit);
//   - false, true and half, single and double floats keep their values;
//     every other simple value (null, undefined, unassigned) is nil;
//   - a tagged item is nil: LibCBOR registers no tag decoders.
//
// Lengths may be definite or indefinite. A nil value leaves its map key or
// array slot out, as assigning nil does in Lua.
func decodeCBOR(b []byte) (Value, error) {
	d := &cborDecoder{b: b}
	v, err := d.item()
	if err != nil {
		return nil, err
	}
	if v == cborBreak {
		return nil, d.errorf("unexpected break")
	}
	if d.pos != len(d.b) {
		return nil, d.errorf("%d bytes after the item", len(d.b)-d.pos)
	}
	return v, nil
}

type cborDecoder struct {
	b   []byte
	pos int
}

type breakMarker struct{}

// cborBreak is what item returns for the 0xff that ends an indefinite-length
// item.
var cborBreak = breakMarker{}

var errCBORShort = errors.New("CBOR data ends early")

func (d *cborDecoder) errorf(format string, args ...any) error {
	return fmt.Errorf("CBOR at byte %d: %s", d.pos, fmt.Sprintf(format, args...))
}

func (d *cborDecoder) take(n uint64) ([]byte, error) {
	if n > uint64(len(d.b)-d.pos) {
		return nil, errCBORShort
	}
	s := d.b[d.pos : d.pos+int(n)]
	d.pos += int(n)
	return s, nil
}

// arg reads the argument that follows an initial byte's low five bits.
// indefinite is set for 31.
func (d *cborDecoder) arg(info byte) (n uint64, indefinite bool, err error) {
	switch {
	case info < 24:
		return uint64(info), false, nil
	case info <= 27:
		s, err := d.take(1 << (info - 24))
		if err != nil {
			return 0, false, err
		}
		for _, c := range s {
			n = n<<8 | uint64(c)
		}
		return n, false, nil
	case info == 31:
		return 0, true, nil
	}
	return 0, false, d.errorf("reserved additional information %d", info)
}

func (d *cborDecoder) item() (Value, error) {
	if d.pos >= len(d.b) {
		return nil, errCBORShort
	}
	ib := d.b[d.pos]
	d.pos++
	major, info := ib>>5, ib&31
	if major == 7 {
		return d.simple(info)
	}
	n, indefinite, err := d.arg(info)
	if err != nil {
		return nil, err
	}
	switch major {
	case 0:
		if n < 1<<63 {
			return int64(n), nil
		}
		return float64(n), nil
	case 1:
		if n < 1<<63 {
			return -1 - int64(n), nil
		}
		return -1 - float64(n), nil
	case 2, 3:
		if !indefinite {
			s, err := d.take(n)
			return string(s), err
		}
		var out []byte
		for {
			v, err := d.item()
			if err != nil {
				return nil, err
			}
			if v == cborBreak {
				return string(out), nil
			}
			s, ok := v.(string)
			if !ok {
				return nil, d.errorf("indefinite string has a %T chunk", v)
			}
			out = append(out, s...)
		}
	case 4:
		t := NewTable()
		for i := int64(1); indefinite || uint64(i) <= n; i++ {
			v, err := d.item()
			if err != nil {
				return nil, err
			}
			if v == cborBreak {
				if !indefinite {
					return nil, d.errorf("unexpected break")
				}
				break
			}
			if err := t.Set(i, v); err != nil {
				return nil, d.errorf("%v", err)
			}
		}
		return t, nil
	case 5:
		t := NewTable()
		for i := uint64(0); indefinite || i < n; i++ {
			k, err := d.item()
			if err != nil {
				return nil, err
			}
			if k == cborBreak {
				if !indefinite {
					return nil, d.errorf("unexpected break")
				}
				break
			}
			v, err := d.item()
			if err != nil {
				return nil, err
			}
			if v == cborBreak {
				return nil, d.errorf("break after a map key")
			}
			if err := t.Set(k, v); err != nil {
				return nil, d.errorf("map key: %v", err)
			}
		}
		return t, nil
	case 6:
		if indefinite {
			return nil, d.errorf("indefinite tag")
		}
		if _, err := d.item(); err != nil {
			return nil, err
		}
		return nil, nil
	}
	return nil, d.errorf("major type %d", major)
}

func (d *cborDecoder) simple(info byte) (Value, error) {
	switch info {
	case 20:
		return false, nil
	case 21:
		return true, nil
	case 24:
		_, err := d.take(1)
		return nil, err
	case 25:
		s, err := d.take(2)
		if err != nil {
			return nil, err
		}
		return number(halfFloat(uint16(s[0])<<8 | uint16(s[1]))), nil
	case 26:
		s, err := d.take(4)
		if err != nil {
			return nil, err
		}
		u := uint32(s[0])<<24 | uint32(s[1])<<16 | uint32(s[2])<<8 | uint32(s[3])
		return number(float64(math.Float32frombits(u))), nil
	case 27:
		s, err := d.take(8)
		if err != nil {
			return nil, err
		}
		var u uint64
		for _, c := range s {
			u = u<<8 | uint64(c)
		}
		return number(math.Float64frombits(u)), nil
	case 28, 29, 30:
		return nil, d.errorf("reserved simple value %d", info)
	case 31:
		return cborBreak, nil
	}
	return nil, nil // null, undefined and unassigned simple values
}

func halfFloat(h uint16) float64 {
	sign := 1.0
	if h&0x8000 != 0 {
		sign = -1
	}
	exp, frac := int(h>>10&0x1f), float64(h&0x3ff)
	switch exp {
	case 0:
		return sign * math.Ldexp(frac, -24)
	case 31:
		if frac == 0 {
			return sign * math.Inf(1)
		}
		return math.NaN()
	}
	return sign * math.Ldexp(frac+1024, exp-25)
}

// number keeps whole floats as int64, as the Lua parser does.
func number(f float64) Value {
	if f == math.Trunc(f) && math.Abs(f) < 1<<53 {
		return int64(f)
	}
	return f
}
