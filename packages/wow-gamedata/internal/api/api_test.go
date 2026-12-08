package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/parquet-go/parquet-go"

	"homelab/wow-gamedata/internal/blob"
	"homelab/wow-gamedata/internal/fdb"
	"homelab/wow-gamedata/internal/syncer"
)

const v1 = "2026-11-28T20:06:00Z"

// fixture is the fdb test fixture (a trimmed real release) with a few zone
// rows added, which the trim leaves out.
func fixture(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	gz, err := os.ReadFile("../fdb/testdata/forever.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	patch := func(table, entries string) {
		var tb map[string]json.RawMessage
		_ = json.Unmarshal(m[table], &tb)
		if tb == nil {
			tb = map[string]json.RawMessage{}
		}
		var add map[string]json.RawMessage
		if err := json.Unmarshal([]byte(entries), &add); err != nil {
			t.Fatal(err)
		}
		for k, v := range add {
			tb[k] = v
		}
		m[table], _ = json.Marshal(tb)
	}
	patch("area", `{"33": ["Stranglethorn Vale", 0, 0, 0, 0, 64], "35": ["Booty Bay", 0, 33, 45, 0, 0],
		"44": ["Redridge Mountains", 0, 0, 0, 0, 64], "616": ["Mount Hyjal", 1, 0, 0, 0, 64]}`)
	patch("umap", `{"1434": ["Stranglethorn Vale", 1415, 3, 2], "2482": ["Mount Hyjal", 1414, 3, 2]}`)
	patch("zbord", `{"33": {"c": 0, "ui": 1434, "n": 1}, "616": {"c": 1, "ui": 2482, "n": 1}}`)
	patch("spz", `{"c249224": {"2482": [290, 435, 292, 462]}}`)
	return m
}

// putVersion encodes dump as version into store and points current.json at it.
func putVersion(t *testing.T, store *blob.Memory, version string, dump map[string]json.RawMessage) {
	t.Helper()
	body, _ := json.Marshal(dump)
	d, err := fdb.Parse(body)
	if err != nil {
		t.Fatal(err)
	}
	tables, err := d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	cur := syncer.Current{Version: version, Build: d.Build, Tables: map[string]fdb.Table{}}
	cur.PublishedAt, _ = time.Parse(time.RFC3339, version)
	for _, tb := range tables {
		_ = store.Put(ctx, syncer.TableKey(tb.Name, version), tb.Parquet, "")
		cur.Tables[tb.Name] = *tb
	}
	b, _ := json.Marshal(cur)
	_ = store.Put(ctx, syncer.CurrentKey, b, "")
}

// record has the columns and tags of packages/wow-ah/internal/recipes.Record.
type record struct {
	RecipeID        int32     `parquet:"recipe_id"`
	FetchedAt       time.Time `parquet:"fetched_at,timestamp(millisecond)"`
	LastModified    time.Time `parquet:"last_modified,timestamp(millisecond)"`
	Namespace       string    `parquet:"namespace,dict"`
	Name            string    `parquet:"name"`
	ProfessionID    int32     `parquet:"profession_id"`
	Profession      string    `parquet:"profession,dict"`
	SkillTierID     int32     `parquet:"skill_tier_id"`
	SkillTier       string    `parquet:"skill_tier,dict"`
	Category        string    `parquet:"category,dict"`
	CraftedItemID   *int32    `parquet:"crafted_item_id,optional"`
	CraftedQuantity *int32    `parquet:"crafted_quantity,optional"`
	Reagents        []Reagent `parquet:"reagents,list"`
	Raw             string    `parquet:"raw"`
}

func p32(v int32) *int32 { return &v }

func cooking(id int32, name string, crafted *int32, fetched time.Time, reagents ...Reagent) record {
	return record{RecipeID: id, FetchedAt: fetched, LastModified: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC),
		Namespace: "static-1.60.1_70399-forever-us", Name: name, ProfessionID: 185, Profession: "Cooking",
		SkillTierID: 2939, SkillTier: "Cooking", Category: "Food", CraftedItemID: crafted, CraftedQuantity: p32(1),
		Reagents: reagents, Raw: "{}"}
}

