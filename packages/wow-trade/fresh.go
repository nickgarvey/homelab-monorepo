// The freshness gate: is the data recent enough to plan on? Each check says
// what the user must do when it is not.
package main

import (
	"fmt"
	"io"
	"sort"
	"time"
)

// FreshInput is everything the gate looks at, gathered by gatherFresh.
type FreshInput struct {
	Now          time.Time
	IntervalH    int
	Buy          bool // a buy is about to happen: the scan of 110 must be fresh too
	Holdings     []Holding
	HoldingsNote string // why holdings are unavailable, if they are
	JournalSaved time.Time
	ScanSaved    time.Time
	Scan         *ScanInfo         // 110's scan table; nil when missing
	Collector    map[int]time.Time // newest local snapshot per house
}

// Check is one line of the verdict.
type Check struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Warn   bool   `json:"warn,omitempty"` // shown, but does not fail the gate
	Age    string `json:"age,omitempty"`
	Detail string `json:"detail"`
}

const refreshHint = "on " + BankAlt + ": open the mailbox, open the auctioneer, then /reload"

func ago(now, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return dur(now.Sub(t))
}

// freshChecks evaluates the gate. It is pure, for the tests.
func freshChecks(in FreshInput) []Check {
	var out []Check
	interval := time.Duration(in.IntervalH) * time.Hour

	// Holdings of the bank alt, by location.
	updated := map[string]time.Time{}
	auctions := map[int]time.Time{}
	var newestHolding time.Time
	found := false
	// Letters the inbox showed, and those waiting on the server behind it.
	shown, waiting := 0, 0
	for _, h := range in.Holdings {
		if !sameCharacter(h.Character, BankAlt) || h.Updated == nil {
			continue
		}
		found = true
		if h.Location == "gold" && h.MailLetters != nil && h.MailLettersTotal != nil {
			shown, waiting = *h.MailLetters, *h.MailLettersTotal-*h.MailLetters
		}
		t := time.Unix(*h.Updated, 0)
		if t.After(newestHolding) {
			newestHolding = t
		}
		if (h.Location == "auction" || h.Location == "auction_house") && h.House != nil {
			if t.After(auctions[*h.House]) {
				auctions[*h.House] = t
			}
			continue
		}
		if t.After(updated[h.Location]) {
			updated[h.Location] = t
		}
	}
	if !found {
		detail := "no holdings snapshot for " + BankAlt
		if in.HoldingsNote != "" {
			detail += " (" + in.HoldingsNote + ")"
		}
		out = append(out, Check{Name: "holdings", Detail: detail + "; log in " + refreshHint})
	} else {
		for _, loc := range []string{"gold", "bags", "mail"} {
			t, ok := updated[loc]
			switch {
			case !ok && loc == "gold":
				out = append(out, Check{Name: "holdings " + loc, Detail: "not recorded; " + refreshHint})
			case !ok:
				out = append(out, Check{Name: "holdings " + loc, OK: true, Warn: true, Detail: "no lines (empty, or not read yet)"})
			case in.Now.Sub(t) > FreshHoldings:
				out = append(out, Check{Name: "holdings " + loc, Age: ago(in.Now, t),
					Detail: fmt.Sprintf("older than %s; %s", dur(FreshHoldings), refreshHint)})
			default:
				out = append(out, Check{Name: "holdings " + loc, OK: true, Age: ago(in.Now, t), Detail: "fresh"})
			}
		}
		// A full inbox hides the letters behind it: their gold and items are
		// in no holding, and the plan's buys would wait there too.
		if waiting > 0 {
			out = append(out, Check{Name: "mailbox",
				Detail: fmt.Sprintf("full: %d letters wait behind the %d shown, unread; on %s take letters from the mailbox, then /reload",
					waiting, shown, BankAlt)})
		}
		// Auctions: the house visited last must be within one interval; the
		// other is shown, and a visit asked for when it is older.
		houses := make([]int, 0, len(auctions))
		for h := range auctions {
			houses = append(houses, h)
		}
		sort.Slice(houses, func(i, j int) bool { return auctions[houses[i]].After(auctions[houses[j]]) })
		if len(houses) == 0 {
			out = append(out, Check{Name: "auctions", OK: true, Warn: true,
				Detail: "no auctions recorded at either house (none listed, or the auctioneer not opened since the addon update)"})
		}
		for i, h := range houses {
			t := auctions[h]
			name := fmt.Sprintf("auctions %d", h)
			stale := in.Now.Sub(t) > interval
			switch {
			case i == 0 && stale:
				out = append(out, Check{Name: name, Age: ago(in.Now, t),
					Detail: fmt.Sprintf("the last-visited house, older than the %dh interval; open its auctioneer on %s, then /reload", in.IntervalH, BankAlt)})
			case i == 0:
				out = append(out, Check{Name: name, OK: true, Age: ago(in.Now, t), Detail: "last visited; fresh"})
			case stale:
				out = append(out, Check{Name: name, OK: true, Warn: true, Age: ago(in.Now, t),
					Detail: fmt.Sprintf("older than the %dh interval: snapshot plus Journalator since; a visit would refresh it", in.IntervalH)})
			default:
				out = append(out, Check{Name: name, OK: true, Age: ago(in.Now, t), Detail: "fresh"})
			}
		}
	}

	// Journalator must have saved at the same /reload as the holdings.
	switch {
	case in.JournalSaved.IsZero():
		out = append(out, Check{Name: "journalator", Detail: "Journalator.lua not found; is Journalator installed?"})
	case found && in.JournalSaved.Before(newestHolding.Add(-FreshSaveSlack)):
		out = append(out, Check{Name: "journalator", Age: ago(in.Now, in.JournalSaved),
			Detail: "saved before the holdings snapshot; /reload so both save together"})
	case in.Now.Sub(in.JournalSaved) > FreshHoldings:
		out = append(out, Check{Name: "journalator", Age: ago(in.Now, in.JournalSaved),
			Detail: fmt.Sprintf("older than %s; %s", dur(FreshHoldings), refreshHint)})
	default:
		out = append(out, Check{Name: "journalator", OK: true, Age: ago(in.Now, in.JournalSaved), Detail: "fresh"})
	}

	for _, h := range []int{HouseAlliance, HouseBlackwater} {
		t := in.Collector[h]
		name := fmt.Sprintf("collector %d", h)
		switch {
		case t.IsZero():
			out = append(out, Check{Name: name, Detail: "no local snapshots; run `wow-trade sync`"})
		case in.Now.Sub(t) > FreshCollector:
			out = append(out, Check{Name: name, Age: ago(in.Now, t),
				Detail: fmt.Sprintf("older than %s; run `wow-trade sync` (if still old, the collector is behind: k8s/manifests/mcp-wow-ah)", dur(FreshCollector))})
		default:
			out = append(out, Check{Name: name, OK: true, Age: ago(in.Now, t), Detail: "fresh"})
		}
	}

	if in.Buy {
		out = append(out, scanCheck(in.Now, in.ScanSaved, in.Scan))
	}
	return out
}

