package collector

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"homelab/wow-ah/internal/bnet"
	"homelab/wow-ah/internal/recipes"
	"homelab/wow-ah/internal/snapshot"
)

const ns0 = "static-1.60.1_70399-forever-us"

// recipeRows reads every recipes/ file, by recipe_id.
func recipeRows(t *testing.T, h *harness) map[int32][]recipes.Record {
	t.Helper()
	out := map[int32][]recipes.Record{}
	for _, k := range keysWith(h.store.Memory, "recipes/") {
		b, _ := h.store.Get(context.Background(), k)
		rows, err := snapshot.ReadParquet[recipes.Record](b)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			out[r.RecipeID] = append(out[r.RecipeID], r)
		}
	}
	return out
}

func crawlRequests(reqs []string) []string {
	var out []string
	for _, r := range reqs {
		if strings.Contains(r, "/data/wow/profession/") || strings.Contains(r, "/data/wow/recipe/") {
			out = append(out, strings.TrimPrefix(strings.TrimSuffix(r, " ims=false"), "GET /data/wow/"))
		}
	}
	return out
}

func TestRecipeCrawl(t *testing.T) {
	h := newHarness(t)
	if err := h.cycle(t); err != nil {
		t.Fatal(err)
	}
	want := []string{"profession/index", "profession/185", "profession/333", "profession/182",
		"profession/185/skill-tier/2939", "profession/333/skill-tier/2940", "profession/182/skill-tier/2944",
		"recipe/54493", "recipe/54495", "recipe/7418"}
	if got := crawlRequests(h.api.take()); !slices.Equal(got, want) {
		t.Errorf("requests %v,\nwant %v", got, want)
	}
	if files := keysWith(h.store.Memory, "recipes/"); !slices.Equal(files, []string{"recipes/date=2026-11-29/recipes-20261129T060000Z.parquet"}) {
		t.Errorf("files %v", files)
	}
	rows := recipeRows(t, h)
	if len(rows) != 3 {
		t.Fatalf("recipes %v", rows)
	}
	stew := rows[54493][0]
	if stew.Name != "Savory Turtle Stew" || *stew.CraftedItemID != 250068 || *stew.CraftedQuantity != 1 ||
		!slices.Equal(stew.Reagents, []recipes.Reagent{{ItemID: 3712, Quantity: 3}, {ItemID: 3713, Quantity: 3}}) ||
		stew.Profession != "Cooking" || stew.ProfessionID != 185 || stew.SkillTierID != 2939 || stew.SkillTier != "Cooking" ||
		stew.Category != "Food" || stew.Namespace != ns0 || !stew.FetchedAt.Equal(t0) {
		t.Errorf("stew %+v", stew)
	}
	ench := rows[7418][0]
	if ench.CraftedItemID != nil || len(ench.Reagents) != 1 || ench.Profession != "Enchanting" || ench.Category != "Bracer" {
		t.Errorf("enchant %+v", ench)
	}

	s := h.status(t)
	if s.Recipes.Version != ns0 || s.Recipes.Count != 3 || s.Recipes.CrawlRunning || s.Recipes.Pending != 0 ||
		!s.Recipes.LastCrawl.Equal(t0) {
		t.Errorf("status %+v", s.Recipes)
	}
	m := h.c.Metrics
	if v := testutil.ToFloat64(m.recipesFetched); v != 3 {
		t.Errorf("fetched %v", v)
	}
	if v := testutil.ToFloat64(m.recipes); v != 3 {
		t.Errorf("recipes %v", v)
	}
	if v := testutil.ToFloat64(m.recipeCrawlRunning); v != 0 {
		t.Errorf("running %v", v)
	}
}