func putRecipes(t *testing.T, store *blob.Memory, key string, rows ...record) {
	t.Helper()
	var buf bytes.Buffer
	w := parquet.NewGenericWriter[record](&buf, parquet.Compression(&parquet.Zstd))
	if _, err := w.Write(rows); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	_ = store.Put(context.Background(), key, buf.Bytes(), "")
}

type harness struct {
	game, recipes *blob.Memory
	l             *Loader
	mux           *http.ServeMux
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{game: blob.NewMemory(), recipes: blob.NewMemory()}
	putVersion(t, h.game, v1, fixture(t))
	t1 := time.Date(2026, 11, 29, 8, 22, 37, 0, time.UTC)
	t2 := t1.Add(5 * time.Minute)
	putRecipes(t, h.recipes, "recipes/date=2026-11-29/recipes-20261129T082237Z.parquet",
		cooking(54493, "Old Name", p32(250068), t1, Reagent{3712, 2}),
		cooking(1904, "Soothing Turtle Bisque", p32(3729), t1, Reagent{3712, 1}, Reagent{3713, 1}))
	putRecipes(t, h.recipes, "recipes/date=2026-11-29/recipes-20261129T082736Z.parquet",
		cooking(54493, "Savory Turtle Stew", p32(250068), t2, Reagent{3712, 3}, Reagent{3713, 3}),
		cooking(7418, "Enchant Bracer - Minor Health", nil, t2, Reagent{10940, 1}))
	_ = h.recipes.Put(context.Background(), "recipes/README", []byte("not a recipe file"), "")
	h.l = &Loader{Game: h.game, Recipes: h.recipes, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Metrics: NewMetrics(nil)}
	h.mux = http.NewServeMux()
	h.l.Register(h.mux)
	return h
}

func (h *harness) get(t *testing.T, path string, want int, out any) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	if rec.Code != want {
		t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body)
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
	}
}

func TestNotLoadedYet(t *testing.T) {
	h := newHarness(t)
	h.get(t, "/items/3712", http.StatusServiceUnavailable, nil)
}