func freshOK(cs []Check) bool {
	for _, c := range cs {
		if !c.OK {
			return false
		}
	}
	return true
}

// lastVisitedHouse is the house of the bank alt's newest auction snapshot
// (its last auctioneer visit), 0 when none is recorded.
func lastVisitedHouse(hs []Holding) int {
	house, newest := 0, int64(0)
	for _, h := range hs {
		if (h.Location == "auction" || h.Location == "auction_house") && h.House != nil && h.Updated != nil &&
			sameCharacter(h.Character, BankAlt) && *h.Updated > newest {
			house, newest = *h.House, *h.Updated
		}
	}
	return house
}

func gatherFresh(now time.Time, intervalH int, buy bool) (FreshInput, error) {
	in := FreshInput{Now: now, IntervalH: intervalH, Buy: buy, Collector: map[int]time.Time{}}
	h, note, err := readHoldings()
	if err != nil {
		return in, err
	}
	in.Holdings, in.HoldingsNote = h, note
	in.JournalSaved = savedVarTime("Journalator.lua")
	if in.Buy {
		in.ScanSaved, in.Scan = gatherScan()
	}
	for _, house := range []int{HouseAlliance, HouseBlackwater} {
		in.Collector[house] = newestSnapshot(wowahRoot(), house)
	}
	return in, nil
}

