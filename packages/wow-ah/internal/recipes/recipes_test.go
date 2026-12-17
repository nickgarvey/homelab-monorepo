package recipes

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"homelab/wow-ah/internal/snapshot"
)

const ns = "static-1.60.1_70399-forever-us"

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseIndex(t *testing.T) {
	ps, err := ParseIndex(fixture(t, "profession-index.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 4 || ps[0] != (Ref{185, "Cooking"}) {
		t.Fatalf("professions %+v", ps)
	}
	var kept []int32
	for _, p := range ps {
		if !Skip(p) {
			kept = append(kept, p.ID)
		}
	}
	if !slices.Equal(kept, []int32{185, 333, 182}) {
		t.Errorf("kept %v", kept)
	}
}

func TestParseProfessionAndTier(t *testing.T) {
	p, tiers, err := ParseProfession(fixture(t, "profession-185.json"))
	if err != nil {
		t.Fatal(err)
	}
	if p != (Ref{185, "Cooking"}) || !slices.Equal(tiers, []Ref{{2939, "Cooking"}}) {
		t.Errorf("profession %+v tiers %+v", p, tiers)
	}
	tier, cats, err := ParseSkillTier(fixture(t, "profession-185-skill-tier-2939.json"))
	if err != nil {
		t.Fatal(err)
	}
	if tier != (Ref{2939, "Cooking"}) || len(cats) != 1 || cats[0].Name != "Food" ||
		!slices.Equal(cats[0].Recipes, []Ref{{54493, "Savory Turtle Stew"}, {54495, "Bear Bruscitti"}}) {
		t.Errorf("tier %+v categories %+v", tier, cats)
	}
	// A gathering tier lists no categories.
	if _, cats, err := ParseSkillTier(fixture(t, "profession-182-skill-tier-2944.json")); err != nil || len(cats) != 0 {
		t.Errorf("herbalism %+v %v", cats, err)
	}
}

func TestLocalizedNames(t *testing.T) {
	p, _, err := ParseProfession([]byte(`{"id":185,"name":{"en_US":"Cooking","de_DE":"Kochkunst"}}`))
	if err != nil || p.Name != "Cooking" {
		t.Errorf("%+v %v", p, err)
	}
}

var place = Place{ProfessionID: 185, Profession: "Cooking", SkillTierID: 2939, SkillTier: "Cooking", Category: "Food"}

func TestParseRecipe(t *testing.T) {
	lm := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	fetched := time.Date(2026, 11, 29, 6, 0, 0, 0, time.UTC)
	r, err := Parse(fixture(t, "recipe-54493.json"), place, ns, lm, fetched)
	if err != nil {
		t.Fatal(err)
	}
	if r.RecipeID != 54493 || r.Name != "Savory Turtle Stew" || r.CraftedItemID == nil || *r.CraftedItemID != 250068 ||
		r.CraftedQuantity == nil || *r.CraftedQuantity != 1 || r.Category != "Food" || r.ProfessionID != 185 ||
		r.Namespace != ns || !r.LastModified.Equal(lm) || !r.FetchedAt.Equal(fetched) {
		t.Errorf("record %+v", r)
	}
	if !slices.Equal(r.Reagents, []Reagent{{3712, 3}, {3713, 3}}) {
		t.Errorf("reagents %+v", r.Reagents)
	}
}

// An enchant makes no item: the row is kept, with its reagents and a null
// crafted item.
func TestParseRecipeWithoutCraftedItem(t *testing.T) {
	r, err := Parse(fixture(t, "recipe-7418.json"), place, ns, time.Time{}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if r.CraftedItemID != nil || r.CraftedQuantity != nil || !slices.Equal(r.Reagents, []Reagent{{10940, 1}}) {
		t.Errorf("record %+v", r)
	}
}

func TestParquetRoundTrip(t *testing.T) {
	a, _ := Parse(fixture(t, "recipe-54493.json"), place, ns, time.Unix(1, 0), time.Unix(2, 0))
	b, _ := Parse(fixture(t, "recipe-7418.json"), place, ns, time.Unix(1, 0), time.Unix(2, 0))
	pq, err := snapshot.Parquet([]Record{a, b})
	if err != nil {
		t.Fatal(err)
	}
	got, err := snapshot.ReadParquet[Record](pq)
	if err != nil || len(got) != 2 {
		t.Fatalf("%d rows, %v", len(got), err)
	}
	if *got[0].CraftedItemID != 250068 || !slices.Equal(got[0].Reagents, a.Reagents) || got[0].Raw != a.Raw {
		t.Errorf("row 0 %+v", got[0])
	}
	if got[1].CraftedItemID != nil || got[1].CraftedQuantity != nil || !slices.Equal(got[1].Reagents, b.Reagents) {
		t.Errorf("row 1 %+v", got[1])
	}
}

func TestKey(t *testing.T) {
	if k := Key(time.Date(2026, 11, 29, 6, 5, 0, 0, time.UTC)); k != "recipes/date=2026-11-29/recipes-20261129T060500Z.parquet" {
		t.Error(k)
	}
}
