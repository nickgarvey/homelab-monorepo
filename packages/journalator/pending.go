package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
)

// Auction house mail is kept 30 days, so a letter's days left say when it
// was sent: at the purchase.
const auctionMailDays = 30

// pendingStore marks the buyer invoices made from purchase letters still in
// the mail (Entry.Store), apart from Journalator's own logs.
const pendingStore = "Holdings"

// loadPendingBuys reads the purchase letters our addon's holdings snapshot
// saw in each character's mailbox (AUCTIONATOR_NEUTRAL_HOUSE_HOLDINGS in
// AuctionatorNeutralHouse.lua, mail.purchases) as buyer invoices. Journalator
// logs a purchase only when its item is taken from the letter, so until then
// the buy is in no log; a letter taken is gone from the next snapshot, and
// Journalator's own invoice stands in for it. A missing file gives none.
func loadPendingBuys(path string) ([]Entry, error) {
	src, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	globals, err := ParseSavedVariables(string(src))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return pendingBuys(globals), nil
}

func pendingBuys(globals map[string]Value) []Entry {
	root, _ := globals["AUCTIONATOR_NEUTRAL_HOUSE_HOLDINGS"].(*Table)
	if root == nil {
		return nil
	}
	var out []Entry
	for _, ck := range root.SortedKeys() {
		mail := getTable(getTable(root, keyString(ck)), "mail")
		updated, ok := getInt(mail, "updated")
		purchases := getTable(mail, "purchases")
		if !ok || purchases == nil {
			continue
		}
		for _, v := range purchases.Array() {
			p, _ := v.(*Table)
			character := getString(p, "character")
			value, okValue := getInt(p, "value")
			count, okCount := getInt(p, "count")
			days, okDays := getFloat(p, "daysLeft")
			if character == "" || !okValue || !okCount || count <= 0 || !okDays {
				continue
			}
			at := updated - int64(math.Round((auctionMailDays-days)*86400))
			f := NewTable()
			source := NewTable()
			_ = source.Set("character", character)
			for _, kv := range []struct {
				k string
				v Value
			}{
				{"invoiceType", "buyer"}, {"itemName", getString(p, "name")}, {"playerName", getString(p, "seller")},
				{"value", value}, {"count", count}, {"time", at}, {"itemLink", getString(p, "link")},
				{"source", source}, {"pending", true},
			} {
				_ = f.Set(kv.k, kv.v)
			}
			out = append(out, Entry{Section: "Invoices", Store: pendingStore, Archive: "mail", Fields: f})
		}
	}
	return out
}

// getFloat reads a number field.
func getFloat(t *Table, k string) (float64, bool) {
	if t == nil {
		return 0, false
	}
	switch v := t.Get(k).(type) {
	case int64:
		return float64(v), true
	case float64:
		return v, true
	}
	return 0, false
}

// pendingPathFor is AuctionatorNeutralHouse.lua: --item-data when given,
// else the file next to Journalator.lua.
func pendingPathFor(journalator, flagPath string) string {
	if flagPath != "" {
		return flagPath
	}
	return filepath.Join(filepath.Dir(journalator), "AuctionatorNeutralHouse.lua")
}
