package main

import (
	"fmt"
	"math"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Auctionator.lua holds the addon Auctionator's price database
// (AUCTIONATOR_PRICE_DATABASE), the user's own posting history
// (AUCTIONATOR_POSTING_HISTORY) and the vendor prices it has seen
// (AUCTIONATOR_VENDOR_PRICE_CACHE); journalator reads the price database.
//
// The price database maps "<realm> <faction>" to a realm table. Auctionator
// keeps the realm the character is on as a plain Lua table while the game
// runs. From version 358, at logout it writes every realm with the game's
// C_EncodingUtil.SerializeCBOR as "parts": a table of CBOR maps of up to
// 10,000 keys each, with serialized = true (PartsSerialize in
// Source/Variables/Main.lua). A part may also be a nested parts table or a
// plain Lua table of item keys. Earlier
// versions wrote a realm as one CBOR string. A realm table maps item keys
// (see ParseItemKey) to records:
//
//	m  the minimum buyout per unit at the last scan that saw the item
//	h  {[day] = the highest of that day's scan minimums}
//	l  {[day] = the lowest of that day's scan minimums}, only when lower than h
//	a  {[day] = the most units seen in one scan that day}
//
// An item record can also be a CBOR string of its own (an older format that
// Auctionator decodes on load), and the realm table may carry a "version"
// number and "suffixes" = true (its suffix keys hold indices, see
// ParseItemKey). Days are scan days (see scanDayEpoch).

// scanDayEpoch is Auctionator.Constants.SCAN_DAY_0: Lua's
// time({year=2020, month=1, day=1, hour=0}), midnight on 2020-01-01 in the
// game client's local time zone. Scan day N runs from epoch + N*86400 for
// 86400 seconds, so it is the calendar date 2020-01-01 + N days in that
// zone. The client runs under Proton on this machine, which gives it the
// host's zone. Auctionator works out the day once, when the addon loads, so
// a scan made after midnight without a /reload is filed under the day before.
func scanDayEpoch() time.Time { return time.Date(2020, 1, 1, 0, 0, 0, 0, time.Local) }

// scanDay is the scan day that t falls in.
func scanDay(t time.Time) int64 {
	return int64(math.Floor(float64(t.Unix()-scanDayEpoch().Unix()) / 86400))
}

// scanDate is scan day n as a calendar date.
func scanDate(n int64) string {
	return time.Date(2020, 1, 1+int(n), 0, 0, 0, 0, time.UTC).Format("2006-01-02")
}

// dayOfDate is the scan day of a calendar date.
func dayOfDate(date time.Time) int64 {
	d := time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, time.UTC)
	return int64(d.Sub(time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)).Hours() / 24)
}

// ItemKey is a parsed Auctionator database key
// (Auctionator.Utilities.DBKeyFromLink):
//
//	"10560"                          an item id
//	"gr:15520:28"                    gear with a random suffix: id and the
//	                                 suffix's index in suffixLabels
//	"gr:15520:of Nature Protection"  the same before Auctionator 358: id and
//	                                 suffix name
//	"g:12345:200"                    gear at an item level: id and level
//	"p:39"                           a battle pet: its species id
type ItemKey struct {
	Key         string
	ItemID      int64  // 0 for pets and unknown keys
	Suffix      string // the suffix name; "#<index>" for an unknown index
	SuffixIndex int64  // the index in suffixLabels; 0 when the key has a name
	ItemLevel   int64
	PetSpecies  int64
}

var (
	idKeyRe     = regexp.MustCompile(`^\d+$`)
	suffixKeyRe = regexp.MustCompile(`^gr:(\d+):(.+)$`)
	levelKeyRe  = regexp.MustCompile(`^g:(\d+):(\d+)$`)
	petKeyRe    = regexp.MustCompile(`^p:(\d+)$`)
)

