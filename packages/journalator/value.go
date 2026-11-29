package main

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
)

// Value is a decoded Lua value: nil, bool, int64, float64, string or *Table.
// Lua has one number type; whole numbers are kept as int64 and the rest as
// float64.
type Value = any

// Table is a Lua table. Keys are bool, int64, float64 (never a whole
// number, which is stored as int64, as Lua does) or string; nil values are
// absent.
type Table struct {
	order []any
	m     map[any]Value
}

func NewTable() *Table { return &Table{m: map[any]Value{}} }

// normKey maps a Lua key to its Go map key, folding whole floats into
// int64 as Lua folds 1.0 into 1.
func normKey(k Value) (any, error) {
	switch k := k.(type) {
	case nil:
		return nil, errors.New("table index is nil")
	case float64:
		if math.IsNaN(k) {
			return nil, errors.New("table index is NaN")
		}
		if k == math.Trunc(k) && math.Abs(k) < 1<<63 {
			return int64(k), nil
		}
		return k, nil
	case bool, int64, string, *Table:
		return k, nil
	}
	return nil, fmt.Errorf("unsupported key type %T", k)
}

// Set is t[k] = v.
func (t *Table) Set(k, v Value) error {
	nk, err := normKey(k)
	if err != nil {
		return err
	}
	if v == nil {
		if _, ok := t.m[nk]; ok {
			delete(t.m, nk)
			for i, o := range t.order {
				if o == nk {
					t.order = append(t.order[:i], t.order[i+1:]...)
					break
				}
			}
		}
		return nil
	}
	if _, ok := t.m[nk]; !ok {
		t.order = append(t.order, nk)
	}
	t.m[nk] = v
	return nil
}

// Get is t[k].
func (t *Table) Get(k Value) Value {
	nk, err := normKey(k)
	if err != nil {
		return nil
	}
	return t.m[nk]
}

// Len is the number of keys.
func (t *Table) Len() int { return len(t.m) }

// Keys returns the keys in insertion order.
func (t *Table) Keys() []any { return append([]any(nil), t.order...) }

// SortedKeys returns the keys with strings first (sorted), then numbers
// (ascending), then booleans: LibSerialize's stable order.
func (t *Table) SortedKeys() []any {
	keys := t.Keys()
	rank := func(k any) int {
		switch k.(type) {
		case string:
			return 0
		case int64, float64:
			return 1
		case bool:
			return 2
		}
		return 3
	}
	num := func(k any) float64 {
		switch k := k.(type) {
		case int64:
			return float64(k)
		case float64:
			return k
		}
		return 0
	}
	sort.SliceStable(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if ra, rb := rank(a), rank(b); ra != rb {
			return ra < rb
		}
		switch a := a.(type) {
		case string:
			return a < b.(string)
		case int64, float64:
			return num(a) < num(b)
		case bool:
			return !a && b.(bool)
		}
		return false
	})
	return keys
}

// ArrayLen returns n when the keys are exactly 1..n, and -1 otherwise. An
// empty table is an array of length 0.
func (t *Table) ArrayLen() int {
	n := len(t.m)
	for i := 1; i <= n; i++ {
		if _, ok := t.m[int64(i)]; !ok {
			return -1
		}
	}
	return n
}

// Array returns t[1..n] when t is an array, else nil.
func (t *Table) Array() []Value {
	n := t.ArrayLen()
	if n < 0 {
		return nil
	}
	out := make([]Value, n)
	for i := range out {
		out[i] = t.m[int64(i+1)]
	}
	return out
}

// keyString is how a key is written as a JSON object member name.
func keyString(k any) string {
	switch k := k.(type) {
	case string:
		return k
	case int64:
		return strconv.FormatInt(k, 10)
	case float64:
		return strconv.FormatFloat(k, 'g', -1, 64)
	case bool:
		return strconv.FormatBool(k)
	}
	return fmt.Sprint(k)
}

// toJSON converts a Value to plain Go values for encoding/json: an array
// table (keys 1..n, including the empty table) becomes a slice, any other
// table a map keyed by keyString. Non-finite floats become the strings
// "NaN", "Infinity" and "-Infinity". A table that contains itself is an
// error.
func toJSON(v Value) (any, error) {
	return toJSONPath(v, map[*Table]bool{})
}

func toJSONPath(v Value, path map[*Table]bool) (any, error) {
	switch v := v.(type) {
	case float64:
		switch {
		case math.IsNaN(v):
			return "NaN", nil
		case math.IsInf(v, 1):
			return "Infinity", nil
		case math.IsInf(v, -1):
			return "-Infinity", nil
		}
		return v, nil
	case *Table:
		if path[v] {
			return nil, errors.New("table contains itself")
		}
		path[v] = true
		defer delete(path, v)
		if arr := v.Array(); arr != nil || v.Len() == 0 {
			out := make([]any, len(arr))
			for i, x := range arr {
				j, err := toJSONPath(x, path)
				if err != nil {
					return nil, err
				}
				out[i] = j
			}
			return out, nil
		}
		out := make(map[string]any, v.Len())
		for _, k := range v.order {
			j, err := toJSONPath(v.m[k], path)
			if err != nil {
				return nil, err
			}
			out[keyString(k)] = j
		}
		return out, nil
	}
	return v, nil
}

// field helpers for reading log entries.

func getTable(t *Table, k string) *Table {
	if t == nil {
		return nil
	}
	x, _ := t.Get(k).(*Table)
	return x
}

func getString(t *Table, k string) string {
	if t == nil {
		return ""
	}
	s, _ := t.Get(k).(string)
	return s
}

// getInt reads a number field, truncating a fractional one.
func getInt(t *Table, k string) (int64, bool) {
	if t == nil {
		return 0, false
	}
	switch v := t.Get(k).(type) {
	case int64:
		return v, true
	case float64:
		return int64(v), true
	}
	return 0, false
}
