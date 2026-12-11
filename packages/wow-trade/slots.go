// The plan's bag-slot cap (the user's rule, 2026-12-07): what a check buys
// must fit in the bank alt's bags, less BagBuffer free slots, after what
// stays in them. The bags are read from the holdings snapshot every run, so
// bigger bags buy more.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
)

const (
	// BagBuffer is how many bag slots a check leaves free (the user's rule).
	BagBuffer = 4
	// DefaultStack is the stack size assumed for a stacking item whose
	// stack size neither the holdings nor the item data give yet (most
	// trade goods and food stack to 20).
	DefaultStack = 20
)

// BagSlots is the bank alt's bags as the last holdings snapshot saw them.
type BagSlots struct {
	Slots int `json:"slots"` // in all
	Free  int `json:"free"`
}

// bankBags is the bank alt's bag slots from the snapshot's gold line;
// false when the snapshot predates the addon recording them.
func bankBags(hs []Holding) (BagSlots, bool) {
	for _, h := range hs {
		if h.Location == "gold" && sameCharacter(h.Character, BankAlt) && h.BagSlots != nil && *h.BagSlots > 0 {
			b := BagSlots{Slots: *h.BagSlots}
			if h.BagFree != nil {
				b.Free = *h.BagFree
			}
			return b, true
		}
	}
	return BagSlots{}, false
}

// stackSizes is how many of each item fit in a slot: from the holdings
// (items in bags or bank) and the game client's item data (every item a
// full scan has seen). A note when the item data can't be read.
func stackSizes(hs []Holding, ids []int) (map[int]int, string) {
	out := map[int]int{}
	note := ""
	path := filepath.Join(gearDir(), "itemdata", "items.parquet")
	if _, err := os.Stat(path); err == nil && len(ids) > 0 {
		var rows []struct {
			ItemID int `json:"item_id"`
			Stack  int `json:"stack"`
		}
		if err := runSQL("item_stack.sql", map[string]any{"itemdata": path, "ids": ids}, &rows); err != nil {
			note = fmt.Sprintf("stack sizes from the item data unreadable (%v)", err)
		}
		for _, r := range rows {
			out[r.ItemID] = r.Stack
		}
	}
	for _, h := range hs {
		if h.ItemID != nil && h.StackSize != nil && *h.StackSize > 0 {
			out[*h.ItemID] = *h.StackSize
		}
	}
	return out, note
}

// slotsFor is the bag slots units of an item take: whole stacks of stack;
// with stack unknown (0), DefaultStack for a stacking item, one a unit
// otherwise.
func slotsFor(units int64, stack int, stacking bool) int {
	if units <= 0 {
		return 0
	}
	if stack <= 0 {
		stack = 1
		if stacking {
			stack = DefaultStack
		}
	}
	return int((units + int64(stack) - 1) / int64(stack))
}

// stayingSlots is the bag slots the bank alt's bags and mail take after the
// check: everything there except what the advice lists (it goes to the
// auction house). Mail counts: it comes into the bags when collected.
func stayingSlots(hs []Holding, listed map[string]bool, stacks map[int]int) int {
	n := 0
	for _, h := range hs {
		if !sameCharacter(h.Character, BankAlt) || (h.Location != "bags" && h.Location != "mail") || h.Count == nil {
			continue
		}
		k := ""
		if h.Key != nil {
			k = normKey(*h.Key)
		}
		if k == "" && h.ItemID != nil {
			k = strconv.Itoa(*h.ItemID)
		}
		if listed[k] {
			continue
		}
		if h.Location == "bags" && h.Slots != nil {
			n += *h.Slots
			continue
		}
		stack := 0
		if h.ItemID != nil {
			stack = stacks[*h.ItemID]
		}
		n += slotsFor(int64(*h.Count), stack, *h.Count > 1)
	}
	return n
}

// slots is the bag slots a plan line's buys take: a carry is a stacking
// commodity, anything else one a unit unless its stack size says more.
func (it PlanItem) slots(stacks map[int]int) int {
	return slotsFor(int64(it.Qty), stacks[it.ItemID], it.Method == "carry")
}

// trimToRoom drops the plan lines whose post isn't worth listing
// (postShortfall, relisted every intervalH; never a probe, whose low p is
// why it is probed, as in the advice), then keeps the best by value
// per post while cost fits room (unit names what room counts in the reasons); what it drops stays
// cash. It returns why each dropped line went. Pure.
func trimToRoom(mps []*MethodPlan, room, intervalH int, cost func(PlanItem) int, unit string) []string {
	type ref struct {
		mp *MethodPlan
		it PlanItem
	}
	var all []ref
	for _, mp := range mps {
		for _, it := range mp.Items {
			all = append(all, ref{mp, it})
		}
		mp.Items, mp.Spent, mp.Expected, mp.Probes = []PlanItem{}, 0, 0, 0
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].it.postValue() > all[j].it.postValue() })
	var dropped []string
	used := 0
	for _, r := range all {
		v := r.it.postValue()
		pp, day := r.it.postRule(intervalH)
		short := postShortfall(pp, day)
		switch {
		case short != "" && !r.it.Probe:
			dropped = append(dropped, fmt.Sprintf("%s (%s): a post relisted for %dh expects %s (sells with p %.2f), %s", r.it.Name, r.mp.Method, PostRuleH, money(day), pp, short))
			continue
		case used+cost(r.it) > room:
			dropped = append(dropped, fmt.Sprintf("%s (%s): over the %s (takes %d; a post expects %s)", r.it.Name, r.mp.Method, unit, cost(r.it), money(v)))
			continue
		}
		used += cost(r.it)
		mp := r.mp
		mp.Items = append(mp.Items, r.it)
		mp.Spent += r.it.spend()
		mp.Expected += r.it.Expected
		if r.it.Probe {
			mp.Probes += r.it.spend()
		}
	}
	return dropped
}