func ParseItemKey(k string) ItemKey {
	out := ItemKey{Key: k}
	atoi := func(s string) int64 { n, _ := strconv.ParseInt(s, 10, 64); return n }
	switch {
	case idKeyRe.MatchString(k):
		out.ItemID = atoi(k)
	case suffixKeyRe.MatchString(k):
		m := suffixKeyRe.FindStringSubmatch(k)
		out.ItemID, out.Suffix = atoi(m[1]), m[2]
		if idKeyRe.MatchString(m[2]) {
			out.SuffixIndex = atoi(m[2])
			out.Suffix = "#" + m[2]
			if i := out.SuffixIndex; i >= 1 && i <= int64(len(suffixLabels)) {
				out.Suffix = suffixLabels[i-1]
			}
		}
	case levelKeyRe.MatchString(k):
		m := levelKeyRe.FindStringSubmatch(k)
		out.ItemID, out.ItemLevel = atoi(m[1]), atoi(m[2])
	case petKeyRe.MatchString(k):
		out.PetSpecies = atoi(petKeyRe.FindStringSubmatch(k)[1])
	}
	return out
}

// ItemPrices is one item's record in one realm.
type ItemPrices struct {
	ItemKey
	Min       int64 // m
	HasMin    bool
	High      map[int64]int64 // h
	Low       map[int64]int64 // l
	Available map[int64]int64 // a
}

// Days lists the days with a price, newest first.
func (p ItemPrices) Days() []int64 {
	days := make([]int64, 0, len(p.High))
	for d := range p.High {
		days = append(days, d)
	}
	sort.Slice(days, func(i, j int) bool { return days[i] > days[j] })
	return days
}

// LastDay is the newest day with a price, the day of the scan that set Min.
func (p ItemPrices) LastDay() (int64, bool) {
	if d := p.Days(); len(d) > 0 {
		return d[0], true
	}
	return 0, false
}

// DayLow is the day's lowest scan minimum: l, or h when l was not stored.
func (p ItemPrices) DayLow(day int64) (int64, bool) {
	if v, ok := p.Low[day]; ok {
		return v, true
	}
	v, ok := p.High[day]
	return v, ok
}

// Realm is one realm's price database.
type Realm struct {
	Name       string
	Serialized bool // stored as a CBOR string
	Items      []ItemPrices
}

// LastDay is the newest day any item has a price.
func (r Realm) LastDay() (int64, bool) {
	var last int64
	found := false
	for _, it := range r.Items {
		if d, ok := it.LastDay(); ok && (!found || d > last) {
			last, found = d, true
		}
	}
	return last, found
}

// AuctionatorFile is a decoded Auctionator.lua.
type AuctionatorFile struct {
	Path      string
	ModTime   time.Time
	DBVersion int64
	Realms    []Realm
}

func LoadAuctionator(path string) (*AuctionatorFile, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	globals, err := ParseSavedVariables(string(src))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	f := &AuctionatorFile{Path: path, ModTime: st.ModTime()}
	db, ok := globals["AUCTIONATOR_PRICE_DATABASE"].(*Table)
	if !ok {
		return nil, fmt.Errorf("%s: no AUCTIONATOR_PRICE_DATABASE table", path)
	}
	f.DBVersion, _ = getInt(db, "__dbversion")
	for _, k := range db.SortedKeys() {
		name, ok := k.(string)
		if !ok || name == "__dbversion" {
			continue
		}
		r, err := decodeRealm(name, db.Get(k))
		if err != nil {
			return nil, fmt.Errorf("%s: realm %q: %w", path, name, err)
		}
		f.Realms = append(f.Realms, r)
	}
	return f, nil
}

func decodeRealm(name string, v Value) (Realm, error) {
	r := Realm{Name: name}
	if s, ok := v.(string); ok {
		r.Serialized = true
		d, err := decodeCBOR([]byte(s))
		if err != nil {
			return r, err
		}
		v = d
	}
	t, ok := v.(*Table)
	if !ok {
		return r, fmt.Errorf("is a %T, not a table", v)
	}
	// Items saved beside a parts table's parts, as AuctionatorNeutralHouse
	// wrote scans into the neutral table before it decoded parts; that
	// addon merges them into the decoded table when it next loads it.
	var loose *Table
	if b, _ := t.Get("serialized").(bool); b {
		r.Serialized = true
		loose = t
		var err error
		if t, err = decodeParts(t); err != nil {
			return r, err
		}
	}
	items, err := realmItems(t)
	if err != nil {
		return r, err
	}
	if loose != nil {
		extra, err := realmItems(loose)
		if err != nil {
			return r, err
		}
		at := map[string]int{}
		for i, p := range items {
			at[p.Key] = i
		}
		for _, p := range extra {
			if i, ok := at[p.Key]; ok {
				items[i] = mergePrices(items[i], p)
			} else {
				items = append(items, p)
			}
		}
		sort.Slice(items, func(i, j int) bool { return items[i].Key < items[j].Key })
	}
	r.Items = items
	return r, nil
}

