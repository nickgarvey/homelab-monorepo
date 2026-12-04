// The user's own trading per item, from Journalator: units sold and expired
// (sell-through) and units still listed, per house where known.
package main

import (
	"sort"
	"strings"
	"time"
)

// OwnStats is one item's own history. House 0 collects entries whose house
// is unknown (journalator records no house on posts and failures yet).
type OwnStats struct {
	Sold   map[int]int // units, by house
	Failed map[int]int // units expired or cancelled, by house
	Listed map[int]int // units posted and not yet sold, expired or ended
	// HouseKnown is true when failures carry a house, so per-house
	// sell-through is meaningful.
	HouseKnown bool
}

// SellThrough at a house: sold ÷ (sold + failed) units, and the units it
// rests on. Falls back to all houses when failures carry no house.
func (o *OwnStats) SellThrough(house int) (float64, int) {
	if o == nil {
		return 0, 0
	}
	var s, f int
	if o.HouseKnown {
		s, f = o.Sold[house], o.Failed[house]
	} else {
		for _, n := range o.Sold {
			s += n
		}
		for _, n := range o.Failed {
			f += n
		}
	}
	if s+f == 0 {
		return 0, 0
	}
	return float64(s) / float64(s+f), s + f
}

// ListedAt is what the user has listed at a house, counting posts of
// unknown house too (better to under-buy than to stack on our own listings).
func (o *OwnStats) ListedAt(house int) int {
	if o == nil {
		return 0
	}
	if house == 0 {
		return o.Listed[0]
	}
	return o.Listed[house] + o.Listed[0]
}

// saleHouse infers a sale's house from the cut: 5% on faction houses, 15%
// on Blackwater.
func saleHouse(e Entry) int {
	if e.House != nil {
		return *e.House
	}
	if e.Value <= 0 {
		return 0
	}
	if float64(e.Consignment)/float64(e.Value) >= 0.10 {
		return HouseBlackwater
	}
	return HouseAlliance
}

// ownHistory sums Journalator entries per item. names maps lowercase item
// names to ids, for entries without an item id (seller invoices). Listed
// units are matched oldest post first; posts older than PostMaxAge have
// ended whatever the log says.
func ownHistory(entries []Entry, names map[string]int, now time.Time) map[int]*OwnStats {
	for _, e := range entries {
		if e.ItemID != nil && e.ItemName != "" {
			k := strings.ToLower(e.ItemName)
			if _, ok := names[k]; !ok {
				names[k] = *e.ItemID
			}
		}
	}
	sorted := append([]Entry(nil), entries...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Time < sorted[j].Time })

	type post struct {
		t      int64
		house  int
		remain int
	}
	queues := map[int][]*post{}
	out := map[int]*OwnStats{}
	get := func(id int) *OwnStats {
		o := out[id]
		if o == nil {
			o = &OwnStats{Sold: map[int]int{}, Failed: map[int]int{}, Listed: map[int]int{}}
			out[id] = o
		}
		return o
	}
	// consume removes n units from an item's open posts, from the given
	// house first, then unknown, then any, oldest first.
	consume := func(id, house, n int) {
		for _, pass := range []func(p *post) bool{
			func(p *post) bool { return house != 0 && p.house == house },
			func(p *post) bool { return p.house == 0 },
			func(p *post) bool { return true },
		} {
			for _, p := range queues[id] {
				if n == 0 {
					return
				}
				if p.remain > 0 && pass(p) {
					k := min(n, p.remain)
					p.remain -= k
					n -= k
				}
			}
		}
	}
	for _, e := range sorted {
		id := 0
		if e.ItemID != nil {
			id = *e.ItemID
		} else if v, ok := names[strings.ToLower(e.ItemName)]; ok {
			id = v
		}
		if id == 0 || e.Count <= 0 {
			continue
		}
		o := get(id)
		switch e.Section {
		case "Posting":
			h := 0
			if e.House != nil {
				h = *e.House
			}
			queues[id] = append(queues[id], &post{t: e.Time, house: h, remain: e.Count})
		case "Invoices":
			if e.InvoiceType != "seller" {
				continue
			}
			h := saleHouse(e)
			o.Sold[h] += e.Count
			consume(id, h, e.Count)
		case "Failures":
			h := 0
			if e.House != nil {
				h = *e.House
				o.HouseKnown = true
			}
			o.Failed[h] += e.Count
			consume(id, h, e.Count)
		}
	}
	cutoff := now.Add(-PostMaxAge).Unix()
	for id, q := range queues {
		o := get(id)
		for _, p := range q {
			if p.remain > 0 && p.t >= cutoff {
				o.Listed[p.house] += p.remain
			}
		}
	}
	return out
}
