package api

import (
	"sort"
	"strings"
)

// Index is what the endpoints serve: one game version and the recipes,
// joined. It is never changed once built; a reload builds a new one.
type Index struct {
	*Game
	Recipes *Recipes
	join    *join
	search  []searchEntry
}

type searchEntry struct {
	kind  string
	id    int32
	name  string
	lower string
}

func NewIndex(g *Game, rs *Recipes) *Index {
	if rs == nil {
		rs = &Recipes{}
	}
	ix := &Index{Game: g, Recipes: rs, join: newJoin(g, rs)}
	ix.search = make([]searchEntry, 0, len(g.Items)+len(g.NPCs)+len(g.Quests)+len(g.Areas))
	for _, it := range g.Items {
		if it.Name != "" {
			ix.search = append(ix.search, searchEntry{"item", it.ID, it.Name, it.lower})
		}
	}
	for _, n := range g.NPCs {
		if n.Name != "" {
			ix.search = append(ix.search, searchEntry{"npc", n.ID, n.Name, n.lower})
		}
	}
	for _, q := range g.Quests {
		if q.Name != "" {
			ix.search = append(ix.search, searchEntry{"quest", q.ID, q.Name, q.lower})
		}
	}
	for _, a := range g.Areas {
		if a.Name != "" {
			ix.search = append(ix.search, searchEntry{"zone", a.ID, a.Name, a.lower})
		}
	}
	return ix
}

// List is a capped list: Total is how many there are, Truncated whether
// Items holds fewer.
type List[T any] struct {
	Items     []T  `json:"items"`
	Total     int  `json:"total"`
	Truncated bool `json:"truncated"`
}

func capList[S, T any](src []S, n int, f func(S) T) List[T] {
	l := List[T]{Items: make([]T, 0, min(len(src), n)), Total: len(src), Truncated: len(src) > n}
	for _, s := range src[:min(len(src), n)] {
		l.Items = append(l.Items, f(s))
	}
	return l
}

// The response shapes.

type ItemRef struct {
	ID      int32  `json:"id"`
	Name    string `json:"name,omitempty"`
	Quality *int32 `json:"quality,omitempty"`
}

type ZoneRef struct {
	AreaID int32  `json:"area_id,omitempty"` // 0: a uiMap with no zone (an instance)
	UIMap  int32  `json:"ui_map"`
	Name   string `json:"name,omitempty"`
	Spawns int32  `json:"spawns,omitempty"`
}

// SourceRef is a creature, object or container item.
type SourceRef struct {
	Kind  string    `json:"kind"` // npc, object, item
	ID    int32     `json:"id"`
	Name  string    `json:"name,omitempty"`
	Zones []ZoneRef `json:"zones,omitempty"` // where it spawns, most spawns first (at most 3)
}

type QuestRef struct {
	ID       int32  `json:"id"`
	Name     string `json:"name,omitempty"`
	Level    *int32 `json:"level,omitempty"`
	MinLevel *int32 `json:"min_level,omitempty"`
}

type NPCRef struct {
	ID       int32  `json:"id"`
	Name     string `json:"name,omitempty"`
	Subname  string `json:"subname,omitempty"`
	MinLevel *int32 `json:"min_level,omitempty"`
	MaxLevel *int32 `json:"max_level,omitempty"`
}

const zonesPerSource = 3

func kindName(k byte) string {
	switch k {
	case 'c':
		return "npc"
	case 'o':
		return "object"
	case 'i':
		return "item"
	}
	return string(k)
}

func (ix *Index) item(id int32) ItemRef {
	r := ItemRef{ID: id}
	if it := ix.Items[id]; it != nil {
		r.Name, r.Quality = it.Name, it.Quality
	}
	return r
}

func (ix *Index) quest(id int32) QuestRef {
	r := QuestRef{ID: id}
	if q := ix.Quests[id]; q != nil {
		r.Name, r.Level, r.MinLevel = q.Name, q.Level, q.MinLevel
	}
	return r
}

func (ix *Index) npc(id int32) NPCRef {
	r := NPCRef{ID: id}
	if n := ix.NPCs[id]; n != nil {
		r.Name, r.Subname, r.MinLevel, r.MaxLevel = n.Name, n.Subname, n.MinLevel, n.MaxLevel
	}
	return r
}

