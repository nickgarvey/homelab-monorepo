package fdb

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

// The fixture is a trimmed real release; testdata/trim.jq says how it was made.
func fixture(t *testing.T) map[string]*Table {
	t.Helper()
	gz, err := os.ReadFile("testdata/forever.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	d, err := Open(gz)
	if err != nil {
		t.Fatal(err)
	}
	if d.Build != "2026-11-28" || d.Hash != "f81505cfb7eedb18" {
		t.Fatalf("meta: build %q hash %q", d.Build, d.Hash)
	}
	tables, err := d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*Table{}
	for _, tb := range tables {
		out[tb.Name] = tb
	}
	return out
}

func rows[T any](t *testing.T, tb *Table) []T {
	t.Helper()
	if tb == nil {
		t.Fatal("table missing")
	}
	r, err := ReadParquet[T](tb.Parquet)
	if err != nil {
		t.Fatal(err)
	}
	if len(r) != tb.Rows {
		t.Fatalf("%s: %d rows read, %d written", tb.Name, len(r), tb.Rows)
	}
	return r
}

func str(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}

func i32(p *int32) int32 {
	if p == nil {
		return -1
	}
	return *p
}

func TestFixtureTables(t *testing.T) {
	tables := fixture(t)
	for name := range specs {
		tb := tables[name]
		if tb == nil {
			t.Errorf("no table %s", name)
			continue
		}
		if tb.Raw || tb.Mismatched != 0 || tb.Skipped != 0 {
			t.Errorf("%s: raw %v, mismatched %d, skipped %d", name, tb.Raw, tb.Mismatched, tb.Skipped)
		}
	}
	// Tables without a column map pass through.
	for _, name := range []string{"meta", "loc", "vp", "zbord"} {
		if tb := tables[name]; tb == nil || !tb.Raw || tb.Rows != tb.Entries {
			t.Errorf("%s: %+v", name, tb)
		}
	}

	var turtle *Item
	for _, it := range rows[Item](t, tables["item"]) {
		if it.ItemID == 3712 {
			turtle = &it
		}
	}
	if turtle == nil || str(turtle.Name) != "Turtle Meat" || i32(turtle.Quality) != 1 || i32(turtle.Class) != 7 || turtle.Extra != nil {
		t.Errorf("item 3712: %+v", turtle)
	}

	var drops []int32
	for _, d := range rows[Drop](t, tables["drop"]) {
		if d.ItemID == 3712 {
			drops = append(drops, i32(d.SourceID))
			if d.SourceID != nil && *d.SourceID == 5432 && i32(d.Chance) != 5300 {
				t.Errorf("drop 3712 from 5432: chance %d", i32(d.Chance))
			}
		}
	}
	if !slices.Contains(drops, 5432) {
		t.Errorf("drops of 3712: %v", drops)
	}

	var vendors []int32
	for _, v := range rows[ItemVendor](t, tables["vend"]) {
		if v.ItemID == 8924 {
			vendors = append(vendors, i32(v.NPCID))
		}
	}
	if !slices.Contains(vendors, 2622) {
		t.Errorf("vendors of 8924: %v", vendors)
	}

	var q92 *QuestDetail
	for _, q := range rows[QuestDetail](t, tables["qx"]) {
		if q.QuestID == 92 {
			q92 = &q
		}
	}
	if q92 == nil || !slices.Equal(q92.ItemObjectives, []int32{1080, 1081, 2296}) || i32(q92.ZoneOrSort) != 44 ||
		!slices.Equal(q92.ReputationRewards, []int32{72, 100}) {
		t.Errorf("qx 92: %+v", q92)
	}
	var rw *QuestReward
	for _, r := range rows[QuestReward](t, tables["qrw"]) {
		if r.QuestID == 92 {
			rw = &r
		}
	}
	if rw == nil || *rw.Money != 1000 || !slices.Equal(rw.FixedItems, []int32{1082, 2699}) {
		t.Errorf("qrw 92: %+v", rw)
	}
	var giver bool
	for _, g := range rows[QuestRelation](t, tables["qg"]) {
		giver = giver || (g.QuestID == 92 && str(g.Kind) == "c" && i32(g.ID) == 343)
	}
	if !giver {
		t.Error("qg: no giver c343 for quest 92")
	}

	var teaches bool
	for _, e := range rows[ItemEffect](t, tables["ieff"]) {
		teaches = teaches || (e.ItemID == 250176 && i32(e.SpellID) == 1250145 && i32(e.Trigger) == 6)
	}
	if !teaches {
		t.Error("ieff: 250176 does not teach 1250145")
	}

	vx := rows[VendorItem](t, tables["vendx"])
	if len(vx) == 0 || vx[0].NPCID != 3322 || vx[0].Price == nil || vx[0].Stack == nil {
		t.Errorf("vendx: %+v", vx)
	}
	sp := rows[Spawn](t, tables["spw"])
	if len(sp) == 0 || sp[0].Kind == "" || sp[0].Map == nil || sp[0].X == nil {
		t.Errorf("spw: %+v", sp)
	}
}

func TestUnknownColumnsAndShapes(t *testing.T) {
	d, err := Parse([]byte(`{
		"meta": {"build": "2026-12-01", "hash": "x"},
		"item": {"1": ["A", "not a number", 3, null, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, "new column"],
		         "bad": ["B"], "2": "not an array"},
		"drop": {"1": [[7, 100, 42], "odd"]},
		"qg":   {"1": ["c5", "x"]},
		"spw":  {"c1": [[0, 1, 2, 3]], "zz": []},
		"newtable": {"k": {"anything": [1]}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	tables, err := d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]*Table{}
	for _, tb := range tables {
		by[tb.Name] = tb
	}

	it := by["item"]
	if it.Entries != 3 || it.Rows != 1 || it.Skipped != 2 || it.Mismatched != 1 {
		t.Errorf("item counts: %+v", it)
	}
	items := rows[Item](t, it)
	var extra map[string]any
	if err := json.Unmarshal([]byte(*items[0].Extra), &extra); err != nil {
		t.Fatal(err)
	}
	if extra["1"] != "not a number" || extra["14"] != "new column" || items[0].Quality != nil || i32(items[0].RequiredLevel) != 3 {
		t.Errorf("item row: %+v extra %v", items[0], extra)
	}

	dr := rows[Drop](t, by["drop"])
	if len(dr) != 2 || dr[0].Extra == nil || string(*dr[0].Extra) != `{"2":42}` || dr[1].Extra == nil {
		t.Errorf("drop rows: %+v", dr)
	}
	qg := rows[QuestRelation](t, by["qg"])
	if len(qg) != 2 || str(qg[0].Kind) != "c" || qg[1].Extra == nil || string(*qg[1].Extra) != `"x"` {
		t.Errorf("qg rows: %+v", qg)
	}
	sp := by["spw"]
	if sp.Rows != 1 || sp.Mismatched != 1 || sp.Skipped != 1 {
		// [0, 1, 2, 3] is map 0 and an odd number of coordinates: one Extra row.
		t.Errorf("spw counts: %+v", sp)
	}
	raw := rows[RawEntry](t, by["newtable"])
	if !by["newtable"].Raw || len(raw) != 1 || raw[0].Key != "k" || string(raw[0].Value) != `{"anything": [1]}` {
		t.Errorf("newtable: %+v", raw)
	}
}

func TestParseNeedsBuild(t *testing.T) {
	for _, body := range []string{`{}`, `{"meta": {}}`, `{"meta": []}`, `[]`, `not json`} {
		if _, err := Parse([]byte(body)); err == nil {
			t.Errorf("Parse(%s): no error", body)
		}
	}
}

func TestBadTableName(t *testing.T) {
	d, err := Parse([]byte(`{"meta": {"build": "2026-12-01"}, "../x": {}}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Encode(); err == nil {
		t.Error("encoded a table named ../x")
	}
}
