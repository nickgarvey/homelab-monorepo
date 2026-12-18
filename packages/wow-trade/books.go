// The bank alt's books as a Beancount ledger (beancount.go), built from
// journalator's ledger events, for the wow-books service
// (k8s/manifests/wow-books), which reads it from the RGW bucket wow-books.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// BookLot is a lot line of `journalator ledger --events`.
type BookLot struct {
	ID       int     `json:"id"`
	Item     string  `json:"item"`
	Key      *string `json:"key"`
	Units    int64   `json:"units"`
	Cost     int64   `json:"cost"`
	OwnStock bool    `json:"own_stock"`
	Held     int64   `json:"held"`
	Listed   int64   `json:"listed"`
	Bought   int64   `json:"bought"`
}

// BookPiece is units of one lot.
type BookPiece struct {
	Lot   int   `json:"lot"`
	Units int64 `json:"units"`
}

// BookEvent is an event line of `journalator ledger --events`.
type BookEvent struct {
	Time        int64       `json:"time"`
	Kind        string      `json:"kind"`
	Item        *string     `json:"item"`
	Units       int64       `json:"units"`
	Pieces      []BookPiece `json:"pieces"`
	Gold        int64       `json:"gold"`
	Deposit     int64       `json:"deposit"`
	Gross       int64       `json:"gross"`
	Cut         int64       `json:"cut"`
	DepositGain int64       `json:"deposit_gain"`
	Own         bool        `json:"own"`
}

func readBookLedger() ([]BookLot, []BookEvent, error) {
	cmd := exec.Command("journalator", "ledger", "--character", BankAlt, "--plans", plansDir(), "--events")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, nil, fmt.Errorf("journalator ledger: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return parseBookLedger(&stdout)
}

func parseBookLedger(r io.Reader) ([]BookLot, []BookEvent, error) {
	var lots []BookLot
	var events []BookEvent
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var t struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(line, &t); err != nil {
			return nil, nil, fmt.Errorf("journalator ledger: %v", err)
		}
		switch t.Type {
		case "lot":
			var l BookLot
			if err := json.Unmarshal(line, &l); err != nil {
				return nil, nil, fmt.Errorf("journalator ledger: %v", err)
			}
			lots = append(lots, l)
		case "event":
			var e BookEvent
			if err := json.Unmarshal(line, &e); err != nil {
				return nil, nil, fmt.Errorf("journalator ledger: %v", err)
			}
			events = append(events, e)
		}
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].Time < events[j].Time })
	return lots, events, sc.Err()
}

// Floors is each key's daily floor (copper), by UTC day "2006-01-02".
type Floors map[string]map[string]int64

// at is the key's floor on the day, else the nearest day after, else
// before; 0 when the collector never saw it.
func (f Floors) at(key, day string) int64 {
	days := f[key]
	if v, ok := days[day]; ok {
		return v
	}
	var after, before string
	for d := range days {
		if d > day && (after == "" || d < after) {
			after = d
		}
		if d < day && d > before {
			before = d
		}
	}
	if after != "" {
		return days[after]
	}
	if before != "" {
		return days[before]
	}
	return 0
}