func writeFreshText(w io.Writer, cs []Check) {
	for _, c := range cs {
		mark := "ok   "
		if !c.OK {
			mark = "STALE"
		} else if c.Warn {
			mark = "note "
		}
		a := ""
		if c.Age != "" {
			a = " (" + c.Age + " old)"
		}
		fmt.Fprintf(w, "%s %-17s %s%s\n", mark, c.Name, c.Detail, a)
	}
	if freshOK(cs) {
		fmt.Fprintln(w, "\nverdict: fresh, go ahead")
	} else {
		fmt.Fprintln(w, "\nverdict: STALE. Stop and ask the user to refresh what is marked above, then run `wow-trade fresh` again.")
	}
}

// scanCheck is the buy check on 110, where most picks are bought; see
// scanCheckHouse.
func scanCheck(now, saved time.Time, info *ScanInfo) Check {
	return scanCheckHouse(now, saved, info, HouseAlliance)
}

// scanCheckHouse is the buy check on a house picks are bought on: its
// Auctionator table was scanned today (the client's scan day) and the file
// saved within FreshScan. The file's save time alone says nothing about a
// table: every /reload saves it, with the other house's old scan inside.
// Pure, for the tests; info is nil when the table is missing.
func scanCheckHouse(now, saved time.Time, info *ScanInfo, house int) Check {
	realm := scanRealm(house)
	name := fmt.Sprintf("scan %d", house)
	hint := "scan at the Alliance auctioneer, then /reload"
	if house == HouseBlackwater {
		hint = "scan at the Booty Bay auctioneer, then /reload"
	}
	switch {
	case saved.IsZero():
		return Check{Name: name, Detail: "Auctionator.lua not found; " + hint}
	case info == nil:
		return Check{Name: name, Detail: fmt.Sprintf("no %s table in the scan; %s", realm, hint)}
	case info.Today != 0 && info.NewestDay < info.Today:
		return Check{Name: name, Age: ago(now, saved),
			Detail: fmt.Sprintf("the %s table is from %s, not today; %s", realm, info.NewestDate, hint)}
	case now.Sub(saved) > FreshScan:
		return Check{Name: name, Age: ago(now, saved),
			Detail: fmt.Sprintf("saved over %s ago; %s", dur(FreshScan), hint)}
	}
	return Check{Name: name, OK: true, Age: ago(now, saved),
		Detail: fmt.Sprintf("fresh (%s table of %s)", realm, info.NewestDate)}
}

// scanRealm is Auctionator's table for a house (our AuctionatorNeutralHouse
// addon files Blackwater under PvP Neutral).
func scanRealm(house int) string {
	if house == HouseBlackwater {
		return ScanRealmNeutral
	}
	return ScanRealmAlliance
}

// gatherScan reads 110's scan table for the buy check.
func gatherScan() (time.Time, *ScanInfo) { return gatherScanHouse(HouseAlliance) }

// gatherScanHouse reads one house's scan table for the buy check.
func gatherScanHouse(house int) (time.Time, *ScanInfo) {
	saved := savedVarTime("Auctionator.lua")
	if saved.IsZero() {
		return saved, nil
	}
	if _, info, err := readScan(scanRealm(house), nil); err == nil {
		return saved, info
	}
	return saved, nil
}
