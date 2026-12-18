// Bargain lists made in the game become plan records: Bargains.lua saves each
// shopping list it makes after a scan (AUCTIONATOR_NEUTRAL_HOUSE_BARGAINS),
// and `wow-addons bargains` reads them, so journalator ledger tags their buys
// with the bargain method and the advice knows where to list them.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// BargainList is one list Bargains.lua made, as `wow-addons bargains` prints it.
type BargainList struct {
	Name    string `json:"name"`
	Created int64  `json:"created"` // unix time
	House   int    `json:"house"`   // where it was scanned and is bought
	Items   []struct {
		ID   int    `json:"id"`
		Key  string `json:"key"`
		Name string `json:"name"`
		Cap  int64  `json:"cap"`
		List int64  `json:"list"`
		Sell int    `json:"sell"`
	} `json:"items"`
}

func parseBargainLists(r io.Reader) ([]BargainList, error) {
	var out []BargainList
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var l BargainList
		if err := json.Unmarshal(line, &l); err != nil {
			return nil, fmt.Errorf("wow-addons bargains: %v", err)
		}
		out = append(out, l)
	}
	return out, sc.Err()
}

// bargainRecord is a list as a plan record: one unit of each item, bought on
// the list's house at most at its cap.
func bargainRecord(l BargainList) ([]byte, error) {
	type recItem struct {
		ItemID    int    `json:"item_id"`
		Key       string `json:"key"`
		Name      string `json:"name"`
		Method    string `json:"method"`
		BuyHouse  int    `json:"buy_house"`
		SellHouse int    `json:"sell_house"`
		Qty       int    `json:"qty"`
		MaxUnit   int64  `json:"max_unit"`
		ListUnit  int64  `json:"list_unit"`
	}
	rec := struct {
		Name      string    `json:"name"`
		Created   int64     `json:"created"`
		IntervalH int       `json:"interval_h"` // 0: leaves the advice's interval to the plans
		Items     []recItem `json:"items"`
	}{Name: l.Name, Created: l.Created}
	for _, it := range l.Items {
		rec.Items = append(rec.Items, recItem{it.ID, it.Key, it.Name, "bargain", l.House, it.Sell, 1, it.Cap, it.List})
	}
	b, err := json.MarshalIndent(rec, "", "  ")
	return append(b, '\n'), err
}

// importBargains writes each saved bargain list not yet in dir as a plan
// record, <UTC>-bargains.json; it returns how many it wrote.
func importBargains(dir string, lists []BargainList) (int, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}
	n := 0
	for _, l := range lists {
		if l.Created == 0 || len(l.Items) == 0 {
			continue
		}
		path := filepath.Join(dir, time.Unix(l.Created, 0).UTC().Format("20060102T150405Z")+"-bargains.json")
		if _, err := os.Stat(path); err == nil {
			continue
		}
		b, err := bargainRecord(l)
		if err != nil {
			return n, err
		}
		if err := os.WriteFile(path, b, 0o644); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// syncBargains reads the saved bargain lists and imports them; a failure is
// reported on stderr, never fatal (no lists yet is the normal case at first).
func syncBargains() {
	var stdout, stderr bytes.Buffer
	cmd := exec.Command("wow-addons", "bargains")
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" && !strings.Contains(msg, "no bargain lists") {
			fmt.Fprintf(os.Stderr, "bargain lists not read: %s\n", msg)
		}
		return
	}
	lists, err := parseBargainLists(&stdout)
	if err == nil {
		var n int
		n, err = importBargains(plansDir(), lists)
		if n > 0 {
			fmt.Fprintf(os.Stderr, "imported %d bargain list(s) as plan records\n", n)
			pushPlans()
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "bargain lists not imported: %v\n", err)
	}
}