func TestEndpoints(t *testing.T) {
	h := newHarness(t)
	if err := h.l.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}

	// The crafted item: its recipe, and the recipe item's drop.
	var stew ItemOut
	h.get(t, "/items/250068", http.StatusOK, &stew)
	cb := stew.Sources.CraftedBy.Items
	if stew.Item.Name != "Savory Turtle Stew" || len(cb) != 1 || cb[0].ID != 54493 || cb[0].Name != "Savory Turtle Stew" ||
		len(cb[0].TaughtBy) != 1 || cb[0].TaughtBy[0].Item.ID != 250176 {
		t.Fatalf("250068 crafted by: %+v", cb)
	}
	dr := cb[0].TaughtBy[0].Drops.Items
	if len(dr) != 1 || dr[0].Source.Kind != "npc" || dr[0].Source.ID != 249224 || dr[0].Source.Name != "Child of Tortolla" ||
		len(dr[0].Source.Zones) != 1 || dr[0].Source.Zones[0].AreaID != 616 || dr[0].Source.Zones[0].Name != "Mount Hyjal" {
		t.Errorf("recipe drop: %+v", dr)
	}

	// The recipe by its Battle.net id: the newest version, and its teacher.
	var rec RecipeDetailOut
	h.get(t, "/recipes/54493", http.StatusOK, &rec)
	if r := rec.Recipe; rec.Version != v1 || r.Name != "Savory Turtle Stew" || r.CraftedItem == nil || r.CraftedItem.ID != 250068 ||
		len(r.Reagents) != 2 || r.Reagents[0].Quantity != 3 || len(r.TaughtBy) != 1 || r.TaughtBy[0].Item.ID != 250176 {
		t.Errorf("recipe 54493: %+v", rec)
	}
	h.get(t, "/recipes/54494", http.StatusNotFound, nil)
	h.get(t, "/recipes/x", http.StatusBadRequest, nil)

	// The recipe item teaches the recipe.
	var recipe ItemOut
	h.get(t, "/items/250176", http.StatusOK, &recipe)
	if len(recipe.Teaches) != 1 || recipe.Teaches[0].SpellID != 1250145 || *recipe.Teaches[0].SkillLine != 185 ||
		recipe.Teaches[0].Profession != "Cooking" || len(recipe.Teaches[0].Recipes) != 1 ||
		recipe.Teaches[0].Recipes[0].ID != 54493 || !slices.Equal(recipe.Teaches[0].MatchedBy, []string{"name", "crafted_item"}) {
		t.Errorf("250176 teaches: %+v", recipe.Teaches)
	}

	// Vendors.
	var dust ItemOut
	h.get(t, "/items/8924", http.StatusOK, &dust)
	var vendors []int32
	for _, v := range dust.Sources.Vendors.Items {
		vendors = append(vendors, v.NPC.ID)
		if v.NPC.ID == 2622 && (v.NPC.Name != "Sly Garrett" || len(v.Zones) == 0 || v.Zones[0].Name != "Stranglethorn Vale") {
			t.Errorf("vendor 2622: %+v", v)
		}
	}
	if !slices.Contains(vendors, 2622) {
		t.Errorf("vendors of 8924: %v", vendors)
	}
	var capped ItemOut
	h.get(t, "/items/8924?limit=1", http.StatusOK, &capped)
	if l := capped.Sources.Vendors; len(l.Items) != 1 || !l.Truncated || l.Total != len(vendors) {
		t.Errorf("limit=1: %+v", l)
	}

	// The quest.
	var q QuestOut
	h.get(t, "/quests/92", http.StatusOK, &q)
	ids := func(rs []ItemRef) []int32 { return mapSlice(rs, func(r ItemRef) int32 { return r.ID }) }
	if q.Quest.Name != "Redridge Goulash" || len(q.Givers) != 1 || q.Givers[0].ID != 343 || q.Givers[0].Kind != "npc" ||
		!slices.Equal(ids(q.Objectives.Items), []int32{1080, 1081, 2296}) || !slices.Equal(ids(q.Rewards.Items), []int32{1082, 2699}) ||
		*q.Rewards.Money != 1000 || q.Zone == nil || q.Zone.Name != "Redridge Mountains" {
		t.Errorf("quest 92: %+v", q)
	}

	// Uses: the newest version of 54493 (3 Turtle Meat), and quest 92's
	// reward 1082 rewarded by it.
	var meat ItemOut
	h.get(t, "/items/3712", http.StatusOK, &meat)
	uses := map[int32]int32{}
	for _, u := range meat.Uses.Reagent.Items {
		uses[u.Recipe.ID] = u.Quantity
	}
	if uses[54493] != 3 || uses[1904] != 1 || len(uses) != 2 {
		t.Errorf("3712 uses: %+v", meat.Uses.Reagent)
	}
	var goulash ItemOut
	h.get(t, "/items/1082", http.StatusOK, &goulash)
	if r := goulash.Sources.QuestRewards.Items; len(r) != 1 || r[0].Quest.ID != 92 || r[0].Choice {
		t.Errorf("1082 rewards: %+v", r)
	}

	// The NPCs.
	var child NPCOut
	h.get(t, "/npcs/249224", http.StatusOK, &child)
	var drops []int32
	for _, d := range child.Drops.Items {
		drops = append(drops, d.Item.ID)
	}
	if !slices.Contains(drops, 250176) || child.Spawns.Total != 2 || len(child.Zones) != 1 || child.Zones[0].Spawns != 2 {
		t.Errorf("249224: %+v", child)
	}
	var chef NPCOut
	h.get(t, "/npcs/343", http.StatusOK, &chef)
	if !slices.ContainsFunc(chef.QuestsGiven.Items, func(q QuestRef) bool { return q.ID == 92 }) ||
		!slices.ContainsFunc(chef.QuestsEnded.Items, func(q QuestRef) bool { return q.ID == 92 }) {
		t.Errorf("343 quests: %+v %+v", chef.QuestsGiven, chef.QuestsEnded)
	}
	var garrett NPCOut
	h.get(t, "/npcs/2622", http.StatusOK, &garrett)
	if !slices.ContainsFunc(garrett.Sells.Items, func(s SoldOut) bool { return s.Item.ID == 8924 }) {
		t.Errorf("2622 sells: %+v", garrett.Sells)
	}

	// The zone.
	var stv ZoneOut
	h.get(t, "/zones/33", http.StatusOK, &stv)
	if stv.Zone.Name != "Stranglethorn Vale" || stv.Zone.UIMap != 1434 || len(stv.Subzones.Items) != 1 || stv.Subzones.Items[0].ID != 35 ||
		!slices.ContainsFunc(stv.NPCs.Items, func(n ZoneNPC) bool { return n.ID == 2622 && slices.Contains(n.Roles, "vendor") }) {
		t.Errorf("zone 33: %+v", stv)
	}
	var redridge ZoneOut
	h.get(t, "/zones/44", http.StatusOK, &redridge)
	if !slices.ContainsFunc(redridge.Quests.Items, func(q QuestRef) bool { return q.ID == 92 }) {
		t.Errorf("zone 44 quests: %+v", redridge.Quests)
	}

	// Search.
	var hits List[SearchHit]
	h.get(t, "/search?q=turtle+meat", http.StatusOK, &hits)
	if len(hits.Items) == 0 || hits.Items[0] != (SearchHit{"item", 3712, "Turtle Meat"}) {
		t.Errorf("search: %+v", hits)
	}
	h.get(t, "/search?q=sly&kind=npc", http.StatusOK, &hits)
	if len(hits.Items) != 1 || hits.Items[0].ID != 2622 {
		t.Errorf("search npc: %+v", hits)
	}
	h.get(t, "/search?q=x", http.StatusBadRequest, nil)
	h.get(t, "/search?q=turtle&kind=spell", http.StatusBadRequest, nil)

	var st StatusOut
	h.get(t, "/status", http.StatusOK, &st)
	if st.Version != v1 || st.Counts.Recipes != 3 || st.Recipes.Files != 2 || st.Counts.RecipeItemsMatched == 0 || st.Counts.Items == 0 {
		t.Errorf("status: %+v", st)
	}

	h.get(t, "/items/1", http.StatusNotFound, nil)
	h.get(t, "/items/x", http.StatusBadRequest, nil)
	h.get(t, "/items/3712?limit=0", http.StatusBadRequest, nil)
	h.get(t, "/items/3712?limit=501", http.StatusBadRequest, nil)
}

