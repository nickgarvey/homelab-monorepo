package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func recipeRow() RecipeRow {
	sell := int64(1000) // 10s: an 8h deposit on 116 of 10s
	return RecipeRow{ItemID: 7989, Name: "Plans: Mithril Spurs", Kind: "recipe", VendorSell: &sell,
		Sales: 10, Copies: 12, Days: 3, SaleMed: 50000, SaleMin: 35000, SaleMax: 65000,
		Prices:    []int64{35000, 40000, 45000, 48000, 49000, 50000, 52000, 55000, 60000, 65000},
		SrcPrices: []int64{25000, 26000}, DstPrices: []int64{70000}}
}

func TestEvalRecipe(t *testing.T) {
	p := RecipeParams{Src: HouseAlliance, Dst: HouseBlackwater, IntervalH: 8, WindowH: 60}
	pick, d, drop := evalRecipe(recipeRow(), p, nil, OwnSellThrough{}, 0)
	if pick == nil {
		t.Fatalf("dropped: %+v", drop)
	}
	// list 5g × 0.85 = 4g25s; net 1g75s on a 2g50s buy.
	if pick.Method != "recipes" || pick.Key != "7989" || pick.Qty != 1 || pick.Cost != 25000 ||
		pick.ListPrice != 50000 || pick.NetUnit != 17500 || pick.DepositUnit != 1000 {
		t.Errorf("pick: %+v", pick)
	}
	// The most to pay: net 35s (4g25s − 35s = 3g90s) and deposit ≤ net/3 (4g25s − 30s).
	if pick.BuyLimit != 39000 {
		t.Errorf("buy limit %d", pick.BuyLimit)
	}
	if pick.Evidence.SrcAvail != 2 || pick.Evidence.Ahead != 0 || d.Sales != 10 {
		t.Errorf("evidence %+v, detail %+v", pick.Evidence, d)
	}
	// 5 of the 10 sales were at or above the 5g list: 0.67 per 8h over 60h,
	// alone at that price: the 60% auction cap.
	if pick.PSell != 0.6 || pick.PSellSource != "market" {
		t.Errorf("p %v %s", pick.PSell, pick.PSellSource)
	}

	// Within 1.35x of the earlier floor it is bought; pets are never guarded.
	for _, c := range []struct {
		kind  string
		prior int64
	}{{"recipe", 20000}, {"pet", 10000}} {
		r := recipeRow()
		r.Kind, r.SrcPriorFloor, r.SrcPriorDays = c.kind, c.prior, 5
		if pick, _, drop := evalRecipe(r, p, nil, OwnSellThrough{}, 0); pick == nil {
			t.Errorf("%s at %d before: dropped %+v", c.kind, c.prior, drop)
		}
	}

	cases := []struct {
		name string
		mod  func(r *RecipeRow)
		own  *OwnStats
		held int
		want string
	}{
		{"one day", func(r *RecipeRow) { r.Days = 1 }, nil, 0, "1 day only"},
		{"none on 110", func(r *RecipeRow) { r.SrcPrices = nil }, nil, 0, "none on 110"},
		{"over 10g", func(r *RecipeRow) { r.SrcPrices = []int64{120000} }, nil, 0, "over 10g"},
		// 2g 50s against an earlier daily floor of 1g 60s: over 1.35x.
		{"reset on 110", func(r *RecipeRow) { r.SrcPriorFloor, r.SrcPriorDays = 16000, 5 }, nil, 0, "bought into a reset"},
		{"net", func(r *RecipeRow) { r.SrcPrices = []int64{40000} }, nil, 0, "under 35s"},
		{"deposit", func(r *RecipeRow) { s := int64(7000); r.VendorSell = &s }, nil, 0, "over a third"},
		{"no vendor price", func(r *RecipeRow) { r.VendorSell = nil }, nil, 0, "deposit is unknown"},
		{"reposts", func(r *RecipeRow) { r.RepostLike = 3 }, nil, 0, "look like reposts"},
		{"all reposts", func(r *RecipeRow) { r.RepostLike = 10; r.SaleMed = 0 }, nil, 0, "every sale"},
		{"listed", func(r *RecipeRow) {}, nil, 1, "already listed"},
		{"own never sold", func(r *RecipeRow) {},
			&OwnStats{Sold: map[int]int{}, Expired: map[int]int{116: 3}, Cancelled: map[int]int{116: 1}, Listed: map[int]int{}}, 0, "never sold"},
	}
	for _, c := range cases {
		r := recipeRow()
		c.mod(&r)
		pick, _, drop := evalRecipe(r, p, c.own, OwnSellThrough{}, c.held)
		if pick != nil || !strings.Contains(drop.Reason, c.want) {
			t.Errorf("%s: pick %v, drop %+v", c.name, pick, drop)
		}
	}
}