func (ix *Index) zones(ref Ref, n int) []ZoneRef {
	mc := ix.maps[ref]
	out := make([]ZoneRef, 0, min(len(mc), n))
	for _, m := range mc[:min(len(mc), n)] {
		z := ZoneRef{UIMap: m.Map, Spawns: m.N}
		if a, ok := ix.uiArea[m.Map]; ok {
			z.AreaID = a
			if ar := ix.Areas[a]; ar != nil {
				z.Name = ar.Name
			}
		}
		if z.Name == "" {
			if u := ix.UIMaps[m.Map]; u != nil {
				z.Name = u.Name
			}
		}
		out = append(out, z)
	}
	return out
}

func (ix *Index) source(ref Ref) SourceRef {
	s := SourceRef{Kind: kindName(ref.Kind), ID: ref.ID}
	switch ref.Kind {
	case 'c':
		if n := ix.NPCs[ref.ID]; n != nil {
			s.Name = n.Name
		}
	case 'o':
		s.Name = ix.Objects[ref.ID]
	case 'i':
		if it := ix.Items[ref.ID]; it != nil {
			s.Name = it.Name
		}
	}
	s.Zones = ix.zones(ref, zonesPerSource)
	return s
}

// chance turns per-10000 into a percentage; nil when unknown.
func chance(c int32) *float64 {
	if c <= 0 {
		return nil
	}
	p := float64(c) / 100
	return &p
}

// Item response.

type DropOut struct {
	Source SourceRef `json:"source"`
	Chance *float64  `json:"chance_pct"` // null: unknown
}

type VendorOut struct {
	NPC           NPCRef                      `json:"npc"`
	Zones         []ZoneRef                   `json:"zones,omitempty"`
	*VendorDetail `json:"recorded,omitempty"` // price, stack, requirements as seen in game (vendx); absent when not recorded
}

type RewardOut struct {
	Quest  QuestRef `json:"quest"`
	Choice bool     `json:"choice"` // one of several to choose from
}

type RecipeOut struct {
	ID              int32        `json:"id"` // Battle.net recipe ID
	Name            string       `json:"name"`
	Profession      string       `json:"profession"`
	ProfessionID    int32        `json:"profession_id"`
	Category        string       `json:"category,omitempty"`
	CraftedItem     *ItemRef     `json:"crafted_item,omitempty"`
	CraftedQuantity *int32       `json:"crafted_quantity,omitempty"`
	Reagents        []ReagentOut `json:"reagents"`
	TaughtBy        []TeacherOut `json:"taught_by,omitempty"` // recipe items, with where they come from
}

type ReagentOut struct {
	Item     ItemRef `json:"item"`
	Quantity int32   `json:"quantity"`
}

// TeacherOut is a recipe item and its sources.
type TeacherOut struct {
	Item         ItemRef         `json:"item"`
	Drops        List[DropOut]   `json:"drops"`
	Vendors      List[VendorOut] `json:"vendors"`
	QuestRewards List[RewardOut] `json:"quest_rewards"`
}

type TeachOut struct {
	SpellID     int32       `json:"spell_id"`
	SkillLine   *int32      `json:"skill_line,omitempty"` // = Battle.net profession ID for professions
	Profession  string      `json:"profession,omitempty"`
	MinRank     *int32      `json:"min_rank,omitempty"`
	TrivialLow  *int32      `json:"trivial_low,omitempty"`
	TrivialHigh *int32      `json:"trivial_high,omitempty"`
	Recipes     []RecipeOut `json:"recipes"`              // the Battle.net recipes joined to it (see the recipe join)
	MatchedBy   []string    `json:"matched_by,omitempty"` // name, crafted_item
	Ambiguous   bool        `json:"ambiguous,omitempty"`  // more than one recipe matched equally
}

type ItemOut struct {
	Version string `json:"version"`
	Item    *Item  `json:"item"`
	Sources struct {
		Drops        List[DropOut]   `json:"drops"`
		Vendors      List[VendorOut] `json:"vendors"`
		QuestRewards List[RewardOut] `json:"quest_rewards"`
		CraftedBy    List[RecipeOut] `json:"crafted_by"`
	} `json:"sources"`
	Uses struct {
		Reagent        List[ReagentUse] `json:"reagent_in"`
		QuestObjective List[QuestRef]   `json:"quest_objective"`
	} `json:"uses"`
	Teaches []TeachOut `json:"teaches,omitempty"`
}

type ReagentUse struct {
	Quantity int32     `json:"quantity"`
	Recipe   RecipeOut `json:"recipe"`
}

// Limits on nested lists.
const (
	nested      = 10 // a recipe item's own sources, a recipe's teachers
	maxTeachers = 5
)

