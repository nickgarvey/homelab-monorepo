// Package fdb decodes forever-db's master database (forever.json, published
// gzipped as the release asset forever.json.gz) into one Parquet table per
// table of the dump.
//
// The dump is one JSON object of tables. Each table is an object keyed by an
// id ("3712", or "c123"/"o45" for creatures and objects), and its values are
// positional arrays or small nested lists. The column meanings in tables.go
// are forever-db's own (see there for the pinned commit).
//
// Nothing is dropped silently:
//   - a table without a column map is written as (key, value) rows, the value
//     as raw JSON (rawTable);
//   - a value past the known columns, or one that does not fit its column's
//     type, goes into the row's extra column as JSON ({"<position>": value});
//   - an entry whose key or shape does not fit at all is counted in Skipped.
package fdb

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/parquet-go/parquet-go"
)

// MaxJSON caps the decompressed dump; the release of 2026-11-29 is 82 MB.
const MaxJSON = 1 << 30

// JSON is raw JSON text, stored as a Parquet string (DuckDB: json(col)).
type JSON string

func (j *JSON) UnmarshalJSON(b []byte) error {
	*j = JSON(b)
	return nil
}

// Dump is a decompressed, parsed release.
type Dump struct {
	Build  string                     // meta.build, the build date (YYYY-MM-DD)
	Hash   string                     // meta.hash, forever-db's hash of the data
	Tables map[string]json.RawMessage // every top-level table, meta included
}

// Open gunzips and parses forever.json.gz.
func Open(gz []byte) (*Dump, error) {
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return nil, fmt.Errorf("gunzip: %w", err)
	}
	body, err := io.ReadAll(io.LimitReader(zr, MaxJSON+1))
	if err != nil {
		return nil, fmt.Errorf("gunzip: %w", err)
	}
	if len(body) > MaxJSON {
		return nil, fmt.Errorf("decompressed dump is over %d bytes", MaxJSON)
	}
	return Parse(body)
}

// Parse reads forever.json.
func Parse(body []byte) (*Dump, error) {
	d := &Dump{}
	if err := json.Unmarshal(body, &d.Tables); err != nil {
		return nil, fmt.Errorf("dump: %w", err)
	}
	var meta struct {
		Build string `json:"build"`
		Hash  string `json:"hash"`
	}
	m, ok := d.Tables["meta"]
	if !ok {
		return nil, errors.New("dump: no meta table")
	}
	if err := json.Unmarshal(m, &meta); err != nil {
		return nil, fmt.Errorf("dump: meta: %w", err)
	}
	if meta.Build == "" {
		return nil, errors.New("dump: meta.build is empty")
	}
	d.Build, d.Hash = meta.Build, meta.Hash
	return d, nil
}

// Table is one encoded table.
type Table struct {
	Name       string `json:"-"`
	Entries    int    `json:"entries"`              // keys in the dump's table
	Rows       int    `json:"rows"`                 // rows in the Parquet file
	Mismatched int    `json:"mismatched,omitempty"` // values kept in extra because they did not fit their column
	Skipped    int    `json:"skipped,omitempty"`    // entries left out: a key or shape that does not fit
	Raw        bool   `json:"raw,omitempty"`        // no column map: (key, value) rows
	Parquet    []byte `json:"-"`
}

// Encode turns every table of the dump into Parquet, in name order. A table
// name that could not be part of an object key fails the whole dump.
func (d *Dump) Encode() ([]*Table, error) {
	names := make([]string, 0, len(d.Tables))
	for n := range d.Tables {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]*Table, 0, len(names))
	for _, n := range names {
		if !validName.MatchString(n) {
			return nil, fmt.Errorf("table name %q: not [A-Za-z0-9_-]{1,64}", n)
		}
		enc, known := specs[n]
		if !known {
			enc = rawTable
		}
		entries, err := entriesOf(d.Tables[n])
		if err != nil {
			return nil, fmt.Errorf("table %s: %w", n, err)
		}
		t := &Table{Name: n, Entries: len(entries), Raw: !known}
		if t.Parquet, t.Rows, err = enc(entries, t); err != nil {
			return nil, fmt.Errorf("table %s: %w", n, err)
		}
		out = append(out, t)
	}
	return out, nil
}

// validName is what a table name may be: it becomes part of an object key.
var validName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

type entry struct {
	key   string
	value json.RawMessage
}

// entriesOf lists an object's members (or an array's elements, keyed by
// index; or a lone scalar under key ""), keys in id order.
func entriesOf(raw json.RawMessage) ([]entry, error) {
	switch firstByte(raw) {
	case '{':
		var m map[string]json.RawMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, err
		}
		out := make([]entry, 0, len(m))
		for k, v := range m {
			out = append(out, entry{k, v})
		}
		sort.Slice(out, func(i, j int) bool { return keyLess(out[i].key, out[j].key) })
		return out, nil
	case '[':
		var a []json.RawMessage
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, err
		}
		out := make([]entry, len(a))
		for i, v := range a {
			out[i] = entry{strconv.Itoa(i), v}
		}
		return out, nil
	default:
		return []entry{{"", raw}}, nil
	}
}

func firstByte(b []byte) byte {
	b = bytes.TrimLeft(b, " \t\r\n")
	if len(b) == 0 {
		return 0
	}
	return b[0]
}

// keyLess orders "c9" before "c10" and "9" before "10".
func keyLess(a, b string) bool {
	pa, na := splitKey(a)
	pb, nb := splitKey(b)
	if pa != pb {
		return pa < pb
	}
	if len(na) != len(nb) {
		return len(na) < len(nb)
	}
	return na < nb
}

