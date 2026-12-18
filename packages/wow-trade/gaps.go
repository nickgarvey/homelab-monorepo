// The books' opening gold is pinned, and gold the logs don't explain is
// booked on the day it appeared. Without that, whatever the logs lack (a game
// crash drops everything since the last save) would move the opening gold,
// which is otherwise worked back from today's.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const (
	// MinGap is the least unexplained gold, in copper, recorded as a gap.
	// Less is booked at the snapshot until it adds up.
	MinGap = 20000
	// gapSame is how close two snapshots' differences must be to be the same
	// gap.
	gapSame = 10000
)

// BookGap is gold that appeared (or went, if negative) between two holdings
// snapshots with no log entry for it.
type BookGap struct {
	From int64  `json:"from"`
	To   int64  `json:"to"` // the first snapshot with it: the day it is booked
	Gold int64  `json:"gold"`
	Note string `json:"note,omitempty"`
}

// BookState is book-gaps.json.
type BookState struct {
	Opening int64 `json:"opening"` // gold before the first event
	// First is that event's time. Journalator never deletes entries, so a
	// log that starts at another time has lost some (checkFirst).
	First int64     `json:"first"`
	Last  int64     `json:"last"` // the newest snapshot the books agreed with
	Gaps  []BookGap `json:"gaps"`
	// Suspect is a difference that may still explain itself: purchases reach
	// the logs only when the mailbox is seen. It becomes a gap when a later
	// snapshot still has it and the mailbox was seen in between.
	Suspect *BookGap `json:"suspect,omitempty"`
	// Phantom is the invented stock last notified of (phantomStock), so each
	// list is notified of once.
	Phantom string `json:"phantom,omitempty"`
}

// checkFirst refuses logs that don't start at the event the opening is pinned
// to.
func checkFirst(st *BookState, first int64) error {
	if first == st.First {
		return nil
	}
	at := func(t int64) string { return time.Unix(t, 0).Format("2006-01-02 15:04:05") }
	return fmt.Errorf("the logs start at %s, not %s as before: restore Journalator.lua from %s, or set \"first\" in %s if this is right",
		at(first), at(st.First), bucketURL("saves/"), bucketURL(filepath.Base(gapsPath())))
}

// reconcile compares the opening gold the snapshot implies with the pinned
// one and the gaps. It updates the state and returns the gold still
// unexplained, to book at the snapshot, and the gap it recorded, if any. mailAt
// is when the mailbox was last seen.
func reconcile(st *BookState, implied, snapAt, mailAt int64) (int64, *BookGap) {
	diff := implied - st.Opening
	for _, g := range st.Gaps {
		if g.To <= snapAt {
			diff -= g.Gold
		}
	}
	switch {
	case max(diff, -diff) < MinGap:
		st.Suspect = nil
		st.Last = max(st.Last, snapAt)
	case st.Suspect != nil && snapAt > st.Suspect.To && mailAt > st.Suspect.To && max(diff-st.Suspect.Gold, st.Suspect.Gold-diff) < gapSame:
		g := *st.Suspect
		st.Gaps = append(st.Gaps, g)
		st.Suspect = nil
		st.Last = max(st.Last, snapAt)
		return diff - g.Gold, &g
	case st.Suspect == nil || max(diff-st.Suspect.Gold, st.Suspect.Gold-diff) >= gapSame:
		st.Suspect = &BookGap{From: st.Last, To: snapAt, Gold: diff}
	}
	return diff, nil
}

func gapsPath() string {
	return filepath.Join(home(), ".local/share/wow-trade/book-gaps.json")
}

func readBookState(path string) (*BookState, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var st BookState
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	return &st, nil
}

func writeBookState(path string, st *BookState) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(b, '\n'))
}

// gapEvents are the gaps, and the rest at the snapshot, as ledger events.
func gapEvents(st *BookState, rest, snapAt int64) []BookEvent {
	var out []BookEvent
	add := func(kind string, at, gold int64, what string) {
		if gold != 0 {
			out = append(out, BookEvent{Time: at, Kind: kind, Item: &what, Gold: gold})
		}
	}
	for _, g := range st.Gaps {
		what := g.Note
		if what == "" {
			what = "Not in the logs since " + time.Unix(g.From, 0).Format("2006-01-02 15:04")
		}
		add("unreconciled", g.To, g.Gold, what)
	}
	if st.Suspect != nil {
		// Most likely purchases still to collect: not income or expense yet.
		add("in_transit", snapAt, rest, "Not in the logs yet, such as purchases still in the mail")
	} else {
		add("unreconciled", snapAt, rest, "Not in the logs at the last save")
	}
	return out
}