func (ix *Index) dropList(item int32, n int) List[DropOut] {
	return capList(ix.drops[item], n, func(d Drop) DropOut { return DropOut{ix.source(d.Source), chance(d.Chance)} })
}

func (ix *Index) vendorList(item int32, n int) List[VendorOut] {
	return capList(ix.vendors[item], n, func(npc int32) VendorOut {
		return VendorOut{NPC: ix.npc(npc), Zones: ix.zones(Ref{'c', npc}, zonesPerSource), VendorDetail: ix.vendx[[2]int32{npc, item}]}
	})
}

func (ix *Index) rewardList(item int32, n int) List[RewardOut] {
	return capList(ix.rewardOf[item], n, func(r questReward) RewardOut { return RewardOut{ix.quest(r.Quest), r.Choice} })
}

// recipe renders a recipe; with teachers, also the recipe items teaching it.
func (ix *Index) recipe(i int, teachers bool) RecipeOut {
	r := ix.Recipes.List[i]
	o := RecipeOut{ID: r.ID, Name: r.Name, Profession: r.Profession, ProfessionID: r.ProfessionID, Category: r.Category,
		CraftedQuantity: r.CraftedQuantity, Reagents: make([]ReagentOut, 0, len(r.Reagents))}
	if r.CraftedItem != nil {
		it := ix.item(*r.CraftedItem)
		o.CraftedItem = &it
	}
	for _, re := range r.Reagents {
		o.Reagents = append(o.Reagents, ReagentOut{ix.item(re.ItemID), re.Quantity})
	}
	if teachers {
		ts := ix.join.taughtBy[i]
		for _, t := range ts[:min(len(ts), maxTeachers)] {
			o.TaughtBy = append(o.TaughtBy, TeacherOut{Item: ix.item(t), Drops: ix.dropList(t, nested),
				Vendors: ix.vendorList(t, nested), QuestRewards: ix.rewardList(t, nested)})
		}
	}
	return o
}

func (ix *Index) professionName(id int32) string {
	for _, r := range ix.Recipes.List {
		if r.ProfessionID == id {
			return r.Profession
		}
	}
	return ""
}

func (ix *Index) ItemOut(id int32, limit int) *ItemOut {
	it := ix.Items[id]
	if it == nil {
		return nil
	}
	o := &ItemOut{Version: ix.Version, Item: it}
	o.Sources.Drops = ix.dropList(id, limit)
	o.Sources.Vendors = ix.vendorList(id, limit)
	o.Sources.QuestRewards = ix.rewardList(id, limit)
	o.Sources.CraftedBy = capList(ix.join.byCrafted[id], min(limit, nested), func(i int) RecipeOut { return ix.recipe(i, true) })
	o.Uses.Reagent = capList(ix.join.byReagent[id], limit, func(i int) ReagentUse {
		u := ReagentUse{Recipe: ix.recipe(i, false)}
		for _, re := range ix.Recipes.List[i].Reagents {
			if re.ItemID == id {
				u.Quantity += re.Quantity
			}
		}
		return u
	})
	o.Uses.QuestObjective = capList(ix.objectiveOf[id], limit, ix.quest)
	ms := ix.join.teaches[id]
	for _, t := range ix.teach[id] {
		to := TeachOut{SpellID: t.Spell, SkillLine: t.SkillLine, MinRank: t.MinRank, TrivialLow: t.Trivial[0], TrivialHigh: t.Trivial[1],
			Recipes: []RecipeOut{}}
		if t.SkillLine != nil {
			to.Profession = ix.professionName(*t.SkillLine)
			var byName, byItem bool
			for _, m := range ms {
				if ix.Recipes.List[m.Recipe].ProfessionID != *t.SkillLine {
					continue
				}
				to.Recipes = append(to.Recipes, ix.recipe(m.Recipe, false))
				byName, byItem = byName || m.ByName, byItem || m.ByItem
			}
			if byName {
				to.MatchedBy = append(to.MatchedBy, "name")
			}
			if byItem {
				to.MatchedBy = append(to.MatchedBy, "crafted_item")
			}
			to.Ambiguous = len(to.Recipes) > 1
		}
		o.Teaches = append(o.Teaches, to)
	}
	return o
}

// NPC response.

type SpawnOut struct {
	UIMap int32   `json:"ui_map"`
	X     float32 `json:"x"` // 0-1000 across the map
	Y     float32 `json:"y"`
}

type SoldOut struct {
	Item          ItemRef `json:"item"`
	*VendorDetail `json:"recorded,omitempty"`
}

type DropItemOut struct {
	Item   ItemRef  `json:"item"`
	Chance *float64 `json:"chance_pct"`
}