// realmItems reads the item records of a realm table: its string keys, other
// than "serialized", whose values are tables or CBOR strings.
func realmItems(t *Table) ([]ItemPrices, error) {
	var items []ItemPrices
	for _, k := range t.SortedKeys() {
		key, ok := k.(string)
		if !ok || key == "serialized" {
			continue
		}
		item := t.Get(k)
		if s, ok := item.(string); ok {
			d, err := decodeCBOR([]byte(s))
			if err != nil {
				return nil, fmt.Errorf("item %q: %w", key, err)
			}
			item = d
		}
		rec, ok := item.(*Table)
		if !ok {
			continue // the realm's "version" number
		}
		p := ItemPrices{ItemKey: ParseItemKey(key)}
		p.Min, p.HasMin = getInt(rec, "m")
		p.High, p.Low, p.Available = dayMap(rec, "h"), dayMap(rec, "l"), dayMap(rec, "a")
		items = append(items, p)
	}
	return items, nil
}

// mergePrices joins two records of one item: each day's highest high and
// quantity and lowest low, and newer's last minimum when it has one.
func mergePrices(older, newer ItemPrices) ItemPrices {
	out := newer
	if !out.HasMin {
		out.Min, out.HasMin = older.Min, older.HasMin
	}
	join := func(a, b map[int64]int64, keep func(x, y int64) int64) map[int64]int64 {
		m := make(map[int64]int64, len(a)+len(b))
		for d, v := range a {
			m[d] = v
		}
		for d, v := range b {
			if cur, ok := m[d]; ok {
				v = keep(cur, v)
			}
			m[d] = v
		}
		return m
	}
	out.High = join(older.High, newer.High, func(x, y int64) int64 { return max(x, y) })
	out.Low = join(older.Low, newer.Low, func(x, y int64) int64 { return min(x, y) })
	out.Available = join(older.Available, newer.Available, func(x, y int64) int64 { return max(x, y) })
	return out
}

// decodeParts merges a parts table (see AuctionatorFile) into one realm
// table, as Auctionator's DeserializeParts does: parts 1, 2, ... in order,
// each a CBOR string, a nested parts table or a plain realm table, later keys
// replacing earlier.
func decodeParts(parts *Table) (*Table, error) {
	out := NewTable()
	for i := int64(1); ; i++ {
		var part *Table
		switch p := parts.Get(i).(type) {
		case nil:
			return out, nil
		case string:
			d, err := decodeCBOR([]byte(p))
			if err != nil {
				return nil, fmt.Errorf("part %d: %w", i, err)
			}
			if part, _ = d.(*Table); part == nil {
				return nil, fmt.Errorf("part %d is a %T, not a table", i, d)
			}
			if b, _ := part.Get("serialized").(bool); b {
				if part, err = decodeParts(part); err != nil {
					return nil, fmt.Errorf("part %d: %w", i, err)
				}
			}
		case *Table:
			// A nested parts table, or (as DeserializeParts tests it) any
			// table when part 1 is a string; otherwise the realm's keys as
			// they are.
			part = p
			_, firstIsString := parts.Get(int64(1)).(string)
			if b, _ := p.Get("serialized").(bool); b || firstIsString {
				var err error
				if part, err = decodeParts(p); err != nil {
					return nil, fmt.Errorf("part %d: %w", i, err)
				}
			}
		default:
			return nil, fmt.Errorf("part %d is a %T", i, p)
		}
		for _, k := range part.Keys() {
			if err := out.Set(k, part.Get(k)); err != nil {
				return nil, fmt.Errorf("part %d: %w", i, err)
			}
		}
	}
}

