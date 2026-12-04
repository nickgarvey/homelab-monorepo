package main

import (
	"bytes"
	"os"
	"testing"
	"time"
)

func readFile(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func writeFile(t *testing.T, p string, b []byte) {
	t.Helper()
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func ledgerLines(t *testing.T, args ...string) []map[string]any {
	t.Helper()
	var out bytes.Buffer
	if err := run(append([]string{"ledger", ledgerFixture}, args...), &out); err != nil {
		t.Fatal(err)
	}
	var lines []map[string]any
	for _, l := range jsonLines(t, out.String()) {
		lines = append(lines, l.(map[string]any))
	}
	return lines
}

func TestLedger(t *testing.T) {
	lines := ledgerLines(t, "--character", "Bank", "--plans", "testdata/ledger/plans")
	var lots, sums []map[string]any
	for _, l := range lines {
		if l["character"] != nil && l["character"] != "Bank" {
			t.Errorf("--character Bank kept %v", l)
		}
		switch l["type"] {
		case "lot":
			lots = append(lots, l)
		case "item_house":
			sums = append(sums, l)
		}
	}
	find := func(rows []map[string]any, match map[string]any) map[string]any {
		t.Helper()
	next:
		for _, r := range rows {
			for k, v := range match {
				if r[k] != v {
					continue next
				}
			}
			return r
		}
		t.Fatalf("no row matching %v in %v", match, rows)
		return nil
	}
	check := func(name string, got, want map[string]any) {
		t.Helper()
		for k, v := range want {
			if g := got[k]; g != v {
				t.Errorf("%s: %s = %v, want %v", name, k, g, v)
			}
		}
	}

	// Bought under the first plan (the second, later one also lists it),
	// posted at 116, 6 sold, 4 expired and relisted from the same lot, sold.
	alpha := find(lots, map[string]any{"item": "Alpha", "cost": 1000.0})
	check("alpha lot", alpha, map[string]any{
		"method": "carry", "plan": "Carry: test", "own_stock": false, "key": "100", "units": 10.0,
		"listings": 2.0, "finished": 2.0, "sold": 10.0, "expired": 4.0, "held": 0.0, "listed": 0.0,
		"net": 1700.0, "deposits_lost": 40.0, "cost_sold": 1000.0, "realised": 660.0, "status": "sold",
	})
	if h := alpha["houses"].([]any); len(h) != 1 || h[0] != 116.0 {
		t.Errorf("alpha houses = %v", h)
	}
	// 6 units held 1h, 4 units held 10h, at 1s each: 6*1h + 4*10h = 46 unit-hours of 100c.
	if gd := alpha["gold_days"].(float64); gd != 0.02 {
		t.Errorf("alpha gold_days = %v", gd)
	}
	// Above the plans' max_unit: unmanaged, never posted.
	check("second alpha lot", find(lots, map[string]any{"item": "Alpha", "cost": 1500.0}), map[string]any{
		"method": "unmanaged", "plan": nil, "status": "held", "held": 10.0,
	})
	// Posted with no buy: own stock; cancelled, then sold to a vendor.
	check("beta lot", find(lots, map[string]any{"item": "Beta"}), map[string]any{
		"own_stock": true, "method": "unmanaged", "cost": 0.0, "cancelled": 3.0, "vendored": 3.0, "finished": 0.0,
		"net": 6.0, "deposits_lost": 1.0, "realised": 5.0, "status": "sold",
	})
	check("cnam lot", find(lots, map[string]any{"item": "Cnam"}), map[string]any{
		"own_stock": true, "sold": 1.0, "listed": 4.0, "deposits_out": 4.0, "status": "open", "finished": 0.0,
	})
	// Sold with no post in the logs: own stock posted before them.
	check("mystery lot", find(lots, map[string]any{"item": "Mystery"}), map[string]any{
		"own_stock": true, "sold": 1.0, "net": 95.0, "status": "sold", "item_id": 400.0, "finished": 1.0,
	})
	check("nowhere lot", find(lots, map[string]any{"item": "Nowhere"}), map[string]any{
		"item_id": nil, "key": nil, "net": 85.0,
	})

	check("alpha at 116", find(sums, map[string]any{"item": "Alpha", "house": 116.0}), map[string]any{
		"listings": 2.0, "listed_units": 14.0, "sold": 10.0, "expired": 4.0, "cancelled": 0.0,
		"sell_through": 0.71, "net": 1700.0, "deposits_lost": 40.0,
	})
	check("beta at 116", find(sums, map[string]any{"item": "Beta", "house": 116.0}), map[string]any{
		"cancelled": 3.0, "sell_through": 0.0, "deposits_lost": 1.0,
	})
}

func TestLedgerNoPlans(t *testing.T) {
	t.Setenv("WOW_TRADE_PLANS", t.TempDir()+"/missing")
	for _, l := range ledgerLines(t) {
		if l["type"] == "lot" && l["method"] != "unmanaged" {
			t.Errorf("no plans, but %v", l)
		}
	}
}

func TestLedgerMainHouses(t *testing.T) {
	var cnam []map[string]any
	for _, l := range ledgerLines(t, "--character", "Main", "--plans", "testdata/ledger/plans") {
		if l["type"] == "item_house" && l["item"] == "Cnam" {
			cnam = append(cnam, l)
		}
	}
	// The cancellation could have come from either house's post.
	var unknown bool
	for _, r := range cnam {
		if r["house"] == nil && r["cancelled"] == 5.0 {
			unknown = true
		}
	}
	if !unknown {
		t.Errorf("Cnam rows: %v", cnam)
	}
}

func TestPlanFor(t *testing.T) {
	plans, err := LoadPlans("testdata/ledger/plans")
	if err != nil || len(plans) != 2 {
		t.Fatalf("LoadPlans: %v, %v", plans, err)
	}
	at := time.Unix(1800000000, 0).Unix()
	if p, it := planFor(plans, 100, at, 1000, 10); p == nil || p.Name != "Carry: test" || it.Method != "carry" {
		t.Errorf("planFor = %v", p)
	}
	if p, _ := planFor(plans, 100, at+25*3600, 1000, 10); p != nil {
		t.Errorf("a buy 25h later belongs to %v", p.Name)
	}
	if p, _ := planFor(plans, 100, at-3600, 1000, 10); p != nil {
		t.Errorf("a buy before the plan belongs to %v", p.Name)
	}
}
