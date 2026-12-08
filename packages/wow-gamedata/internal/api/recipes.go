package api

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/parquet-go/parquet-go"

	"homelab/wow-gamedata/internal/blob"
)

// RecipesPrefix is where the wow-ah collector writes crafting recipes, in the
// bucket wow-ah (packages/wow-ah/internal/recipes):
// recipes/date=<day>/recipes-<stamp>.parquet, every version kept.
const RecipesPrefix = "recipes/"

// recipeRow is the part of packages/wow-ah/internal/recipes.Record the API
// reads; columns are matched by name.
type recipeRow struct {
	RecipeID        int32     `parquet:"recipe_id"`
	FetchedAt       time.Time `parquet:"fetched_at,timestamp(millisecond)"`
	LastModified    time.Time `parquet:"last_modified,timestamp(millisecond)"`
	Name            string    `parquet:"name"`
	ProfessionID    int32     `parquet:"profession_id"`
	Profession      string    `parquet:"profession"`
	Category        string    `parquet:"category"`
	CraftedItemID   *int32    `parquet:"crafted_item_id,optional"`
	CraftedQuantity *int32    `parquet:"crafted_quantity,optional"`
	Reagents        []Reagent `parquet:"reagents,list"`
}

// Reagent is one input of a recipe.
type Reagent struct {
	ItemID   int32 `parquet:"item_id"`
	Quantity int32 `parquet:"quantity"`
}

// Recipe is the current version of a Battle.net recipe. Its ID is the Game
// Data API's recipe ID, not a spell ID.
type Recipe struct {
	ID              int32
	Name            string
	ProfessionID    int32
	Profession      string
	Category        string
	CraftedItem     *int32 // nil for an enchant
	CraftedQuantity *int32
	Reagents        []Reagent
	FetchedAt       time.Time
}

// Recipes is every recipe in the recipes/ files, the newest version of each
// recipe_id (by last_modified, then fetched_at), as the DuckDB view recipes
// picks it.
type Recipes struct {
	Keys     []string // the files read
	List     []*Recipe
	LoadedAt time.Time
}

// RecipeKeys lists the recipe files in store.
func RecipeKeys(ctx context.Context, store blob.Store) ([]string, error) {
	keys, err := store.List(ctx, RecipesPrefix)
	if err != nil {
		return nil, err
	}
	out := keys[:0]
	for _, k := range keys {
		if strings.HasSuffix(k, ".parquet") {
			out = append(out, k)
		}
	}
	return out, nil
}

// LoadRecipes reads keys from store.
func LoadRecipes(ctx context.Context, store blob.Store, keys []string) (*Recipes, error) {
	newest := map[int32]*recipeRow{}
	for _, k := range keys {
		b, err := store.Get(ctx, k)
		if err != nil {
			return nil, err
		}
		rows, err := parquet.Read[recipeRow](bytes.NewReader(b), int64(len(b)))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", k, err)
		}
		for i := range rows {
			r := &rows[i]
			old := newest[r.RecipeID]
			if old == nil || r.LastModified.After(old.LastModified) ||
				(r.LastModified.Equal(old.LastModified) && r.FetchedAt.After(old.FetchedAt)) {
				newest[r.RecipeID] = r
			}
		}
	}
	rs := &Recipes{Keys: keys, LoadedAt: time.Now().UTC(), List: make([]*Recipe, 0, len(newest))}
	for _, r := range newest {
		rs.List = append(rs.List, &Recipe{ID: r.RecipeID, Name: r.Name, ProfessionID: r.ProfessionID, Profession: r.Profession,
			Category: r.Category, CraftedItem: r.CraftedItemID, CraftedQuantity: r.CraftedQuantity, Reagents: r.Reagents,
			FetchedAt: r.FetchedAt})
	}
	sort.Slice(rs.List, func(i, j int) bool { return rs.List[i].ID < rs.List[j].ID })
	return rs, nil
}

// The recipe join. A Battle.net recipe has a name, a profession and a
// crafted item, but no spell; forever-db has recipe item -> spell (ieff,
// trigger 6) and spell -> skill line (sla), but no spell name or created
// item. sla's skill line IDs are the Battle.net profession IDs (185
// Cooking), so a recipe item is joined to the recipes of its spell's
// profession whose name, or whose crafted item's name, is the item's name
// without its "Recipe: " / "Pattern: " / ... prefix, compared without case,
// spaces or punctuation ("Transmute Arcanite" = "Transmute: Arcanite").
//
// When several recipes match, the ones matching on more counts win: on the
// recipe name, on the crafted item's name, and on the crafted item being in
// forever-db (Season of Discovery copies of a recipe make items it lacks).
// What is still tied is kept; the response marks it ambiguous.
//
// Reagent uses and crafted-by need no join: they are item IDs on both
// sides.