// A new current.json is loaded and swapped in; a version that does not load
// leaves the old one serving.
func TestReload(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if err := h.l.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	old := h.l.Index()

	// Nothing changed: the same Index.
	if err := h.l.Refresh(ctx); err != nil || h.l.Index() != old {
		t.Fatalf("no-op refresh: %v, swapped %v", err, h.l.Index() != old)
	}

	m := fixture(t)
	var items map[string]json.RawMessage
	_ = json.Unmarshal(m["item"], &items)
	items["3712"] = json.RawMessage(`["Turtle Meat v2", 1, 0]`)
	m["item"], _ = json.Marshal(items)
	const v2 = "2026-11-29T08:23:44Z"
	putVersion(t, h.game, v2, m)
	if err := h.l.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	ix := h.l.Index()
	if ix == old || ix.Version != v2 || ix.Items[3712].Name != "Turtle Meat v2" || old.Items[3712].Name != "Turtle Meat" {
		t.Fatalf("after reload: %s %q", ix.Version, ix.Items[3712].Name)
	}

	// A new recipe file alone rebuilds the join on the same game data.
	putRecipes(t, h.recipes, "recipes/date=2026-11-30/recipes-20261130T000000Z.parquet",
		cooking(54495, "Bear Bruscitti", nil, time.Now(), Reagent{3712, 1}))
	if err := h.l.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if ix2 := h.l.Index(); ix2 == ix || ix2.Game != ix.Game || len(ix2.Recipes.List) != 4 {
		t.Fatalf("recipe reload: %d recipes", len(h.l.Index().Recipes.List))
	}
	ix = h.l.Index()

	// A broken version: the error is reported, the old Index stays.
	const v3 = "2026-11-30T00:00:00Z"
	putVersion(t, h.game, v3, fixture(t))
	_ = h.game.Put(ctx, syncer.TableKey("item", v3), []byte("not parquet"), "")
	if err := h.l.Refresh(ctx); err == nil {
		t.Fatal("no error for a broken version")
	}
	if h.l.Index() != ix {
		t.Fatal("swapped to a broken version")
	}
	var st StatusOut
	h.get(t, "/status", http.StatusOK, &st)
	if st.Version != v2 || !strings.Contains(st.GameError, "item") {
		t.Errorf("status after a failed load: %s %q", st.Version, st.GameError)
	}
}

