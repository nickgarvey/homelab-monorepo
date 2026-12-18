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

	letters := func(n int) *int { return &n }
	in = fresh()
	in.Holdings[0].MailLetters, in.Holdings[0].MailLettersTotal = letters(100), letters(100)
	if cs := freshChecks(in); !freshOK(cs) {
		t.Errorf("an inbox with no letters waiting failed: %+v", cs)
	}
	in.Holdings[0].MailLettersTotal = letters(112)
	if cs := freshChecks(in); freshOK(cs) || !strings.Contains(find(cs, "mailbox").Detail, "12 letters wait behind the 100 shown") {
		t.Errorf("letters waiting behind a full inbox passed: %+v", cs)
	}

	in = fresh()
	in.Holdings[3].Updated = at(9 * time.Hour) // 116 is still the last visited
	in.Holdings[4].Updated = at(20 * time.Hour)
	if cs := freshChecks(in); freshOK(cs) || find(cs, "auctions 116").OK {
		t.Error("last-visited house older than the interval passed")
	}

	// A visit to a house with no auctions shows only as its auction_house line.
	in = fresh()
	in.Holdings[3].Updated = at(12 * time.Hour)
	in.Holdings[4] = Holding{Character: "Bankalt-Gur", Location: "auction_house", House: house(110), Updated: at(5 * time.Minute)}
	if cs := freshChecks(in); !freshOK(cs) || !find(cs, "auctions 110").OK || find(cs, "auctions 110").Warn {
		t.Errorf("a visit to a house with no auctions was not counted: %+v", cs)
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
	in.Buy = true
	in.Scan = &ScanInfo{Realm: ScanRealmAlliance, NewestDay: 2529, NewestDate: "2026-12-04", Today: 2529}
	if cs := freshChecks(in); freshOK(cs) || find(cs, "scan 110").OK {
		t.Error("an hour-old scan passed before a buy")
	}
	in.ScanSaved = now.Add(-10 * time.Minute)
	if cs := freshChecks(in); !freshOK(cs) {
		t.Errorf("fresh scan failed: %+v", cs)
	}
	// Saved a minute ago, but the house's table is from yesterday: a /reload
	// elsewhere saves the file without rescanning it.
	in.Scan = &ScanInfo{Realm: ScanRealmAlliance, NewestDay: 2528, NewestDate: "2026-12-03", Today: 2529}
	if cs := freshChecks(in); freshOK(cs) || !strings.Contains(find(cs, "scan 110").Detail, "not today") {
		t.Errorf("yesterday's table passed: %+v", cs)
	}
	// 110 never scanned.
	in.Scan = nil
	if cs := freshChecks(in); freshOK(cs) || !strings.Contains(find(cs, "scan 110").Detail, "Alliance auctioneer") {
		t.Errorf("missing 110 table passed: %+v", cs)
	}
}

func TestScanCheckHouse(t *testing.T) {
	now := time.Date(2026, 12, 5, 5, 0, 0, 0, time.UTC)
	info := &ScanInfo{Realm: ScanRealmNeutral, NewestDay: 2529, NewestDate: "2026-12-04", Today: 2529}
	if c := scanCheckHouse(now, now.Add(-5*time.Minute), info, HouseBlackwater); !c.OK || c.Name != "scan 116" || !strings.Contains(c.Detail, "PvP Neutral") {
		t.Errorf("fresh 116: %+v", c)
	}
	old := *info
	old.NewestDay, old.NewestDate = 2528, "2026-12-03"
	if c := scanCheckHouse(now, now.Add(-5*time.Minute), &old, HouseBlackwater); c.OK || !strings.Contains(c.Detail, "Booty Bay auctioneer") {
		t.Errorf("old 116: %+v", c)
	}
	if scanRealm(HouseAlliance) != ScanRealmAlliance || scanRealm(HouseBlackwater) != ScanRealmNeutral {
		t.Error("realms")
	}
}