var nonAlnum = regexp.MustCompile(`[^a-z0-9]+`)

func norm(s string) string { return nonAlnum.ReplaceAllString(strings.ToLower(s), "") }

var prefix = regexp.MustCompile(`^[^:]+:\s*`)

// Match is a recipe a recipe item teaches.
type Match struct {
	Recipe int // index in Recipes.List
	ByName bool
	ByItem bool
}

type join struct {
	byCrafted map[int32][]int   // item -> recipes making it
	byReagent map[int32][]int   // item -> recipes using it
	teaches   map[int32][]Match // recipe item -> recipes
	taughtBy  map[int][]int32   // recipe -> recipe items
	matched   int               // profession recipe items with a match
	items     int               // profession recipe items
}

func newJoin(g *Game, rs *Recipes) *join {
	j := &join{byCrafted: map[int32][]int{}, byReagent: map[int32][]int{}, teaches: map[int32][]Match{}, taughtBy: map[int][]int32{}}
	type key struct {
		prof int32
		name string
	}
	byName := map[key][]int{}
	byItemName := map[key][]int{}
	for i, r := range rs.List {
		byName[key{r.ProfessionID, norm(r.Name)}] = append(byName[key{r.ProfessionID, norm(r.Name)}], i)
		if r.CraftedItem != nil {
			j.byCrafted[*r.CraftedItem] = append(j.byCrafted[*r.CraftedItem], i)
			if it := g.Items[*r.CraftedItem]; it != nil && it.Name != "" {
				k := key{r.ProfessionID, norm(it.Name)}
				byItemName[k] = append(byItemName[k], i)
			}
		}
		seen := map[int32]bool{}
		for _, re := range r.Reagents {
			if !seen[re.ItemID] {
				seen[re.ItemID] = true
				j.byReagent[re.ItemID] = append(j.byReagent[re.ItemID], i)
			}
		}
	}
	profs := map[int32]bool{}
	for _, r := range rs.List {
		profs[r.ProfessionID] = true
	}

	for itemID, ts := range g.teach {
		it := g.Items[itemID]
		if it == nil || it.Name == "" {
			continue
		}
		names := []string{norm(it.Name)}
		if s := norm(prefix.ReplaceAllString(it.Name, "")); s != names[0] {
			names = append(names, s)
		}
		cand := map[int]*Match{}
		var profItem bool
		for _, t := range ts {
			if t.SkillLine == nil || !profs[*t.SkillLine] {
				continue
			}
			profItem = true
			for _, n := range names {
				for _, i := range byName[key{*t.SkillLine, n}] {
					m := cand[i]
					if m == nil {
						m = &Match{Recipe: i}
						cand[i] = m
					}
					m.ByName = true
				}
				for _, i := range byItemName[key{*t.SkillLine, n}] {
					m := cand[i]
					if m == nil {
						m = &Match{Recipe: i}
						cand[i] = m
					}
					m.ByItem = true
				}
			}
		}
		if !profItem {
			continue
		}
		j.items++
		if len(cand) == 0 {
			continue
		}
		j.matched++
		score := func(m *Match) int {
			n := 0
			if m.ByName {
				n++
			}
			if m.ByItem {
				n++
			}
			if r := rs.List[m.Recipe]; r.CraftedItem != nil && g.Items[*r.CraftedItem] != nil {
				n++
			}
			return n
		}
		best := -1
		for _, m := range cand {
			best = max(best, score(m))
		}
		var ms []Match
		for _, m := range cand {
			if score(m) == best {
				ms = append(ms, *m)
			}
		}
		sort.Slice(ms, func(a, b int) bool { return rs.List[ms[a].Recipe].ID < rs.List[ms[b].Recipe].ID })
		j.teaches[itemID] = ms
		for _, m := range ms {
			j.taughtBy[m.Recipe] = append(j.taughtBy[m.Recipe], itemID)
		}
	}
	for _, s := range j.taughtBy {
		sort.Slice(s, func(a, b int) bool { return s[a] < s[b] })
	}
	return j
}