// TestRecipesSQL runs sql/recipes.sql on a small local copy of 116 and 110.
// Item 7989 (a recipe) has nine vanishes of a lone 5g copy over two days; the
// last and a 6g one are not sales because a 4g copy appears soon after, and
// one copy that vanishes beside a cheaper one is not the cheapest. Item 4401
// (a pet) has eight vanishes, all at one seller's x.08.97 ending alongside
// a copy at another price soon after: repost-like.
func TestRecipesSQL(t *testing.T) {
	if _, err := exec.LookPath("duckdb"); err != nil {
		if os.Getenv("WOW_TRADE_NEED_DUCKDB") != "" {
			t.Fatal("duckdb not on PATH")
		}
		t.Skip("duckdb not on PATH")
	}
	ah, gd := t.TempDir(), t.TempDir()
	mk := func(p string) string {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	v := "version=2026-12-03T21:16:02Z"
	for _, tb := range []string{"item", "vend", "npc", "spz"} {
		mk(filepath.Join(gd, "tables", tb, v))
	}
	if err := os.WriteFile(filepath.Join(gd, "current.json"), []byte(`{"version":"2026-12-03T21:16:02Z"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	mk(filepath.Join(ah, "items", "date=2026-12-03"))

	// One snapshot per hour from 12-02 00:00 to 12-03 23:00 on 116. Rows are
	// (auction id, item, price, time left) per hour.
	type lst struct {
		id    int
		item  int
		price int
		from  int // hour index first seen
		to    int // last seen
		left  string
	}
	var ls []lst
	id := 1000
	// 7989: one copy at 5g posted and bought every 5 hours, 9 times.
	for i := 0; i < 9; i++ {
		ls = append(ls, lst{id, 7989, 50000, i * 5, i*5 + 2, "LONG"})
		id++
	}
	// a 7g copy beside the first 5g one: not the cheapest when it vanishes
	ls = append(ls, lst{id, 7989, 70000, 0, 1, "LONG"})
	id++
	// a 6g copy that vanishes with a cheaper 4g copy posted an hour later: a cancel
	ls = append(ls, lst{id, 7989, 60000, 46, 46, "LONG"}, lst{id + 1, 7989, 40000, 47, 47, "VERY_LONG"})
	id += 2
	// 4401: one seller at x.08.97 endings: each 15g copy vanishes and a 25g one follows
	for i := 0; i < 8; i++ {
		ls = append(ls, lst{id, 4401, 150897, i * 5, i*5 + 1, "LONG"}, lst{id + 1, 4401, 250897, i*5 + 2, i*5 + 3, "MEDIUM"})
		id += 2
	}
	start := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	var script strings.Builder
	script.WriteString("SET TimeZone='UTC';\n")
	for h := 0; h < 48; h++ {
		ts := start.Add(time.Duration(h) * time.Hour)
		var rows []string
		for _, l := range ls {
			if h >= l.from && h <= l.to {
				rows = append(rows, "("+strconv.Itoa(l.id)+"::BIGINT, "+strconv.Itoa(l.item)+", 1, "+strconv.Itoa(l.price)+"::BIGINT, '"+l.left+"')")
			}
		}
		rows = append(rows, "(1::BIGINT, 1, 1, 1::BIGINT, 'LONG')") // so every hour has a snapshot
		dir := mk(filepath.Join(ah, "listings", "house=116", "date="+ts.Format("2006-01-02")))
		script.WriteString("COPY (SELECT TIMESTAMPTZ '" + ts.Format("2006-01-02 15:04:05") + "+00' AS snapshot_time, * FROM (VALUES " +
			strings.Join(rows, ",") + ") t(auction_id, item_id, quantity, unit_price, time_left)) TO '" +
			filepath.Join(dir, "auctions-"+ts.Format("20060102T150405Z")+".parquet") + "' (FORMAT parquet);\n")
	}
	src := mk(filepath.Join(ah, "listings", "house=110", "date=2026-12-03"))
	script.WriteString("COPY (SELECT TIMESTAMPTZ '2026-12-03 23:00:00+00' AS snapshot_time, * FROM (VALUES (9::BIGINT, 7989, 1, 26000::BIGINT, 'LONG'), (8::BIGINT, 7989, 1, 25000::BIGINT, 'LONG')) " +
		"t(auction_id, item_id, quantity, unit_price, time_left)) TO '" + filepath.Join(src, "auctions-20261203T230000Z.parquet") + "' (FORMAT parquet);\n")
	script.WriteString("COPY (SELECT * FROM (VALUES (7989, 'Plans: Mithril Spurs', 9, 3), (4401, 'Mechanical Squirrel Box', 15, 2), (2589, 'Linen Cloth', 7, 5)) t(item_id, name, class, subclass)) TO '" +
		filepath.Join(gd, "tables", "item", v, "data.parquet") + "' (FORMAT parquet);\n")
	script.WriteString("COPY (SELECT 0 AS item_id, 0 AS npc_id) TO '" + filepath.Join(gd, "tables", "vend", v, "data.parquet") + "' (FORMAT parquet);\n")
	script.WriteString("COPY (SELECT 0 AS npc_id, '' AS name, '' AS subname) TO '" + filepath.Join(gd, "tables", "npc", v, "data.parquet") + "' (FORMAT parquet);\n")
	script.WriteString("COPY (SELECT 'c' AS kind, 0 AS id, 0 AS map, 0.0 AS x, 0.0 AS y) TO '" + filepath.Join(gd, "tables", "spz", v, "data.parquet") + "' (FORMAT parquet);\n")
	script.WriteString("COPY (SELECT 7989 AS item_id, TIMESTAMPTZ '2026-12-01 00:00:00+00' AS fetched_at, TIMESTAMPTZ '2026-12-01 00:00:00+00' AS last_modified, " +
		"'Plans: Mithril Spurs' AS name, 2500::BIGINT AS sell_price) TO '" + filepath.Join(ah, "items", "date=2026-12-03", "a.parquet") + "' (FORMAT parquet);\n")
	cmd := exec.Command("duckdb", "-bail", ":memory:")
	cmd.Stdin = strings.NewReader(script.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixtures: %v: %s", err, out)
	}

	var rows []RecipeRow
	err := runSQL("recipes.sql", map[string]any{
		"wowah_root": ah, "wowgd_root": gd, "src": 110, "dst": 116, "since": start,
		"repost_h": RecipeRepostH, "ending": GearRepostEnding, "min_sales": RecipeMinSales,
	}, &rows)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows: %+v", rows)
	}
	pet, spurs := rows[0], rows[1]
	if spurs.ItemID != 7989 || spurs.Kind != "recipe" || spurs.Sales != 8 || spurs.Days != 2 || spurs.SaleMed != 50000 ||
		spurs.RepostLike != 0 || spurs.VendorSell == nil || *spurs.VendorSell != 2500 ||
		len(spurs.SrcPrices) != 2 || spurs.SrcPrices[0] != 25000 {
		t.Errorf("spurs: %+v", spurs)
	}
	if pet.ItemID != 4401 || pet.Kind != "pet" || pet.Sales != 8 || pet.RepostLike != 8 || pet.SaleMed != 0 {
		t.Errorf("pet: %+v", pet)
	}
}

func TestRecipePAtListPrice(t *testing.T) {
	// Two of the ten sales at or above the 5g list, over 60h: 0.27 per 8h,
	// shared with one copy listed at 5g: 0.13.
	r := recipeRow()
	r.Prices = []int64{30000, 31000, 32000, 33000, 34000, 35000, 36000, 37000, 50000, 65000}
	r.DstPrices = []int64{50000, 70000}
	pick, _, drop := evalRecipe(r, RecipeParams{Src: HouseAlliance, Dst: HouseBlackwater, IntervalH: 8, WindowH: 60}, nil, OwnSellThrough{}, 0)
	if pick == nil || pick.PSell != 0.13 {
		t.Errorf("p: %+v %+v", pick, drop)
	}
}

func TestRecipeWritMinSales(t *testing.T) {
	p := RecipeParams{Src: HouseAlliance, Dst: HouseBlackwater, IntervalH: 8, WindowH: 60}
	// 6 sale hours, one repost-like: 5 genuine. Enough for a writ, not a recipe.
	w := recipeRow()
	w.Sales, w.RepostLike = 6, 1
	if _, _, drop := evalRecipe(w, p, nil, OwnSellThrough{}, 0); drop == nil || !strings.Contains(drop.Reason, "reposts") {
		t.Errorf("recipe with 5 genuine: %+v", drop)
	}
	w.Kind, w.Name = "writ", "Craftsman's Writ: Azure Silk Hood"
	if pick, _, drop := evalRecipe(w, p, nil, OwnSellThrough{}, 0); pick == nil {
		t.Errorf("writ with 5 genuine dropped: %+v", drop)
	}
	if recipeMinSales("writ") != RecipeMinSalesWrit || recipeMinSales("bag") != RecipeMinSales {
		t.Error("recipeMinSales")
	}
}

func TestCapWrits(t *testing.T) {
	str := func(s string) *string { return &s }
	num := func(n int) *int { return &n }
	mk := func(key, kind string, exp, cost int64) (*Pick, *RecipeDetail) {
		return &Pick{Key: key, Name: key, Qty: 1, Cost: cost, ExpectedUnit: exp}, &RecipeDetail{Kind: kind, Sales: 5}
	}
	details := map[string]any{}
	var picks []*Pick
	add := func(key, kind string, exp, cost int64) {
		p, d := mk(key, kind, exp, cost)
		picks = append(picks, p)
		details[key] = d
	}
	add("recipe", "recipe", 100, 100)
	for i, perGold := range []int64{10, 50, 30, 40, 20, 60} {
		add("writ"+strconv.Itoa(i), "writ", perGold, 100)
	}
	// 3 held (2 listed, 1 in bags) leave room for the 3 best per gold.
	holdings := []Holding{
		{Character: BankAlt, Location: "auction", Name: str("Craftsman's Writ: A"), Count: num(2)},
		{Character: BankAlt, Location: "bags", Name: str("Craftsman's Writ: B"), Count: num(1)},
		{Character: "Fug Gur", Location: "bags", Name: str("Craftsman's Writ: C"), Count: num(4)},
		{Character: BankAlt, Location: "bags", Name: str("Plans: Thorium Bracers"), Count: num(1)},
	}
	held := writsHeld(holdings)
	if held != 3 {
		t.Fatalf("writsHeld = %d, want 3", held)
	}
	out, dropped := capWrits(picks, details, held)
	var got []string
	for _, p := range out {
		got = append(got, p.Key)
	}
	if want := "recipe writ1 writ3 writ5"; strings.Join(got, " ") != want {
		t.Errorf("kept %v, want %s", got, want)
	}
	if len(dropped) != 3 || !strings.Contains(dropped[0].Reason, "writ cap") {
		t.Errorf("dropped %+v", dropped)
	}
	if _, ok := details["writ0"]; ok {
		t.Error("detail of a dropped writ kept")
	}
	if out, _ := capWrits(picks, map[string]any{"writ0": &RecipeDetail{Kind: "writ"}}, 9); len(out) != len(picks)-1 {
		t.Errorf("over the cap already: kept %d of %d", len(out), len(picks))
	}
}