// A crawl longer than a cycle's budget carries on in the next cycles, from
// the saved state, without repeating a request.
func TestRecipeCrawlResumes(t *testing.T) {
	h := newHarness(t)
	h.c.ItemsPerCycle = 6 // probe + 3 items leaves 2 for recipes
	h.api.tooMany["/data/wow/recipe/54495"] = true
	var all []string
	if err := h.cycle(t); err != nil {
		t.Fatal(err)
	}
	all = append(all, crawlRequests(h.api.take())...)
	if s := h.status(t); !s.Recipes.CrawlRunning || s.Recipes.CrawlVersion != ns0 || s.Recipes.Pending != 3 {
		t.Fatalf("after cycle 1: %v, %+v", all, s.Recipes)
	}
	if v := testutil.ToFloat64(h.c.Metrics.recipesPending); v != 3 {
		t.Errorf("pending metric %v", v)
	}

	// A restart: state is read back from the store.
	h.c = &Collector{API: h.c.API, Blob: h.store, Now: h.c.Now, ItemRate: 1000, ItemsPerCycle: 6}
	h.now = t0.Add(5 * time.Minute)
	// The other professions, the tiers and 54493.
	if err := h.cycle(t); err != nil {
		t.Fatal(err)
	}
	all = append(all, crawlRequests(h.api.take())...)
	if rows := recipeRows(t, h); len(rows) != 1 || rows[54493] == nil {
		t.Fatalf("after cycle 2: %v", rows)
	}

	// A 429 on 54495 ends the cycle and keeps it queued.
	h.now = t0.Add(10 * time.Minute)
	if err := h.cycle(t); !errors.Is(err, bnet.ErrRateLimited) {
		t.Fatalf("cycle 3: %v", err)
	}
	all = append(all, crawlRequests(h.api.take())...)
	if s := h.status(t); !s.Recipes.CrawlRunning || s.Recipes.Pending != 2 {
		t.Fatalf("after the 429: %+v", s.Recipes)
	}

	delete(h.api.tooMany, "/data/wow/recipe/54495")
	h.now = t0.Add(15 * time.Minute)
	if err := h.cycle(t); err != nil {
		t.Fatal(err)
	}
	all = append(all, crawlRequests(h.api.take())...)
	want := []string{"profession/index", "profession/185",
		"profession/333", "profession/182", "profession/185/skill-tier/2939", "profession/333/skill-tier/2940",
		"profession/182/skill-tier/2944", "recipe/54493", "recipe/54495",
		"recipe/54495", "recipe/7418"}
	if !slices.Equal(all, want) {
		t.Errorf("requests %v,\nwant %v", all, want)
	}
	if rows := recipeRows(t, h); len(rows) != 3 || len(rows[54493]) != 1 {
		t.Errorf("rows %v", rows)
	}
	if s := h.status(t); s.Recipes.Version != ns0 || s.Recipes.Count != 3 || s.Recipes.CrawlRunning {
		t.Errorf("status %+v", s.Recipes)
	}
}

// A recipe that keeps failing is retried in later cycles, then dropped.
func TestRecipeFailingIsDropped(t *testing.T) {
	h := newHarness(t)
	h.api.broken["/data/wow/recipe/54495"] = true
	for i := range recipeMaxFails {
		h.now = t0.Add(time.Duration(i) * 5 * time.Minute)
		if err := h.cycle(t); err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(strings.Join(h.api.take(), "\n"), "/recipe/54495 "); n != 1 {
			t.Fatalf("cycle %d: %d requests for 54495", i, n)
		}
	}
	s := h.status(t)
	if s.Recipes.CrawlRunning || s.Recipes.Count != 2 {
		t.Errorf("status %+v", s.Recipes)
	}
	if v := testutil.ToFloat64(h.c.Metrics.recipeTasksDropped); v != 1 {
		t.Errorf("dropped %v", v)
	}
}

func TestRecipeRecrawlOnVersionChange(t *testing.T) {
	h := newHarness(t)
	_ = h.cycle(t)
	h.api.take()
	// Within the hour no probe runs, and nothing is crawled.
	h.now = t0.Add(30 * time.Minute)
	_ = h.cycle(t)
	if got := crawlRequests(h.api.take()); len(got) != 0 {
		t.Fatalf("crawled without a version change: %v", got)
	}

	newNS := "static-1.60.2_70500-forever-us"
	for _, it := range h.api.items {
		it.ns, it.lm = newNS, t0.Add(10*time.Minute)
	}
	h.now = t0.Add(61 * time.Minute)
	if err := h.cycle(t); err != nil {
		t.Fatal(err)
	}
	if got := crawlRequests(h.api.take()); len(got) != 10 {
		t.Errorf("recrawl requests %v", got)
	}
	if n := len(keysWith(h.store.Memory, "recipes/")); n != 2 {
		t.Errorf("%d recipe files, want 2 (every version kept)", n)
	}
	if r := recipeRows(t, h)[54493]; len(r) != 2 || r[1].Namespace != newNS {
		t.Errorf("versions %+v", r)
	}
	if s := h.status(t); s.Recipes.Version != newNS || !s.Recipes.LastCrawl.Equal(h.now) {
		t.Errorf("status %+v", s.Recipes)
	}
}

// State saved before recipes existed has no static_namespace; the items'
// version stands in, so the first crawl starts without waiting for a probe.
func TestRecipeCrawlStartsFromOldState(t *testing.T) {
	h := newHarness(t)
	old := `{"items_version":"` + ns0 + `","version_checked_at":"` + t0.Add(-time.Minute).Format(time.RFC3339) + `"}`
	_ = h.store.Put(context.Background(), StateKey, []byte(old), "application/json")
	if err := h.cycle(t); err != nil {
		t.Fatal(err)
	}
	for _, r := range h.api.take() {
		if strings.Contains(r, "/item/6948 ") {
			t.Errorf("probed: %s", r)
		}
	}
	if s := h.status(t); s.Recipes.Version != ns0 || s.Recipes.Count != 3 {
		t.Errorf("status %+v", s.Recipes)
	}
}