func splitKey(k string) (prefix, num string) {
	i := strings.IndexFunc(k, func(r rune) bool { return r >= '0' && r <= '9' })
	if i < 0 {
		return k, ""
	}
	return k[:i], k[i:]
}

// encoder encodes a table's entries, counting into t; it returns the Parquet
// file and its row count.
type encoder func(entries []entry, t *Table) ([]byte, int, error)

func writeParquet[T any](rows []T) ([]byte, int, error) {
	var buf bytes.Buffer
	w := parquet.NewGenericWriter[T](&buf, parquet.Compression(&parquet.Zstd))
	if _, err := w.Write(rows); err != nil {
		return nil, 0, err
	}
	if err := w.Close(); err != nil {
		return nil, 0, err
	}
	return buf.Bytes(), len(rows), nil
}

// ReadParquet decodes a table written by Encode (tests, the API).
func ReadParquet[T any](b []byte) ([]T, error) {
	return parquet.Read[T](bytes.NewReader(b), int64(len(b)))
}

// layout maps a row struct's `fdb` tags to its fields: "key" is the entry's
// key, a number is a position in a positional array, a name is a member of a
// keyed object. The field named Extra (*JSON) takes what does not fit.
type layout struct {
	key   int
	cols  map[string]int
	extra int
}

var layouts sync.Map // reflect.Type -> *layout

func layoutOf(t reflect.Type) *layout {
	if l, ok := layouts.Load(t); ok {
		return l.(*layout)
	}
	l := &layout{key: -1, extra: -1, cols: map[string]int{}}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		switch tag := f.Tag.Get("fdb"); {
		case f.Name == "Extra":
			l.extra = i
		case tag == "key":
			l.key = i
		case tag != "":
			l.cols[tag] = i
		}
	}
	layouts.Store(t, l)
	return l
}

// fill sets the row's columns from members (positions as "0", "1", ...);
// what has no column or does not fit goes into Extra.
func fill(row reflect.Value, members map[string]json.RawMessage, t *Table) {
	l := layoutOf(row.Type())
	var extra map[string]json.RawMessage
	for name, raw := range members {
		if i, ok := l.cols[name]; ok {
			if string(raw) == "null" {
				continue
			}
			f := row.Field(i)
			p := reflect.New(f.Type())
			if err := json.Unmarshal(raw, p.Interface()); err == nil {
				f.Set(p.Elem())
				continue
			}
			t.Mismatched++
		}
		if string(raw) == "null" {
			continue
		}
		if extra == nil {
			extra = map[string]json.RawMessage{}
		}
		extra[name] = raw
	}
	if extra != nil && l.extra >= 0 {
		b, err := json.Marshal(extra)
		if err == nil {
			j := JSON(b)
			row.Field(l.extra).Set(reflect.ValueOf(&j))
		}
	}
}

// setKey parses the entry key into the row's key field (an integer, or a
// string for "c123"-style keys); false if it does not parse.
func setKey(row reflect.Value, key string) bool {
	l := layoutOf(row.Type())
	if l.key < 0 {
		return true
	}
	f := row.Field(l.key)
	switch f.Kind() {
	case reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(key, 10, f.Type().Bits())
		if err != nil {
			return false
		}
		f.SetInt(n)
	case reflect.String:
		f.SetString(key)
	default:
		return false
	}
	return true
}

func positions(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	var a []json.RawMessage
	if json.Unmarshal(raw, &a) != nil {
		return nil, false
	}
	m := make(map[string]json.RawMessage, len(a))
	for i, v := range a {
		m[strconv.Itoa(i)] = v
	}
	return m, true
}

// positional is a table of key -> [col0, col1, ...].
func positional[T any]() encoder {
	return func(entries []entry, t *Table) ([]byte, int, error) {
		rows := make([]T, 0, len(entries))
		for _, e := range entries {
			var r T
			v := reflect.ValueOf(&r).Elem()
			m, ok := positions(e.value)
			if !ok || !setKey(v, e.key) {
				t.Skipped++
				continue
			}
			fill(v, m, t)
			rows = append(rows, r)
		}
		return writeParquet(rows)
	}
}

// listOf is a table of key -> [[col0, col1, ...], ...]: one row per inner
// array.
func listOf[T any]() encoder {
	return func(entries []entry, t *Table) ([]byte, int, error) {
		var rows []T
		for _, e := range entries {
			var list []json.RawMessage
			var probe T
			if json.Unmarshal(e.value, &list) != nil || !setKey(reflect.ValueOf(&probe).Elem(), e.key) {
				t.Skipped++
				continue
			}
			for _, el := range list {
				var r T
				v := reflect.ValueOf(&r).Elem()
				setKey(v, e.key)
				m, ok := positions(el)
				if !ok {
					m = map[string]json.RawMessage{"": el}
					t.Mismatched++
				}
				fill(v, m, t)
				rows = append(rows, r)
			}
		}
		return writeParquet(rows)
	}
}

// RawEntry is a row of a table without a column map.
type RawEntry struct {
	Key   string `parquet:"key"`
	Value JSON   `parquet:"value"`
}

func rawTable(entries []entry, _ *Table) ([]byte, int, error) {
	rows := make([]RawEntry, len(entries))
	for i, e := range entries {
		rows[i] = RawEntry{Key: e.key, Value: JSON(e.value)}
	}
	return writeParquet(rows)
}

// splitRef reads "c123" as ("c", 123).
func splitRef(s string) (string, int32, bool) {
	p, n := splitKey(s)
	if p == "" || n == "" || p+n != s {
		return "", 0, false
	}
	id, err := strconv.ParseInt(n, 10, 32)
	if err != nil {
		return "", 0, false
	}
	return p, int32(id), true
}
