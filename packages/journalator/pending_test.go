package main

import (
	"bytes"
	"testing"
)

// A purchase letter still in the mail is a buy at the time its days left
// imply, claimed by the plan that lists it, and held; a letter missing a
// field is skipped.
func TestPendingBuys(t *testing.T) {
	globals, err := ParseSavedVariables(`AUCTIONATOR_NEUTRAL_HOUSE_HOLDINGS = {
  ["Bank-Realm"] = {mail = {updated = 1800000600, purchases = {
    {character = "Bank", itemID = 100, link = "|cnIQ1:|Hitem:100::::::::1:1491:::::::::|h[Alpha]|h|r",
     name = "Alpha", count = 10, value = 900, seller = "Someone", daysLeft = 29.99305555555556},
    {character = "Bank", itemID = 100, name = "Alpha", count = 2},
  }}},
}`)
	if err != nil {
		t.Fatal(err)
	}
	pending := pendingBuys(globals)
	if len(pending) != 1 {
		t.Fatalf("pending buys = %d, want 1 (the letter without value or days left skipped)", len(pending))
	}
	// 30 - 29.99305... days = 600s before the snapshot.
	if at, _ := pending[0].Time(); at != 1800000000 {
		t.Errorf("time = %d, want 1800000000", at)
	}
	plans, err := LoadPlans("testdata/ledger/plans")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := ledger(&out, pending, nil, nil, plans, options{character: "Bank"}); err != nil {
		t.Fatal(err)
	}
	lot := jsonLines(t, out.String())[0].(map[string]any)
	for k, want := range map[string]any{
		"type": "lot", "method": "carry", "plan": "Carry: test", "units": 10.0, "cost": 900.0,
		"held": 10.0, "status": "held", "pending": true, "item_id": 100.0, "bought": 1800000000.0,
	} {
		if lot[k] != want {
			t.Errorf("%s = %v, want %v", k, lot[k], want)
		}
	}
}
