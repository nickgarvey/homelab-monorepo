package forevermcp

import (
	"context"
	"fmt"
	"strings"
)

// The game data tools pass the game data API's JSON through unchanged.

type GameItemIn struct {
	ItemID int32 `json:"item_id"`
	Limit  int   `json:"limit,omitempty" jsonschema:"at most this many entries per list (default 50, max 500)"`
}

type NPCIn struct {
	NPCID int32 `json:"npc_id"`
	Limit int   `json:"limit,omitempty" jsonschema:"at most this many entries per list (default 50, max 500)"`
}

type QuestIn struct {
	QuestID int32 `json:"quest_id"`
}

type ZoneIn struct {
	ZoneID int32 `json:"zone_id" jsonschema:"an area id: a zone or sub-zone"`
	Limit  int   `json:"limit,omitempty" jsonschema:"at most this many entries per list (default 50, max 500)"`
}

type GameSearchIn struct {
	Query string `json:"query" jsonschema:"part of a name, case-insensitive, at least 2 characters"`
	Kind  string `json:"kind,omitempty" jsonschema:"item, npc, quest or zone; default all four"`
	Limit int    `json:"limit,omitempty" jsonschema:"at most this many (default 50, max 500)"`
}

// Raw is an API body passed through as the tool's structured output.
type Raw map[string]any

func (g *GameData) Item(ctx context.Context, in GameItemIn) (Raw, error) {
	var out Raw
	return out, g.get(ctx, fmt.Sprintf("/items/%d", in.ItemID), params{}.int("limit", in.Limit), &out)
}

func (g *GameData) NPC(ctx context.Context, in NPCIn) (Raw, error) {
	var out Raw
	return out, g.get(ctx, fmt.Sprintf("/npcs/%d", in.NPCID), params{}.int("limit", in.Limit), &out)
}

func (g *GameData) Quest(ctx context.Context, in QuestIn) (Raw, error) {
	var out Raw
	return out, g.get(ctx, fmt.Sprintf("/quests/%d", in.QuestID), nil, &out)
}

func (g *GameData) Zone(ctx context.Context, in ZoneIn) (Raw, error) {
	var out Raw
	return out, g.get(ctx, fmt.Sprintf("/zones/%d", in.ZoneID), params{}.int("limit", in.Limit), &out)
}

func (g *GameData) Search(ctx context.Context, in GameSearchIn) (Raw, error) {
	var out Raw
	// q is always sent, so a short one gets the API's own error.
	q := params{"q": {strings.TrimSpace(in.Query)}}.str("kind", in.Kind).int("limit", in.Limit)
	return out, g.get(ctx, "/search", q, &out)
}

// The parts of the game data API's bodies that crafting_cost and
// item_demand read (packages/wow-gamedata/internal/api, index.go).

type gdList[T any] struct {
	Items     []T  `json:"items"`
	Total     int  `json:"total"`
	Truncated bool `json:"truncated"`
}

type gdItemRef struct {
	ID   int32  `json:"id"`
	Name string `json:"name,omitempty"`
}

type gdZone struct {
	AreaID int32  `json:"area_id,omitempty"`
	Name   string `json:"name,omitempty"`
}

type gdSource struct {
	Kind  string   `json:"kind"`
	ID    int32    `json:"id"`
	Name  string   `json:"name,omitempty"`
	Zones []gdZone `json:"zones,omitempty"`
}

type gdQuest struct {
	ID       int32  `json:"id"`
	Name     string `json:"name,omitempty"`
	Level    *int32 `json:"level,omitempty"`
	MinLevel *int32 `json:"min_level,omitempty"`
}

type gdRecorded struct {
	Price        *int64   `json:"price,omitempty"`
	Stack        *int32   `json:"stack,omitempty"`
	Limited      *int32   `json:"limited,omitempty"`
	Requirements []string `json:"requirements,omitempty"`
}

type gdVendor struct {
	NPC struct {
		ID      int32  `json:"id"`
		Name    string `json:"name,omitempty"`
		Subname string `json:"subname,omitempty"`
	} `json:"npc"`
	Zones    []gdZone    `json:"zones,omitempty"`
	Recorded *gdRecorded `json:"recorded,omitempty"`
}

type gdReagent struct {
	Item     gdItemRef `json:"item"`
	Quantity int32     `json:"quantity"`
}

type gdRecipe struct {
	ID              int32       `json:"id"`
	Name            string      `json:"name"`
	Profession      string      `json:"profession"`
	CraftedItem     *gdItemRef  `json:"crafted_item,omitempty"`
	CraftedQuantity *int32      `json:"crafted_quantity,omitempty"`
	Reagents        []gdReagent `json:"reagents"`
}

type gdItem struct {
	Version string `json:"version"`
	Item    struct {
		ID   int32  `json:"id"`
		Name string `json:"name"`
	} `json:"item"`
	Sources struct {
		Drops        gdList[gdDrop]   `json:"drops"`
		Vendors      gdList[gdVendor] `json:"vendors"`
		QuestRewards gdList[gdReward] `json:"quest_rewards"`
		CraftedBy    gdList[gdRecipe] `json:"crafted_by"`
	} `json:"sources"`
	Uses struct {
		Reagent        gdList[gdUse]   `json:"reagent_in"`
		QuestObjective gdList[gdQuest] `json:"quest_objective"`
	} `json:"uses"`
	Teaches []struct {
		SpellID    int32      `json:"spell_id"`
		Profession string     `json:"profession,omitempty"`
		MinRank    *int32     `json:"min_rank,omitempty"`
		Recipes    []gdRecipe `json:"recipes"`
	} `json:"teaches,omitempty"`
}

type gdDrop struct {
	Source gdSource `json:"source"`
	Chance *float64 `json:"chance_pct"`
}

type gdReward struct {
	Quest  gdQuest `json:"quest"`
	Choice bool    `json:"choice"`
}

type gdUse struct {
	Quantity int32    `json:"quantity"`
	Recipe   gdRecipe `json:"recipe"`
}

type gdRecipeDetail struct {
	Version string   `json:"version"`
	Recipe  gdRecipe `json:"recipe"`
}

func (g *GameData) item(ctx context.Context, id int32, limit int) (*gdItem, error) {
	var out gdItem
	if err := g.get(ctx, fmt.Sprintf("/items/%d", id), params{}.int("limit", limit), &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (g *GameData) recipe(ctx context.Context, id int32) (*gdRecipeDetail, error) {
	var out gdRecipeDetail
	if err := g.get(ctx, fmt.Sprintf("/recipes/%d", id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func zoneName(zs []gdZone) string {
	if len(zs) == 0 {
		return ""
	}
	return zs[0].Name
}
