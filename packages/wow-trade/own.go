// The user's own trading per item key, from Journalator: listings posted,
// units sold, expired and cancelled (the own sell-through every command
// uses), and units still listed, per house where known.
package main

import (
	"sort"
	"strconv"
	"strings"
	"time"
)

// OwnStats is one item key's own history. House 0 collects entries whose
// house is unknown.
type OwnStats struct {
	Posts     map[int]int // listings posted, by house
	Sold      map[int]int // units, by house
	Expired   map[int]int
	Cancelled map[int]int
	Listed    map[int]int // units posted and not yet sold, expired or ended
	// HouseKnown is true when posts or failures carry a house, so per-house
	// sell-through is meaningful.
	HouseKnown bool
}

// OwnSellThrough is the user's own record of an item key on a house over
// the lookback: the one definition carry, recipes, gear, plan and flags
// share. Cancels are left out: cancelling to reprice costs a deposit
// (often 1c) but says nothing about whether the item sells at a fair price;
// only an expiry shows a listing that sat its whole length unbought (the
// user, 2026-12-04). The deposits of cancels still count as lost.
type OwnSellThrough struct {
	Listings  int `json:"listings"`
	Sold      int `json:"sold"`
	Expired   int `json:"expired"`
	Cancelled int `json:"cancelled"`
}

// Resolved is the units that sold or expired; cancels are left out.
func (s OwnSellThrough) Resolved() int { return s.Sold + s.Expired }

// Rate is sold ÷ (sold + expired); 0 with nothing resolved.
func (s OwnSellThrough) Rate() float64 {
	if s.Resolved() == 0 {
		return 0
	}
	return float64(s.Sold) / float64(s.Resolved())
}

// Enough is the minimum evidence for the record to count, as the chance to
// sell and for a drop: OwnMinListings listings and OwnMinResolved resolved
// units.
func (s OwnSellThrough) Enough() bool {
	return s.Listings >= OwnMinListings && s.Resolved() >= OwnMinResolved
}

// Poor: enough evidence over at least OwnMinUnits units, selling under
// OwnPoor. carry drops such an item.
func (s OwnSellThrough) Poor() bool {
	return s.Enough() && s.Resolved() >= OwnMinUnits && s.Rate() < OwnPoor
}

// SellThrough is the record at a house; when no entry of the item carries
// a house, every house is pooled.
func (o *OwnStats) SellThrough(house int) OwnSellThrough {
	if o == nil {
		return OwnSellThrough{}
	}
	if o.HouseKnown {
		return OwnSellThrough{Listings: o.Posts[house], Sold: o.Sold[house], Expired: o.Expired[house], Cancelled: o.Cancelled[house]}
	}
	var s OwnSellThrough
	for _, n := range o.Posts {
		s.Listings += n
	}
	for _, n := range o.Sold {
		s.Sold += n
	}
	for _, n := range o.Expired {
		s.Expired += n
	}
	for _, n := range o.Cancelled {
		s.Cancelled += n
	}
	return s
}

// ownEvidence fills a pick's own fields from the record, and puts the
// record's rate on the pick as its chance to sell when it is enough.
func ownEvidence(p *Pick, s OwnSellThrough) {
	p.Evidence.OwnSold, p.Evidence.OwnResolved, p.Evidence.OwnListings = s.Sold, s.Resolved(), s.Listings
	if s.Resolved() > 0 {
		r := round3(s.Rate())
		p.Evidence.OwnSellThrough = &r
	}
	if s.Enough() {
		p.PSell, p.PSellSource = round2(s.Rate()), "own"
	}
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

// listedItem is ListedAt summed over every key of an item id.
func listedItem(own map[string]*OwnStats, itemID, house int) int {
	n := 0
	for k, o := range own {
		if keyItemID(k) == itemID {
			n += o.ListedAt(house)
		}
	}
	return n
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

// readOwn reads Journalator (every character) over the lookback and sums
// it per item key.
func readOwn(now time.Time, names map[string]int) (map[string]*OwnStats, error) {
	entries, err := readJournal(now.Add(-Lookback))
	if err != nil {
		return map[string]*OwnStats{}, err
	}
	return ownHistory(entries, names, now), nil
}

// ownHistory sums Journalator entries per item key ("<id>", or
// "<id>:<bonus ids>" for suffixed gear). names maps lowercase item names to
// ids, for entries with neither key nor item id. Listed units are matched
// oldest post first; posts older than PostMaxAge have ended whatever the
// log says.
func ownHistory(entries []Entry, names map[string]int, now time.Time) map[string]*OwnStats {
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
	queues := map[string][]*post{}
	out := map[string]*OwnStats{}
	get := func(k string) *OwnStats {
		o := out[k]
		if o == nil {
			o = &OwnStats{Posts: map[int]int{}, Sold: map[int]int{}, Expired: map[int]int{}, Cancelled: map[int]int{}, Listed: map[int]int{}}
			out[k] = o
		}
		return o
	}
	// consume removes n units from an item's open posts, from the given
	// house first, then unknown, then any, oldest first.
	consume := func(k string, house, n int) {
		for _, pass := range []func(p *post) bool{
			func(p *post) bool { return house != 0 && p.house == house },
			func(p *post) bool { return p.house == 0 },
			func(p *post) bool { return true },
		} {
			for _, p := range queues[k] {
				if n == 0 {
					return
				}
				if p.remain > 0 && pass(p) {
					c := min(n, p.remain)
					p.remain -= c
					n -= c
				}
			}
		}
	}
	for _, e := range sorted {
		k := normKey(e.Key)
		if k == "" {
			if e.ItemID != nil {
				k = strconv.Itoa(*e.ItemID)
			} else if v, ok := names[strings.ToLower(e.ItemName)]; ok {
				k = strconv.Itoa(v)
			}
		}
		if k == "" || e.Count <= 0 {
			continue
		}
		o := get(k)
		h := 0
		if e.House != nil {
			h = *e.House
		}
		switch e.Section {
		case "Posting":
			if e.House != nil {
				o.HouseKnown = true
			}
			o.Posts[h]++
			queues[k] = append(queues[k], &post{t: e.Time, house: h, remain: e.Count})
		case "Invoices":
			if e.InvoiceType != "seller" {
				continue
			}
			h = saleHouse(e)
			o.Sold[h] += e.Count
			consume(k, h, e.Count)
		case "Failures":
			if e.House != nil {
				o.HouseKnown = true
			}
			if e.FailedType == "cancelled" {
				o.Cancelled[h] += e.Count
			} else {
				o.Expired[h] += e.Count
			}
			consume(k, h, e.Count)
		}
	}
	cutoff := now.Add(-PostMaxAge).Unix()
	for k, q := range queues {
		o := get(k)
		for _, p := range q {
			if p.remain > 0 && p.t >= cutoff {
				o.Listed[p.house] += p.remain
			}
		}
	}
	return out
}
