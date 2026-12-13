package main

import (
	"sort"
	"strconv"
)

// The two auction houses: a faction house (the Alliance one, 110) and
// Blackwater in Booty Bay (116). The source of an entry names the
// character's realm and faction, never the house.
const (
	houseFaction = 110
	houseNeutral = 116
)

// cutPercent is the auction house's cut of a sale, by house.
var cutPercent = map[int]int64{houseFaction: 5, houseNeutral: 15}

// depositRates are the deposits the game quotes, as a percentage of the vendor sell price per
// unit, by house and duration (docs/wow-forever-auction-house.md, "Fees").
// A post's quote is max(1, floor(sell x units x percent / 100)).
var depositRates = []struct {
	house, hours int
	percent      int64
}{
	{houseFaction, 2, 5}, {houseFaction, 8, 20}, {houseFaction, 24, 60},
	{houseNeutral, 2, 25}, {houseNeutral, 8, 100}, {houseNeutral, 24, 300},
}

// sessionWindow is how close (seconds) the posts on either side of a post
// must be for it to take their house.
const sessionWindow = 300

// expirySlack is how far (seconds) a listing may be from its expiry time
// when an expiry or cancellation is matched to it.
const expirySlack = 120

// Ann is what journalator works out about an entry beyond its own fields.
type Ann struct {
	Character string
	ItemID    int64
	HasID     bool
	// IDSource is how the item was found: "link" (the entry's item link),
	// "log" (another entry's link with the same item name), "item_data"
	// (our addon's item data, by name) or "unresolved".
	IDSource string
	Key      string // item key ("<id>" or "<id>:<bonus ids>"), "" if unknown
	// House is 110, 116 or 0 for unknown; HouseSource says how it was
	// found: "cut" (a sale's cut), "deposit" (a post's deposit against the
	// vendor sell price), "session" (a post between posts at one house by
	// the same character minutes apart, no flight between), "post" (an
	// expiry, cancellation or sale matched to posts at one house).
	House       int
	HouseSource string
	DurationH   int     // posts: 2, 8 or 24 when the deposit tells; else 0
	Matches     []Match // sales and failures: the posts their units came from
	Unmatched   int64   // sales and failures: units with no open post
	At          int64   // when it took place: its time, or an earlier post's (entryTimes)
	Moved       bool    // At is that post's: it comes before the post
}

// Match is units of a sale or failure taken from a post (entries index).
type Match struct {
	Post  int
	Units int64
}

func isAH(section string) bool {
	return section == "Invoices" || section == "Posting" || section == "Failures"
}

func entryCount(e Entry) int64 {
	n, ok := getInt(e.Fields, "count")
	if !ok || n < 1 {
		return 1
	}
	return n
}

// identity is what matching groups entries by: character and item key, or
// the item name when the key is unknown.
func identity(e Entry, a Ann) string {
	item := a.Key
	if item == "" {
		item = "name:" + getString(e.Fields, "itemName")
	}
	return a.Character + "\x00" + item
}