type NPCOut struct {
	Version     string            `json:"version"`
	NPC         *NPC              `json:"npc"`
	Zones       []ZoneRef         `json:"zones"`
	Spawns      List[SpawnOut]    `json:"spawns"`
	Sells       List[SoldOut]     `json:"sells"`
	Drops       List[DropItemOut] `json:"drops"`
	QuestsGiven List[QuestRef]    `json:"quests_given"`
	QuestsEnded List[QuestRef]    `json:"quests_ended"`
}

func (ix *Index) NPCOut(id int32, limit int) *NPCOut {
	n := ix.NPCs[id]
	if n == nil {
		return nil
	}
	ref := Ref{'c', id}
	return &NPCOut{
		Version: ix.Version, NPC: n, Zones: ix.zones(ref, len(ix.maps[ref])),
		Spawns: capList(ix.spawns[ref], limit, func(p Point) SpawnOut { return SpawnOut{p.Map, p.X, p.Y} }),
		Sells: capList(ix.sells[id], limit, func(it int32) SoldOut {
			return SoldOut{ix.item(it), ix.vendx[[2]int32{id, it}]}
		}),
		Drops:       capList(ix.dropsBy[ref], limit, func(d ItemChance) DropItemOut { return DropItemOut{ix.item(d.Item), chance(d.Chance)} }),
		QuestsGiven: capList(ix.gives[ref], limit, ix.quest),
		QuestsEnded: capList(ix.ends[ref], limit, ix.quest),
	}
}

// Quest response.

type QuestOut struct {
	Version    string      `json:"version"`
	Quest      *Quest      `json:"quest"`
	Zone       *ZoneRef    `json:"zone,omitempty"`
	Givers     []SourceRef `json:"givers"`
	Enders     []SourceRef `json:"enders"`
	Objectives struct {
		Items     []ItemRef   `json:"items"`
		Creatures []NPCRef    `json:"creatures"`
		Objects   []SourceRef `json:"objects"`
	} `json:"objectives"`
	Rewards struct {
		Money       *int64    `json:"money,omitempty"` // copper
		XP          *int32    `json:"xp,omitempty"`
		Items       []ItemRef `json:"items"`
		ChoiceItems []ItemRef `json:"choice_items"`
	} `json:"rewards"`
}

func mapSlice[S, T any](s []S, f func(S) T) []T {
	out := make([]T, 0, len(s))
	for _, v := range s {
		out = append(out, f(v))
	}
	return out
}

func (ix *Index) QuestOut(id int32) *QuestOut {
	q := ix.Quests[id]
	if q == nil {
		return nil
	}
	o := &QuestOut{Version: ix.Version, Quest: q, Givers: mapSlice(q.Givers, ix.source), Enders: mapSlice(q.Enders, ix.source)}
	if q.ZoneOrSort != nil && *q.ZoneOrSort > 0 {
		if a := ix.Areas[*q.ZoneOrSort]; a != nil {
			o.Zone = &ZoneRef{AreaID: a.ID, UIMap: a.UIMap, Name: a.Name}
		}
	}
	o.Objectives.Items = mapSlice(q.ItemObjectives, ix.item)
	o.Objectives.Creatures = mapSlice(q.CreatureObjectives, ix.npc)
	o.Objectives.Objects = mapSlice(q.ObjectObjectives, func(id int32) SourceRef { return ix.source(Ref{'o', id}) })
	o.Rewards.Money, o.Rewards.XP = q.Money, q.XP
	o.Rewards.Items = mapSlice(q.FixedItems, ix.item)
	o.Rewards.ChoiceItems = mapSlice(q.ChoiceItems, ix.item)
	return o
}

// Zone response.

type AreaRef struct {
	ID   int32  `json:"id"`
	Name string `json:"name,omitempty"`
}

type ZoneNPC struct {
	NPCRef
	Rank  *int32   `json:"rank,omitempty"`
	Roles []string `json:"roles"` // quest_giver, quest_ender, vendor, elite, rare, boss
}

type ZoneOut struct {
	Version  string         `json:"version"`
	Zone     *Area          `json:"zone"`
	Parent   *AreaRef       `json:"parent,omitempty"`
	Subzones List[AreaRef]  `json:"subzones"`
	NPCs     List[ZoneNPC]  `json:"notable_npcs"` // NPCs spawning here with a role, quest givers first
	Quests   List[QuestRef] `json:"quests"`       // quests filed under this zone, by level
}

