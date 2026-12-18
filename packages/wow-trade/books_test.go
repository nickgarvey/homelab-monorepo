package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestFloorsAt(t *testing.T) {
	f := Floors{"1": {"2026-12-02": 10, "2026-12-05": 50}}
	for day, want := range map[string]int64{"2026-12-02": 10, "2026-12-04": 50, "2026-12-09": 50, "2026-12-01": 10} {
		if got := f.at("1", day); got != want {
			t.Errorf("at %s = %d, want %d", day, got, want)
		}
	}
	if f.at("2", "2026-12-02") != 0 {
		t.Error("unknown key valued")
	}
}

func TestUnitValues(t *testing.T) {
	gem := "200"
	lots := []BookLot{
		{ID: 0, Item: "Gem", Key: &gem, Units: 4, OwnStock: true, Bought: time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC).Unix()},
		{ID: 1, Item: "Ore", Units: 10, Cost: 1000},
		{ID: 2, Item: "Mystery", Units: 1, OwnStock: true},
	}
	vals, unvalued := unitValues(lots, Floors{"200": {"2026-12-03": 500}})
	if vals[0] != 500 || vals[1] != 100 || vals[2] != 0 {
		t.Errorf("values = %v", vals)
	}
	if len(unvalued) != 1 || unvalued[0] != "Mystery" {
		t.Errorf("unvalued = %v", unvalued)
	}
}

func TestOpeningGold(t *testing.T) {
	events := []BookEvent{{Time: 100, Gold: -1000}, {Time: 200, Gold: 5000}, {Time: 400, Gold: 7}}
	// At the snapshot (300) the first two had happened: 10000 - (-1000 + 5000).
	if got := openingGold(events, 10000, time.Unix(300, 0)); got != 6000 {
		t.Errorf("opening gold = %d, want 6000", got)
	}
}

func TestBeancount(t *testing.T) {
	for v, want := range map[int64]string{0: "0.00", 150 * e8PerCopper: "0.015", -123456789: "-1.23456789", 3e8: "3.00"} {
		if got := fmtE8(v); got != want {
			t.Errorf("fmtE8(%d) = %q, want %q", v, got, want)
		}
	}
	k1, k2 := "2589", "15215:12906,1"
	for _, c := range []struct {
		key  *string
		name string
		want string
	}{{&k1, "", "I2589"}, {&k2, "", "I15215.12906.1"}, {nil, "Odd Thing!", "NODD-THING"}} {
		if got := beanCommodity(c.key, c.name); got != c.want {
			t.Errorf("beanCommodity = %q, want %q", got, c.want)
		}
	}

	ore := "100"
	lots := []BookLot{{ID: 0, Item: "Ore", Key: &ore, Units: 3, Cost: 1000, Bought: 1000},
		{ID: 1, Item: "Gem", Units: 2, OwnStock: true, Bought: 1400}}
	events := []BookEvent{
		{Time: 1000, Kind: "buy", Units: 3, Pieces: []BookPiece{{0, 3}}, Gold: -1000},
		{Time: 1100, Kind: "post", Units: 3, Gold: -30, Deposit: 30},
		{Time: 1200, Kind: "sale", Units: 2, Pieces: []BookPiece{{0, 2}}, Gross: 900, Cut: 45, Deposit: -20, DepositGain: -5, Gold: 870},
		{Time: 1300, Kind: "mail_out", Units: 1, Pieces: []BookPiece{{0, 1}}, Gold: -500, Own: true},
		{Time: 1400, Kind: "mail_in", Units: 2, Pieces: []BookPiece{{1, 2}}, Own: true},
	}
	vals, _ := unitValues(lots, Floors{})
	var buf bytes.Buffer
	info := bookInfo{generated: time.Unix(2000, 0).UTC(), snapshot: time.Unix(1900, 0).UTC(), unvalued: []string{"Mystery"}}
	// writeBeancount fails on a transaction that does not balance exactly.
	if err := writeBeancount(&buf, lots, events, vals, Floors{"100": {"1970-01-01": 400}}, 100000, info, time.UTC); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, s := range []string{
		"; generated: 1970-01-01T00:33:20Z",
		"; snapshot: 1970-01-01T00:31:40Z",
		"; unvalued: Mystery",
		`option "title" "Bankalt Gur"`,
		"Assets:Bankalt:Gold  10.00 GOLD",
		`Assets:Bankalt:Inventory  3 I100 {0.03333333 GOLD, "lot-0"}`,
		"Expenses:Rounding  0.00000001 GOLD",
		`Assets:Bankalt:Inventory  -2 I100 {"lot-0"}`,
		"Expenses:Deposits:NotRefunded  0.0005 GOLD",
		"Equity:Owner:Draws  0.08333333 GOLD",
		`* "mail out" "Ore"`,
		`* "mail in" "Gem x2"`,
		"1970-01-01 price I100 0.04 GOLD",
	} {
		if !strings.Contains(out, s) {
			t.Errorf("ledger lacks %q:\n%s", s, out)
		}
	}
	if strings.Contains(out, "fava") {
		t.Error("ledger still has a Fava option")
	}
}