// annotate works out item ids, keys and houses for every entry; data may be
// nil. Houses are left unknown when the evidence allows more than one.
func annotate(entries []Entry, data *ItemData) []Ann {
	anns := make([]Ann, len(entries))

	// Item ids and keys: the entry's link, else the one key that links
	// with this item name have elsewhere in the logs, else our item data.
	logNames := map[string]map[string]bool{}
	for i, e := range entries {
		anns[i].Character = getString(getTable(e.Fields, "source"), "character")
		if k, ok := linkKey(getString(e.Fields, "itemLink")); ok {
			anns[i].Key, anns[i].IDSource = k, "link"
			if name := getString(e.Fields, "itemName"); name != "" {
				if logNames[name] == nil {
					logNames[name] = map[string]bool{}
				}
				logNames[name][k] = true
			}
		}
	}
	for i, e := range entries {
		name := getString(e.Fields, "itemName")
		if anns[i].Key != "" || name == "" {
			continue
		}
		if keys := logNames[name]; len(keys) == 1 {
			for k := range keys {
				anns[i].Key, anns[i].IDSource = k, "log"
			}
		} else if k, ok := data.keyForName(name); ok && len(keys) == 0 {
			anns[i].Key, anns[i].IDSource = k, "item_data"
		} else {
			anns[i].IDSource = "unresolved"
		}
	}
	for i := range anns {
		anns[i].ItemID, anns[i].HasID = keyItemID(anns[i].Key)
	}

	// Posts: the deposit against the vendor sell price.
	for i, e := range entries {
		if e.Section != "Posting" || !anns[i].HasID || data == nil {
			continue
		}
		sell, ok := data.Sell[anns[i].ItemID]
		dep, okDep := getInt(e.Fields, "deposit")
		if !ok || !okDep {
			continue
		}
		n := entryCount(e)
		houses := map[int]bool{}
		hours := 0
		fits := 0
		for _, r := range depositRates {
			if max(1, sell*n*r.percent/100) == dep {
				houses[r.house] = true
				hours = r.hours
				fits++
			}
		}
		if len(houses) == 1 {
			for h := range houses {
				anns[i].House, anns[i].HouseSource = h, "deposit"
			}
			if fits == 1 {
				anns[i].DurationH = hours
			}
		}
	}
	sessionHouses(entries, anns)

	// Sales: the cut. Below 7c both cuts round to the same copper.
	for i, e := range entries {
		if e.Section != "Invoices" || getString(e.Fields, "invoiceType") != "seller" {
			continue
		}
		v, _ := getInt(e.Fields, "value")
		c, _ := getInt(e.Fields, "consignment")
		var fit []int
		for _, h := range []int{houseFaction, houseNeutral} {
			if v*cutPercent[h]/100 == c {
				fit = append(fit, h)
			}
		}
		if len(fit) == 1 {
			anns[i].House, anns[i].HouseSource = fit[0], "cut"
		}
	}

	for i, t := range entryTimes(entries, anns) {
		own, _ := entries[i].Time()
		anns[i].At, anns[i].Moved = t, t != own
	}
	matchPosts(entries, anns)
	return anns
}

// sessionHouses gives a post whose deposit fits both houses the house of
// the same character's posts on either side, when both are at one house,
// each within sessionWindow, and no flight was taken between them.
func sessionHouses(entries []Entry, anns []Ann) {
	type ev struct {
		t    int64
		i    int
		taxi bool
	}
	byChar := map[string][]ev{}
	for i, e := range entries {
		t, ok := e.Time()
		if !ok {
			continue
		}
		if e.Section == "Posting" || e.Section == "Taxis" {
			c := anns[i].Character
			byChar[c] = append(byChar[c], ev{t, i, e.Section == "Taxis"})
		}
	}
	for _, evs := range byChar {
		sort.SliceStable(evs, func(a, b int) bool { return evs[a].t < evs[b].t })
		for k, x := range evs {
			if x.taxi || anns[x.i].House != 0 {
				continue
			}
			before, after := 0, 0
			for j := k - 1; j >= 0 && !evs[j].taxi && x.t-evs[j].t <= sessionWindow; j-- {
				if a := anns[evs[j].i]; a.HouseSource == "deposit" {
					before = a.House
					break
				}
			}
			for j := k + 1; j < len(evs) && !evs[j].taxi && evs[j].t-x.t <= sessionWindow; j++ {
				if a := anns[evs[j].i]; a.HouseSource == "deposit" {
					after = a.House
					break
				}
			}
			if before != 0 && before == after {
				anns[x.i].House, anns[x.i].HouseSource = before, "session"
			}
		}
	}
}