func rankRole(r *int32) string {
	if r == nil {
		return ""
	}
	switch *r {
	case 1:
		return "elite"
	case 2:
		return "rare_elite"
	case 3:
		return "boss"
	case 4:
		return "rare"
	}
	return ""
}

func (ix *Index) ZoneOut(id int32, limit int) *ZoneOut {
	a := ix.Areas[id]
	if a == nil {
		return nil
	}
	o := &ZoneOut{Version: ix.Version, Zone: a}
	if p := ix.Areas[a.Parent]; a.Parent != 0 && p != nil {
		o.Parent = &AreaRef{p.ID, p.Name}
	}
	o.Subzones = capList(ix.subzones[id], limit, func(s int32) AreaRef { return AreaRef{s, ix.Areas[s].Name} })

	var npcs []ZoneNPC
	score := map[int32]int{}
	for _, n := range ix.zoneNPCs[id] {
		ref := Ref{'c', n}
		z := ZoneNPC{NPCRef: ix.npc(n), Roles: []string{}}
		s := 0
		if len(ix.gives[ref]) > 0 {
			z.Roles, s = append(z.Roles, "quest_giver"), s+4
		}
		if len(ix.ends[ref]) > 0 {
			z.Roles, s = append(z.Roles, "quest_ender"), s+2
		}
		if len(ix.sells[n]) > 0 {
			z.Roles, s = append(z.Roles, "vendor"), s+2
		}
		if npc := ix.NPCs[n]; npc != nil {
			z.Rank = npc.Rank
			if r := rankRole(npc.Rank); r != "" {
				z.Roles, s = append(z.Roles, r), s+1
			}
		}
		if len(z.Roles) > 0 {
			score[n] = s
			npcs = append(npcs, z)
		}
	}
	sort.Slice(npcs, func(i, j int) bool {
		if si, sj := score[npcs[i].ID], score[npcs[j].ID]; si != sj {
			return si > sj
		}
		return npcs[i].ID < npcs[j].ID
	})
	o.NPCs = capList(npcs, limit, func(z ZoneNPC) ZoneNPC { return z })

	qs := append([]int32(nil), ix.zoneQuests[id]...)
	lvl := func(q int32) int32 {
		if x := ix.Quests[q]; x != nil && x.Level != nil {
			return *x.Level
		}
		return 0
	}
	sort.SliceStable(qs, func(i, j int) bool { return lvl(qs[i]) < lvl(qs[j]) })
	o.Quests = capList(qs, limit, ix.quest)
	return o
}

// Search.

type SearchHit struct {
	Kind string `json:"kind"`
	ID   int32  `json:"id"`
	Name string `json:"name"`
}

// Search finds names containing q (case-insensitive): exact matches first,
// then prefixes, then word starts, then the rest; shorter names first.
func (ix *Index) Search(q, kind string, limit int) List[SearchHit] {
	q = strings.ToLower(strings.TrimSpace(q))
	type hit struct {
		e    *searchEntry
		rank int
	}
	var hits []hit
	for i := range ix.search {
		e := &ix.search[i]
		if kind != "" && e.kind != kind {
			continue
		}
		p := strings.Index(e.lower, q)
		if p < 0 {
			continue
		}
		r := 3
		switch {
		case e.lower == q:
			r = 0
		case p == 0:
			r = 1
		case e.lower[p-1] == ' ':
			r = 2
		}
		hits = append(hits, hit{e, r})
	}
	sort.Slice(hits, func(i, j int) bool {
		a, b := hits[i], hits[j]
		if a.rank != b.rank {
			return a.rank < b.rank
		}
		if len(a.e.name) != len(b.e.name) {
			return len(a.e.name) < len(b.e.name)
		}
		if a.e.kind != b.e.kind {
			return a.e.kind < b.e.kind
		}
		return a.e.id < b.e.id
	})
	return capList(hits, limit, func(h hit) SearchHit { return SearchHit{h.e.kind, h.e.id, h.e.name} })
}

// Recipe response.

type RecipeDetailOut struct {
	Version string    `json:"version"`
	Recipe  RecipeOut `json:"recipe"`
}

// RecipeByID is the Battle.net recipe id, with the recipe items teaching it.
func (ix *Index) RecipeByID(id int32) *RecipeDetailOut {
	l := ix.Recipes.List
	i := sort.Search(len(l), func(i int) bool { return l[i].ID >= id })
	if i == len(l) || l[i].ID != id {
		return nil
	}
	return &RecipeDetailOut{Version: ix.Version, Recipe: ix.recipe(i, true)}
}