func readFloors(keys []string, since time.Time) (Floors, error) {
	out := Floors{}
	if len(keys) == 0 {
		return out, nil
	}
	idSet := map[int]bool{}
	for _, k := range keys {
		idSet[keyItemID(k)] = true
	}
	ids := make([]int, 0, len(idSet))
	for id := range idSet {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	var rows []struct {
		Key   string `json:"key"`
		Day   string `json:"day"`
		Floor int64  `json:"floor"`
	}
	if err := runSQL("floor_daily.sql", map[string]any{
		"wowah_root": wowahRoot(), "ids": ids, "keys": strings.Join(keys, "|"), "since": since.Add(-48 * time.Hour),
	}, &rows); err != nil {
		return nil, err
	}
	for _, r := range rows {
		if out[r.Key] == nil {
			out[r.Key] = map[string]int64{}
		}
		out[r.Key][r.Day] = r.Floor
	}
	return out, nil
}

// unitValues is what one unit of each lot is carried at: its cost, or for
// stock that came in at no cost, the key's floor on the day it came in.
// Lots with no cost and no floor are carried at 0 and listed in unvalued.
func unitValues(lots []BookLot, floors Floors) (map[int]float64, []string) {
	vals := map[int]float64{}
	seen := map[string]bool{}
	var unvalued []string
	for _, l := range lots {
		if l.Units <= 0 {
			continue
		}
		if l.Cost > 0 || !l.OwnStock {
			vals[l.ID] = float64(l.Cost) / float64(l.Units)
			continue
		}
		var v int64
		if l.Key != nil {
			v = floors.at(*l.Key, time.Unix(l.Bought, 0).UTC().Format("2006-01-02"))
		}
		vals[l.ID] = float64(v)
		if v == 0 && !seen[l.Item] {
			seen[l.Item] = true
			unvalued = append(unvalued, l.Item)
		}
	}
	sort.Strings(unvalued)
	return vals, unvalued
}

// openingGold is the gold held before the first event: the snapshot's
// gold less every event's change to it up to the snapshot.
func openingGold(events []BookEvent, snapshotGold int64, snapAt time.Time) int64 {
	g := snapshotGold
	for _, e := range events {
		if e.Time <= snapAt.Unix() {
			g -= e.Gold
		}
	}
	return g
}

func defaultBooksPath() string {
	return filepath.Join(home(), ".local/share/wow-trade/books.beancount")
}

// runBooks builds the Beancount ledger from the bucket's newest game save,
// plans, estimates and gaps and the collector's floors, writes it to path and,
// with upload, puts it in the bucket.
func runBooks(now time.Time, path string, upload bool) error {
	if err := pullBooksData(); err != nil {
		return err
	}
	cleanup, err := useNewestSave()
	if err != nil {
		return err
	}
	defer cleanup()
	st, err := readBookState(gapsPath())
	if err != nil {
		return err
	}
	// The books stay as they are when the logs are damaged: say so, as the
	// save to restore is in the bucket.
	damaged := func(err error) error {
		if upload {
			notify("WoW books not updated: the auction logs are damaged", err.Error())
		}
		return err
	}
	// Without it deposits are judged by stack size alone: not worth failing.
	if err := updateCommodities(now); err != nil {
		fmt.Fprintf(os.Stderr, "commodities: %v\n", err)
	}
	lots, events, err := readBookLedger()
	if err != nil {
		return damaged(err)
	}
	if len(events) == 0 {
		return damaged(fmt.Errorf("no ledger events for %s", BankAlt))
	}
	if err := checkFirst(st, events[0].Time); err != nil {
		return damaged(err)
	}
	hs, missing, err := readHoldings()
	if err != nil {
		return err
	}
	var gold *int64
	var mailAt int64
	var snapAt time.Time
	for _, h := range hs {
		if h.Location == "gold" && sameCharacter(h.Character, BankAlt) && h.Gold != nil && h.Updated != nil {
			gold, snapAt = h.Gold, time.Unix(*h.Updated, 0)
			if h.MailUpdated != nil {
				mailAt = *h.MailUpdated
			}
		}
	}
	if gold == nil {
		return fmt.Errorf("no gold for %s in the holdings snapshot (%s)", BankAlt, missing)
	}
	// Every item's floors: no-cost stock is valued at them, and they are
	// the ledger's prices.
	keySet := map[string]bool{}
	var since int64 = math.MaxInt64
	for _, l := range lots {
		if l.Key != nil {
			keySet[strings.TrimSuffix(*l.Key, ":")] = true
			since = min(since, l.Bought)
		}
	}
	keys := make([]string, 0, len(keySet))
	for k := range keySet {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	floors := Floors{}
	if len(keys) > 0 {
		if floors, err = readFloors(keys, time.Unix(since, 0)); err != nil {
			return err
		}
	}
	vals, unvalued := unitValues(lots, floors)
	phantom := strings.Join(phantomStock(lots, events, hs), ", ")
	if phantom != "" {
		fmt.Fprintf(os.Stderr, "own stock the game doesn't have (the ledger misread the logs): %s\n", phantom)
	}
	newPhantom := phantom != "" && phantom != st.Phantom
	if phantom != "" {
		st.Phantom = phantom
	}
	rest, gap := reconcile(st, openingGold(events, *gold, snapAt), snapAt.Unix(), mailAt)
	events = append(events, gapEvents(st, rest, snapAt.Unix())...)
	sort.SliceStable(events, func(i, j int) bool { return events[i].Time < events[j].Time })
	var buf bytes.Buffer
	if err := writeBeancount(&buf, lots, events, vals, floors, st.Opening, bookInfo{
		generated: now, snapshot: snapAt, unvalued: unvalued,
	}, time.Local); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		return err
	}
	if !upload {
		return nil
	}
	// Only the uploaded books move the state: --out alone is a look.
	if err := writeBookState(gapsPath(), st); err != nil {
		return err
	}
	if err := uploadBooks(gapsPath(), filepath.Base(gapsPath()), "application/json"); err != nil {
		return err
	}
	if newPhantom {
		notify("WoW books: stock the game doesn't have", phantom)
	}
	if gap != nil {
		notify("WoW books: gold not in the logs", fmt.Sprintf("%s between %s and %s", money(gap.Gold),
			time.Unix(gap.From, 0).Format("Jan 2 15:04"), time.Unix(gap.To, 0).Format("Jan 2 15:04")))
	}
	return uploadBooks(path, booksObject, "text/plain; charset=utf-8")
}

// estimatesPath is journalator's default --estimates file.
func estimatesPath() string {
	return filepath.Join(home(), ".local/share/wow-trade/estimated.jsonl")
}