// dayMap reads {[day] = number}; days are strings or numbers.
func dayMap(rec *Table, field string) map[int64]int64 {
	out := map[int64]int64{}
	t := getTable(rec, field)
	if t == nil {
		return out
	}
	for _, k := range t.Keys() {
		var day int64
		switch k := k.(type) {
		case int64:
			day = k
		case string:
			n, err := strconv.ParseInt(k, 10, 64)
			if err != nil {
				continue
			}
			day = n
		default:
			continue
		}
		switch v := t.Get(k).(type) {
		case int64:
			out[day] = v
		case float64:
			out[day] = int64(math.Round(v))
		}
	}
	return out
}

// itemFilter matches --items: each entry is an item id (matching every key
// of that item) or a full key.
type itemFilter map[string]bool

func parseItemFilter(s string) itemFilter {
	if s == "" {
		return nil
	}
	f := itemFilter{}
	for _, x := range strings.Split(s, ",") {
		if x = strings.TrimSpace(x); x != "" {
			f[x] = true
		}
	}
	return f
}

func (f itemFilter) match(k ItemKey) bool {
	if f == nil || f[k.Key] {
		return true
	}
	return k.ItemID != 0 && f[strconv.FormatInt(k.ItemID, 10)]
}

// daySpec is --day: "latest" (each item's newest day), "today", a day
// number or a date.
type daySpec struct {
	latest bool
	day    int64
}

func parseDaySpec(s string, now time.Time) (daySpec, error) {
	switch s {
	case "", "latest":
		return daySpec{latest: true}, nil
	case "today":
		return daySpec{day: scanDay(now)}, nil
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return daySpec{day: n}, nil
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return daySpec{day: dayOfDate(t)}, nil
	}
	return daySpec{}, fmt.Errorf("--day %q: want latest, today, a scan day number or a date (2006-01-02)", s)
}

type keyJSON struct {
	Realm       string `json:"realm,omitempty"`
	Key         string `json:"key"`
	ItemID      int64  `json:"item_id,omitempty"`
	Suffix      string `json:"suffix,omitempty"`
	SuffixIndex int64  `json:"suffix_index,omitempty"`
	ItemLevel   int64  `json:"item_level,omitempty"`
	PetSpecies  int64  `json:"pet_species,omitempty"`
}

func newKeyJSON(realm string, k ItemKey) keyJSON {
	return keyJSON{realm, k.Key, k.ItemID, k.Suffix, k.SuffixIndex, k.ItemLevel, k.PetSpecies}
}

type dayJSON struct {
	Day       int64  `json:"day"`
	Date      string `json:"date"`
	Available *int64 `json:"available,omitempty"`
	Low       *int64 `json:"low,omitempty"`
	LowText   string `json:"low_text,omitempty"`
	High      *int64 `json:"high,omitempty"`
	HighText  string `json:"high_text,omitempty"`
}

func newDayJSON(p ItemPrices, day int64) dayJSON {
	out := dayJSON{Day: day, Date: scanDate(day)}
	if v, ok := p.Available[day]; ok {
		out.Available = &v
	}
	if v, ok := p.DayLow(day); ok {
		out.Low, out.LowText = &v, money(v)
	}
	if v, ok := p.High[day]; ok {
		out.High, out.HighText = &v, money(v)
	}
	return out
}

type priceJSON struct {
	keyJSON
	LastMin      *int64 `json:"last_min,omitempty"`
	LastMinText  string `json:"last_min_text,omitempty"`
	LastSeenDay  int64  `json:"last_seen_day"`
	LastSeenDate string `json:"last_seen_date"`
	dayJSON
}

func (f *AuctionatorFile) realms(name string) ([]Realm, error) {
	if name == "" {
		return f.Realms, nil
	}
	var names []string
	for _, r := range f.Realms {
		if strings.EqualFold(r.Name, name) {
			return []Realm{r}, nil
		}
		names = append(names, r.Name)
	}
	return nil, fmt.Errorf("no realm %q; the file has %q", name, names)
}
