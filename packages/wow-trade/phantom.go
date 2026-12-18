// Stock the books invented: own stock that the game doesn't have.
package main

import (
	"fmt"
	"sort"
	"strings"
)

// phantomStock lists the items with more units in the ledger than the bank
// alt holds, where own stock that no letter brought makes up some of them:
// the ledger most likely misread the logs. Items used, worn or turned in are
// also missing from the game, but came from a buy or a letter. Empty while
// letters wait in the mailbox, as sales and returns in them are not in the
// logs yet.
func phantomStock(lots []BookLot, events []BookEvent, hs []Holding) []string {
	real := map[string]int64{}
	for _, h := range hs {
		if !sameCharacter(h.Character, BankAlt) {
			continue
		}
		if h.Location == "gold" && (h.MailLettersTotal == nil || *h.MailLettersTotal > 0) {
			return nil
		}
		if h.Key != nil && h.Count != nil {
			real[strings.TrimSuffix(*h.Key, ":")] += int64(*h.Count)
		}
	}
	ledger, own, names := map[string]int64{}, map[string]int64{}, map[string]string{}
	byID := map[int]string{}
	for _, l := range lots {
		if l.Key != nil {
			k := strings.TrimSuffix(*l.Key, ":")
			byID[l.ID], names[k] = k, l.Item
			ledger[k] += l.Held + l.Listed
		}
	}
	for _, e := range events {
		if e.Kind != "own_stock" {
			continue
		}
		for _, p := range e.Pieces {
			if k, ok := byID[p.Lot]; ok {
				own[k] += p.Units
			}
		}
	}
	var out []string
	for k, n := range own {
		if extra := min(ledger[k]-real[k], n); extra > 0 {
			out = append(out, fmt.Sprintf("%s x%d", names[k], extra))
		}
	}
	sort.Strings(out)
	return out
}