// matchPosts follows each character's posts of an item, oldest first: a
// sale takes units from the open posts at its house, an expiry or
// cancellation from the open posts it could have come from (an expiry only
// from posts whose duration has run out, a cancellation only from ones
// still running). A sale is taken from the oldest post, which may not be the
// one that sold, so units of a failure that none of those posts has left come
// from the item's other open posts. An expiry or cancellation gets the house of those posts
// when they are all at one house; a sale with an unknown cut, the house
// of the posts it took units from.
func matchPosts(entries []Entry, anns []Ann) {
	type listing struct {
		i     int
		t     int64
		left  int64
		house int
		dur   int64 // seconds, 0 unknown
	}
	type event struct {
		t     int64
		order int // moved failures, posts, sales, then failures in the same second
		i     int
	}
	var events []event
	for i, e := range entries {
		t := anns[i].At
		switch {
		case e.Section == "Failures" && anns[i].Moved:
			events = append(events, event{t, -1, i})
		case e.Section == "Posting":
			events = append(events, event{t, 0, i})
		case e.Section == "Invoices" && getString(e.Fields, "invoiceType") == "seller":
			events = append(events, event{t, 1, i})
		case e.Section == "Failures":
			events = append(events, event{t, 2, i})
		}
	}
	sort.SliceStable(events, func(a, b int) bool {
		if events[a].t != events[b].t {
			return events[a].t < events[b].t
		}
		return events[a].order < events[b].order
	})
	open := map[string][]*listing{}
	for _, ev := range events {
		e, a := entries[ev.i], &anns[ev.i]
		id := identity(e, *a)
		if ev.order == 0 {
			open[id] = append(open[id], &listing{ev.i, ev.t, entryCount(e), a.House, int64(a.DurationH) * 3600})
			continue
		}
		failure := e.Section == "Failures"
		var cands, others []*listing
		failed := getString(e.Fields, "failedType")
		for _, l := range open[id] {
			if l.left == 0 || l.t > ev.t {
				continue
			}
			if ev.order == 1 && a.House != 0 && l.house != 0 && l.house != a.House {
				continue
			}
			if failure && l.dur > 0 {
				if failed == "expired" && l.t+l.dur > ev.t+expirySlack {
					others = append(others, l)
					continue
				}
				if failed == "cancelled" && l.t+l.dur < ev.t-expirySlack {
					others = append(others, l)
					continue
				}
			}
			cands = append(cands, l)
		}
		units := entryCount(e)
		houses := map[int]bool{}
		for _, l := range cands {
			houses[l.house] = true
		}
		taken := map[int]bool{}
		for _, l := range append(cands, others...) {
			if units == 0 {
				break
			}
			n := min(units, l.left)
			l.left -= n
			units -= n
			a.Matches = append(a.Matches, Match{l.i, n})
			taken[l.house] = true
			houses[l.house] = true
		}
		a.Unmatched = units
		var from map[int]bool
		switch {
		case failure:
			from = houses
		case a.House == 0:
			from = taken
		}
		if len(from) == 1 && a.House == 0 {
			for h := range from {
				if h != 0 {
					a.House, a.HouseSource = h, "post"
				}
			}
		}
		if open[id] != nil {
			kept := open[id][:0]
			for _, l := range open[id] {
				if l.left > 0 {
					kept = append(kept, l)
				}
			}
			open[id] = kept
		}
	}
}

// annJSON are the fields an annotation adds to an entry's JSON line.
func annJSON(e Entry, a Ann) [][2]any {
	var out [][2]any
	if a.IDSource == "" {
		return nil
	}
	if a.HasID {
		out = append(out, [2]any{"item_id", a.ItemID})
		out = append(out, [2]any{"key", a.Key})
	} else {
		out = append(out, [2]any{"item_id", nil})
		out = append(out, [2]any{"key", nil})
	}
	out = append(out, [2]any{"item_id_source", a.IDSource})
	if isAH(e.Section) {
		if a.House != 0 {
			out = append(out, [2]any{"house", a.House}, [2]any{"house_source", a.HouseSource})
		} else {
			out = append(out, [2]any{"house", nil}, [2]any{"house_source", nil})
		}
		if e.Section == "Posting" {
			if a.DurationH != 0 {
				out = append(out, [2]any{"duration_h", a.DurationH})
			} else {
				out = append(out, [2]any{"duration_h", nil})
			}
		}
	}
	return out
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