// The join on names: the prefix and punctuation do not count, and of equal
// names the recipe whose crafted item forever-db knows wins.
func TestJoin(t *testing.T) {
	sl := int32(171)
	g := &Game{
		Items: map[int32]*Item{
			1: {ID: 1, Name: "Recipe: Transmute Arcanite"}, 2: {ID: 2, Name: "Arcanite Bar"},
			3: {ID: 3, Name: "Recipe: Elixir of Giants"}, 4: {ID: 4, Name: "Recipe: Lesser Arcane Elixir"},
			5: {ID: 5, Name: "Lesser Arcane Elixir"}, 6: {ID: 6, Name: "Recipe: Free Action Potion"},
			7: {ID: 7, Name: "Free Action Potion"},
		},
		teach: map[int32][]Teach{
			1: {{Spell: 11, SkillLine: &sl}}, 3: {{Spell: 13, SkillLine: &sl}}, 4: {{Spell: 14, SkillLine: &sl}},
			6: {{Spell: 16, SkillLine: &sl}},
		},
	}
	rs := &Recipes{List: []*Recipe{
		{ID: 100, Name: "Transmute: Arcanite", ProfessionID: 171, CraftedItem: p32(2)},
		{ID: 200, Name: "Lesser Arcane Elixir", ProfessionID: 171, CraftedItem: p32(5)},
		{ID: 201, Name: "Lesser Arcane Elixir", ProfessionID: 171, CraftedItem: p32(999)}, // a Season of Discovery copy
		{ID: 300, Name: "Free Action Potion", ProfessionID: 164, CraftedItem: p32(7)},     // another profession
	}}
	j := newJoin(g, rs)
	recipeIDs := func(item int32) []int32 {
		return mapSlice(j.teaches[item], func(m Match) int32 { return rs.List[m.Recipe].ID })
	}
	if got := recipeIDs(1); !slices.Equal(got, []int32{100}) || !j.teaches[1][0].ByName || j.teaches[1][0].ByItem {
		t.Errorf("Transmute Arcanite: %v %+v", got, j.teaches[1])
	}
	if got := recipeIDs(4); !slices.Equal(got, []int32{200}) {
		t.Errorf("Lesser Arcane Elixir: %v", got)
	}
	if got := recipeIDs(3); len(got) != 0 {
		t.Errorf("Elixir of Giants: %v", got)
	}
	if got := recipeIDs(6); len(got) != 0 {
		t.Errorf("Free Action Potion matched across professions: %v", got)
	}
	if j.items != 4 || j.matched != 2 {
		t.Errorf("items %d matched %d", j.items, j.matched)
	}
	if !slices.Equal(j.taughtBy[1], []int32{4}) {
		t.Errorf("taught by: %v", j.taughtBy)
	}
}
