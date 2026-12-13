// Purchases and returned auctions that Journalator logged after the post
// that used their units.
package main

import "sort"

// lateWindow is how long (seconds) after a post the purchase or failure that
// supplied its units may be logged. Journalator dates both when it handles
// the letter, which can be after the units were posted.
const lateWindow = 600

// entryTimes is each entry's time, except that a purchase or failure logged
// within lateWindow after a post that had too few units in bags takes the
// post's time: the units posted came from it. A failure counts only when that
// many units were listed before the post, so the failure of the post itself
// stays after it.
func entryTimes(entries []Entry, anns []Ann) []int64 {
	at := make([]int64, len(entries))
	type event struct {
		t        int64
		order    int
		i        int
		units    int64
		isSource bool // a purchase or failure
		moved    bool
	}
	byID := map[string][]*event{}
	add := func(id string, ev event) { byID[id] = append(byID[id], &ev) }
	mailID := func(character string, m mailItem) string {
		item := m.key
		if item == "" {
			item = "name:" + m.name
		}
		return normName(character) + "\x00" + item
	}
	for i, e := range entries {
		t, _ := e.Time()
		at[i] = t
		a := anns[i]
		id := normName(a.Character) + identity(e, a)[len(a.Character):]
		n := entryCount(e)
		switch e.Section {
		case "Posting":
			add(id, event{t: t, order: 1, i: i, units: n})
		case "Invoices":
			if getString(e.Fields, "invoiceType") == "buyer" {
				add(id, event{t: t, order: 0, i: i, units: n, isSource: true})
			} else {
				add(id, event{t: t, order: 2, i: i, units: n})
			}
		case "Failures":
			add(id, event{t: t, order: 3, i: i, units: n, isSource: true})
		case "Vendoring":
			if getString(e.Fields, "vendorType") == "sell" {
				add(id, event{t: t, order: 4, i: i, units: -n})
			} else {
				add(id, event{t: t, order: orderVendorBuy, i: i, units: n})
			}
		case "BasicMailSent":
			for _, m := range mailItems(e) {
				add(mailID(getString(e.Fields, "recipient"), m), event{t: t, order: orderMailIn, i: i, units: m.units})
				add(mailID(a.Character, m), event{t: t, order: orderMailOut, i: i, units: -m.units})
			}
		}
	}
	for _, evs := range byID {
		sort.SliceStable(evs, func(a, b int) bool {
			if evs[a].t != evs[b].t {
				return evs[a].t < evs[b].t
			}
			return evs[a].order < evs[b].order
		})
		var held, listed int64
		apply := func(ev *event) {
			switch ev.order {
			case 1:
				held -= ev.units
				listed += ev.units
			case 2:
				listed -= ev.units
			case 3:
				held += ev.units
				listed -= ev.units
			default:
				held += ev.units
			}
			held, listed = max(held, 0), max(listed, 0)
		}
		for k, ev := range evs {
			if ev.moved {
				continue
			}
			if ev.order == 1 {
				for _, src := range evs[k+1:] {
					if held >= ev.units || src.t > ev.t+lateWindow {
						break
					}
					if !src.isSource || src.moved || (src.order == 3 && src.units > listed) {
						continue
					}
					src.moved = true
					at[src.i] = ev.t
					apply(src)
				}
			}
			apply(ev)
		}
	}
	return at
}
