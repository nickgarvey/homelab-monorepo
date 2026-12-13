package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Journalator logs a post's deposit as the game quotes it
// (C_AuctionHouse.CalculateCommodityDeposit / CalculateItemDeposit). For a
// commodity on Blackwater the quote is the neutral rate (25/100/300% of the
// vendor sell price) but the purse is charged the faction rate, a fifth of
// it (docs/wow-forever-auction-house.md, "Fees").
const neutralCommodityQuote = 5

// chargedDeposit is what a post quoted at dep took from the purse.
func chargedDeposit(dep int64, house int, commodity bool) int64 {
	if dep <= 0 || house != houseNeutral || !commodity {
		return dep
	}
	return max(1, dep/neutralCommodityQuote)
}

// chargeDeposits sets each post's deposit to what it was charged, keeping a
// quote that differs as deposit_quoted. It runs after annotate, which tells
// the house from the quote.
func chargeDeposits(entries []Entry, anns []Ann, data *ItemData, commodities map[int64]bool) {
	for i, e := range entries {
		if e.Section != "Posting" || !anns[i].HasID {
			continue
		}
		id := anns[i].ItemID
		quoted, ok := getInt(e.Fields, "deposit")
		if !ok {
			continue
		}
		// The collector's list, or else what stacks.
		commodity := commodities[id] || data != nil && data.Stack[id] > 1
		if dep := chargedDeposit(quoted, anns[i].House, commodity); dep != quoted {
			_ = e.Fields.Set("deposit", dep)
			_ = e.Fields.Set("deposit_quoted", quoted)
		}
	}
}

// wowTradeFile is a file wow-trade keeps in ~/.local/share/wow-trade.
func wowTradeFile(name string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local/share/wow-trade", name)
}

// loadCommodities reads the item ids the auction houses list as commodities,
// one a line (wow-trade books writes them from the collector's data). A
// missing file gives none.
func loadCommodities(path string) (map[int64]bool, error) {
	src, err := os.ReadFile(path)
	if path == "" || os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[int64]bool{}
	for _, f := range strings.Fields(string(src)) {
		id, err := strconv.ParseInt(f, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		out[id] = true
	}
	return out, nil
}

// estimatedStore marks the entries loadEstimates adds (Entry.Store).
const estimatedStore = "Estimated"

// loadEstimates reads entries written by hand for events Journalator lost (a
// game crash drops everything since the last save): JSON lines with the
// fields dump prints, "section" included. A missing file gives none.
func loadEstimates(path string) ([]Entry, error) {
	src, err := os.ReadFile(path)
	if path == "" || os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Entry
	sc := bufio.NewScanner(bytes.NewReader(src))
	for n := 1; sc.Scan(); n++ {
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", path, n, err)
		}
		section, _ := m["section"].(string)
		delete(m, "section")
		e := Entry{Section: section, Store: estimatedStore, Archive: filepath.Base(path), Fields: jsonTable(m)}
		if _, ok := e.Time(); !ok || section == "" {
			return nil, fmt.Errorf("%s:%d: an entry needs a section and a time", path, n)
		}
		out = append(out, e)
	}
	return out, sc.Err()
}

func jsonTable(m map[string]any) *Table {
	t := NewTable()
	for k, v := range m {
		switch x := v.(type) {
		case map[string]any:
			_ = t.Set(k, jsonTable(x))
		case float64:
			if x == math.Trunc(x) {
				_ = t.Set(k, int64(x))
			} else {
				_ = t.Set(k, x)
			}
		case string, bool:
			_ = t.Set(k, x)
		}
	}
	return t
}
