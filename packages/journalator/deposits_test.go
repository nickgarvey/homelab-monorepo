package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestChargeDeposits(t *testing.T) {
	post := func(id, house int, dep int64) (Entry, Ann) {
		f := NewTable()
		_ = f.Set("deposit", dep)
		return Entry{Section: "Posting", Fields: f}, Ann{ItemID: int64(id), HasID: true, House: house}
	}
	for _, c := range []struct {
		name         string
		id, house    int
		quoted, want int64
	}{
		{"listed as a commodity", 1, houseNeutral, 5000, 1000},
		{"stacks", 2, houseNeutral, 5000, 1000},
		{"single auction", 3, houseNeutral, 5000, 5000},
		{"faction house", 1, houseFaction, 5000, 5000},
		{"house unknown", 1, 0, 5000, 5000},
		{"the 1c minimum", 1, houseNeutral, 3, 1},
		{"1c", 1, houseNeutral, 1, 1},
		{"rounds down", 1, houseNeutral, 1504, 300},
	} {
		e, a := post(c.id, c.house, c.quoted)
		chargeDeposits([]Entry{e}, []Ann{a}, &ItemData{Stack: map[int64]int64{2: 20, 3: 1}}, map[int64]bool{1: true})
		got, _ := getInt(e.Fields, "deposit")
		quoted, kept := getInt(e.Fields, "deposit_quoted")
		if got != c.want || kept != (c.want != c.quoted) || kept && quoted != c.quoted {
			t.Errorf("%s: charged %d (quoted %d, %v), want %d", c.name, got, quoted, kept, c.want)
		}
	}
}

func TestLoadEstimates(t *testing.T) {
	p := filepath.Join(t.TempDir(), "estimated.jsonl")
	if es, err := loadEstimates(p); err != nil || es != nil {
		t.Errorf("missing file: %v, %v", es, err)
	}
	line := `{"section":"Invoices","invoiceType":"seller","itemName":"Ore","count":6,"value":1800,"time":1300,"source":{"character":"Bank"}}` + "\n"
	if err := os.WriteFile(p, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	es, err := loadEstimates(p)
	if err != nil || len(es) != 1 {
		t.Fatalf("%v, %v", es, err)
	}
	v, _ := getInt(es[0].Fields, "value")
	if at, _ := es[0].Time(); at != 1300 || v != 1800 || es[0].Store != estimatedStore ||
		getString(getTable(es[0].Fields, "source"), "character") != "Bank" {
		t.Errorf("entry %+v", es[0])
	}
	if err := os.WriteFile(p, []byte(`{"section":"Invoices"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadEstimates(p); err == nil {
		t.Error("an entry without a time was accepted")
	}
}
