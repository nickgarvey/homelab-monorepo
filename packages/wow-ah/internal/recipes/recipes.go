// Package recipes holds crafting recipes (reagents, crafted item) from the
// static Game Data API, found by walking the profession index, each
// profession's skill tiers and each tier's categories. Like item details they
// change only with a client build, so every version is kept:
//
//	recipes/date=<YYYY-MM-DD>/recipes-<YYYYMMDDTHHMMSSZ>.parquet
//
// one file per collector cycle that fetched recipes. One row is one recipe,
// its reagents a list of (item_id, quantity). The latest row per recipe_id
// (by last_modified, then fetched_at) is the current one.
package recipes

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"
)

// Reagent is one input of a recipe.
type Reagent struct {
	ItemID   int32 `parquet:"item_id"`
	Quantity int32 `parquet:"quantity"`
}

// Record is one version of a recipe.
type Record struct {
	RecipeID     int32     `parquet:"recipe_id"`
	FetchedAt    time.Time `parquet:"fetched_at,timestamp(millisecond)"`
	LastModified time.Time `parquet:"last_modified,timestamp(millisecond)"`
	Namespace    string    `parquet:"namespace,dict"` // e.g. static-1.60.1_70399-forever-us
	Name         string    `parquet:"name"`
	ProfessionID int32     `parquet:"profession_id"`
	Profession   string    `parquet:"profession,dict"`
	SkillTierID  int32     `parquet:"skill_tier_id"`
	SkillTier    string    `parquet:"skill_tier,dict"`
	Category     string    `parquet:"category,dict"`
	// Null for a recipe that makes no item (an enchant).
	CraftedItemID   *int32    `parquet:"crafted_item_id,optional"`
	CraftedQuantity *int32    `parquet:"crafted_quantity,optional"`
	Reagents        []Reagent `parquet:"reagents,list"`
	Raw             string    `parquet:"raw"` // the API document, for fields not flattened here
}

// Place is where the walk found a recipe.
type Place struct {
	ProfessionID int32  `json:"p"`
	Profession   string `json:"pn"`
	SkillTierID  int32  `json:"t"`
	SkillTier    string `json:"tn"`
	Category     string `json:"c"`
}

// Ref is an id and name, as the index documents list them.
type Ref struct {
	ID   int32
	Name string
}

func Key(t time.Time) string {
	t = t.UTC()
	return fmt.Sprintf("recipes/date=%s/recipes-%s.parquet", t.Format("2006-01-02"), t.Format("20060102T150405Z"))
}

// name is a string with locale=en_US, else a map of locales.
type name string

func (n *name) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*n = name(s)
		return nil
	}
	var m map[string]string
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	*n = name(m["en_US"])
	return nil
}

type ref struct {
	ID   int32 `json:"id"`
	Name name  `json:"name"`
}

func refs(in []ref) []Ref {
	out := make([]Ref, 0, len(in))
	for _, r := range in {
		out = append(out, Ref{ID: r.ID, Name: string(r.Name)})
	}
	return out
}

// Skip says whether a profession is one to leave out: "Test Profession [DNT]".
func Skip(p Ref) bool { return strings.Contains(p.Name, "[DNT]") }

// ParseIndex reads /data/wow/profession/index.
func ParseIndex(body []byte) ([]Ref, error) {
	var d struct {
		Professions []ref `json:"professions"`
	}
	if err := json.Unmarshal(body, &d); err != nil {
		return nil, fmt.Errorf("profession index: %w", err)
	}
	return refs(d.Professions), nil
}

// ParseProfession reads /data/wow/profession/<id>: its name and skill tiers.
func ParseProfession(body []byte) (Ref, []Ref, error) {
	var d struct {
		ref
		SkillTiers []ref `json:"skill_tiers"`
	}
	if err := json.Unmarshal(body, &d); err != nil {
		return Ref{}, nil, fmt.Errorf("profession: %w", err)
	}
	return Ref{ID: d.ID, Name: string(d.Name)}, refs(d.SkillTiers), nil
}

// Category is one category of a skill tier and the recipes in it.
type Category struct {
	Name    string
	Recipes []Ref
}

// ParseSkillTier reads /data/wow/profession/<id>/skill-tier/<tier>.
func ParseSkillTier(body []byte) (Ref, []Category, error) {
	var d struct {
		ref
		Categories []struct {
			Name    name  `json:"name"`
			Recipes []ref `json:"recipes"`
		} `json:"categories"`
	}
	if err := json.Unmarshal(body, &d); err != nil {
		return Ref{}, nil, fmt.Errorf("skill tier: %w", err)
	}
	out := make([]Category, 0, len(d.Categories))
	for _, c := range d.Categories {
		out = append(out, Category{Name: string(c.Name), Recipes: refs(c.Recipes)})
	}
	return Ref{ID: d.ID, Name: string(d.Name)}, out, nil
}

// Parse reads /data/wow/recipe/<id>, found at place.
func Parse(body []byte, place Place, namespace string, lastModified, fetched time.Time) (Record, error) {
	var d struct {
		ID          int32 `json:"id"`
		Name        name  `json:"name"`
		CraftedItem *ref  `json:"crafted_item"`
		Reagents    []struct {
			Reagent  ref   `json:"reagent"`
			Quantity int32 `json:"quantity"`
		} `json:"reagents"`
		CraftedQuantity *struct {
			Value   *float64 `json:"value"`
			Minimum *float64 `json:"minimum"`
		} `json:"crafted_quantity"`
	}
	if err := json.Unmarshal(body, &d); err != nil {
		return Record{}, fmt.Errorf("recipe: %w", err)
	}
	r := Record{
		RecipeID: d.ID, FetchedAt: fetched.UTC(), LastModified: lastModified.UTC(), Namespace: namespace,
		Name: string(d.Name), ProfessionID: place.ProfessionID, Profession: place.Profession,
		SkillTierID: place.SkillTierID, SkillTier: place.SkillTier, Category: place.Category,
		Reagents: make([]Reagent, 0, len(d.Reagents)), Raw: string(body),
	}
	if d.CraftedItem != nil && d.CraftedItem.ID != 0 {
		id := d.CraftedItem.ID
		r.CraftedItemID = &id
	}
	if q := d.CraftedQuantity; q != nil {
		v := q.Value
		if v == nil {
			v = q.Minimum
		}
		if v != nil {
			n := int32(math.Round(*v))
			r.CraftedQuantity = &n
		}
	}
	for _, g := range d.Reagents {
		r.Reagents = append(r.Reagents, Reagent{ItemID: g.Reagent.ID, Quantity: g.Quantity})
	}
	return r, nil
}
