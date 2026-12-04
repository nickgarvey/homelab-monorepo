package main

import (
	"strings"
	"testing"
	"time"
)

func TestFreshChecks(t *testing.T) {
	now := time.Date(2026, 12, 4, 6, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *int64 { v := now.Add(-d).Unix(); return &v }
	house := func(h int) *int { return &h }
	fresh := func() FreshInput {
		return FreshInput{
			Now: now, IntervalH: 8,
			Holdings: []Holding{
				{Character: "Bankalt-Gur", Location: "gold", Updated: at(5 * time.Minute)},
				{Character: "Bankalt-Gur", Location: "bags", Updated: at(5 * time.Minute)},
				{Character: "Bankalt-Gur", Location: "mail", Updated: at(6 * time.Minute)},
				{Character: "Bankalt-Gur", Location: "auction", House: house(116), Updated: at(10 * time.Minute)},
				{Character: "Bankalt-Gur", Location: "auction", House: house(110), Updated: at(20 * time.Hour)},
				{Character: "Fug-Gur", Location: "gold", Updated: at(50 * time.Hour)},
			},
			JournalSaved: now.Add(-4 * time.Minute),
			ScanSaved:    now.Add(-time.Hour),
			Collector:    map[int]time.Time{110: now.Add(-50 * time.Minute), 116: now.Add(-55 * time.Minute)},
		}
	}
	find := func(cs []Check, name string) Check {
		for _, c := range cs {
			if c.Name == name {
				return c
			}
		}
		t.Fatalf("no check %q in %+v", name, cs)
		return Check{}
	}

	cs := freshChecks(fresh())
	if !freshOK(cs) {
		t.Fatalf("fresh data failed: %+v", cs)
	}
	if c := find(cs, "auctions 110"); !c.Warn {
		t.Errorf("the other house's old auctions should be a note: %+v", c)
	}

	in := fresh()
	in.Holdings = nil
	in.HoldingsNote = "no holdings"
	if cs := freshChecks(in); freshOK(cs) || !strings.Contains(find(cs, "holdings").Detail, "/reload") {
		t.Errorf("missing holdings: %+v", cs)
	}

	in = fresh()
	in.Holdings[0].Updated = at(45 * time.Minute)
	if cs := freshChecks(in); freshOK(cs) || find(cs, "holdings gold").OK {
		t.Error("old gold passed")
	}

	in = fresh()
	in.Holdings[3].Updated = at(9 * time.Hour) // 116 is still the last visited
	in.Holdings[4].Updated = at(20 * time.Hour)
	if cs := freshChecks(in); freshOK(cs) || find(cs, "auctions 116").OK {
		t.Error("last-visited house older than the interval passed")
	}

	in = fresh()
	in.JournalSaved = now.Add(-20 * time.Minute)
	if cs := freshChecks(in); freshOK(cs) || !strings.Contains(find(cs, "journalator").Detail, "before the holdings") {
		t.Errorf("journalator older than holdings passed: %+v", cs)
	}

	in = fresh()
	in.Collector[116] = now.Add(-3 * time.Hour)
	if cs := freshChecks(in); freshOK(cs) || !strings.Contains(find(cs, "collector 116").Detail, "sync") {
		t.Error("old collector passed")
	}

	in = fresh()
	in.Buy, in.BuyHouses = true, []int{110}
	in.Scans = map[int]*ScanInfo{110: {Realm: ScanRealmAlliance, NewestDay: 2529, NewestDate: "2026-12-04", Today: 2529}}
	if cs := freshChecks(in); freshOK(cs) || find(cs, "scan 110").OK {
		t.Error("an hour-old scan passed before a buy")
	}
	in.ScanSaved = now.Add(-10 * time.Minute)
	if cs := freshChecks(in); !freshOK(cs) {
		t.Errorf("fresh scan failed: %+v", cs)
	}
	// Saved a minute ago, but the house's table is from yesterday: a /reload
	// elsewhere saves the file without rescanning it.
	in.Scans[110] = &ScanInfo{Realm: ScanRealmAlliance, NewestDay: 2528, NewestDate: "2026-12-03", Today: 2529}
	if cs := freshChecks(in); freshOK(cs) || !strings.Contains(find(cs, "scan 110").Detail, "not today") {
		t.Errorf("yesterday's table passed: %+v", cs)
	}
	// A house never scanned.
	in.BuyHouses = []int{110, 116}
	in.Scans[110].NewestDay = 2529
	if cs := freshChecks(in); freshOK(cs) || !strings.Contains(find(cs, "scan 116").Detail, "Booty Bay") {
		t.Errorf("missing 116 table passed: %+v", cs)
	}
}
