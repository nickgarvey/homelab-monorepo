package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/parquet-go/parquet-go"

	"homelab/wow-gamedata/internal/blob"
	"homelab/wow-gamedata/internal/fdb"
	"homelab/wow-gamedata/internal/syncer"
)

// Ref names a creature ('c'), object ('o') or container item ('i'), the way
// forever-db's "c123" keys do.
type Ref struct {
	Kind byte
	ID   int32
}

// Item is what the API keeps of an item row.
type Item struct {
	ID                int32  `json:"id"`
	Name              string `json:"name"`
	Quality           *int32 `json:"quality,omitempty"`
	RequiredLevel     *int32 `json:"required_level,omitempty"`
	ItemLevel         *int32 `json:"item_level,omitempty"`
	Class             *int32 `json:"class,omitempty"`
	Subclass          *int32 `json:"subclass,omitempty"`
	InventoryType     *int32 `json:"inventory_type,omitempty"`
	Icon              *int64 `json:"icon,omitempty"`
	RequiredSkill     *int32 `json:"required_skill,omitempty"`
	RequiredSkillRank *int32 `json:"required_skill_rank,omitempty"`
	AllowableClass    *int64 `json:"allowable_class,omitempty"`
	AllowableRaces    *int64 `json:"allowable_races,omitempty"`
	MinFaction        *int32 `json:"min_faction,omitempty"`
	MinReputation     *int32 `json:"min_reputation,omitempty"`
	lower             string // name, lower-cased, for search
}

type NPC struct {
	ID       int32  `json:"id"`
	Name     string `json:"name"`
	Subname  string `json:"subname,omitempty"`
	MinLevel *int32 `json:"min_level,omitempty"`
	MaxLevel *int32 `json:"max_level,omitempty"`
	Rank     *int32 `json:"rank,omitempty"` // 1 elite, 2 rare elite, 3 boss, 4 rare
	lower    string
}

// Quest joins quest, qx, qrw, qg and qe.
type Quest struct {
	ID                 int32   `json:"id"`
	Name               string  `json:"name"`
	Level              *int32  `json:"level,omitempty"`
	MinLevel           *int32  `json:"min_level,omitempty"`
	ZoneOrSort         *int32  `json:"zone_or_sort,omitempty"` // area ID, or a negative quest sort
	RequiredRaces      *int64  `json:"required_races,omitempty"`
	RequiredClasses    *int64  `json:"required_classes,omitempty"`
	PreQuestSingle     []int32 `json:"pre_quest_single,omitempty"`
	PreQuestGroup      []int32 `json:"pre_quest_group,omitempty"`
	NextInChain        *int32  `json:"next_in_chain,omitempty"`
	BreadcrumbFor      *int32  `json:"breadcrumb_for,omitempty"`
	RequiredSkill      []int32 `json:"required_skill,omitempty"`
	ReputationRewards  []int32 `json:"reputation_rewards,omitempty"`
	SourceItem         *int32  `json:"source_item,omitempty"`
	ItemObjectives     []int32 `json:"-"`
	CreatureObjectives []int32 `json:"-"`
	ObjectObjectives   []int32 `json:"-"`
	Money              *int64  `json:"-"`
	XP                 *int32  `json:"-"`
	ChoiceItems        []int32 `json:"-"`
	FixedItems         []int32 `json:"-"`
	Givers             []Ref   `json:"-"`
	Enders             []Ref   `json:"-"`
	lower              string
}

type Area struct {
	ID               int32  `json:"id"`
	Name             string `json:"name"`
	Continent        *int32 `json:"continent,omitempty"`
	Parent           int32  `json:"-"`
	ExplorationLevel *int32 `json:"exploration_level,omitempty"`
	FactionMask      *int64 `json:"faction_mask,omitempty"`
	UIMap            int32  `json:"ui_map,omitempty"` // from zbord
	lower            string
}

type UIMap struct {
	ID     int32
	Name   string
	Parent int32
}

// Point is a map position: uiMap and 0-1000 coordinates (spz).
type Point struct {
	Map  int32
	X, Y float32
}

// Drop is a source of an item; Chance is per 10000, 0 when unknown.
type Drop struct {
	Source Ref
	Chance int32
}

type ItemChance struct {
	Item   int32
	Chance int32
}

// VendorDetail is a vendx entry, recorded in game.
type VendorDetail struct {
	Price        *int64          `json:"price,omitempty"` // copper
	Stack        *int32          `json:"stack,omitempty"`
	Limited      *int32          `json:"limited,omitempty"`
	Costs        json.RawMessage `json:"costs,omitempty"`
	Requirements []string        `json:"requirements,omitempty"`
	Usable       *bool           `json:"usable,omitempty"`
}

// Teach is a spell an item teaches (ieff trigger 6), with its skill line
// from sla when it is a profession spell.
type Teach struct {
	Spell     int32
	SkillLine *int32
	MinRank   *int32
	Trivial   [2]*int32 // trivialLow, trivialHigh
}

type questReward struct {
	Quest  int32
	Choice bool
}

// Game is one version of forever-db, indexed for the endpoints.
type Game struct {
	Version     string
	Build       string
	PublishedAt time.Time
	LoadedAt    time.Time

	Items   map[int32]*Item
	NPCs    map[int32]*NPC
	Objects map[int32]string
	Quests  map[int32]*Quest
	Areas   map[int32]*Area
	UIMaps  map[int32]*UIMap
	uiArea  map[int32]int32 // uiMap -> zone area (zbord)

	drops       map[int32][]Drop     // item -> sources, likeliest first
	dropsBy     map[Ref][]ItemChance // source -> items, likeliest first
	vendors     map[int32][]int32    // item -> NPCs (vend, vendx)
	sells       map[int32][]int32    // NPC -> items
	vendx       map[[2]int32]*VendorDetail
	rewardOf    map[int32][]questReward // item -> quests rewarding it
	objectiveOf map[int32][]int32       // item -> quests needing it
	gives       map[Ref][]int32
	ends        map[Ref][]int32
	spawns      map[Ref][]Point
	maps        map[Ref][]mapCount // uiMaps a creature or object spawns on, most spawns first
	zoneNPCs    map[int32][]int32  // zone area -> NPCs spawning on its uiMap
	zoneQuests  map[int32][]int32  // area -> quests (qx zone_or_sort)
	subzones    map[int32][]int32  // area -> its sub-zones
	teach       map[int32][]Teach  // item -> spells it teaches

	Rows map[string]int // rows read per table
}

type mapCount struct {
	Map int32
	N   int32
}

// tables lists every table the API reads.
var tables = []string{"item", "npc", "obj", "quest", "qx", "qrw", "qg", "qe", "rew", "drop", "odrop", "idrop",
	"vend", "vendx", "spz", "ieff", "sla", "area", "umap", "zbord"}

// each decodes a table of version, a batch at a time, calling fn for each
// row. A table missing from the version reads as empty.
func each[T any](ctx context.Context, store blob.Store, table, version string, rows map[string]int, fn func(*T)) error {
	b, err := store.Get(ctx, syncer.TableKey(table, version))
	if errors.Is(err, blob.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	r := parquet.NewGenericReader[T](bytes.NewReader(b))
	defer r.Close()
	buf := make([]T, 1024)
	for {
		clear(buf)
		n, err := r.Read(buf)
		for i := range n {
			fn(&buf[i])
		}
		rows[table] += n
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("table %s: %w", table, err)
		}
	}
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func refOf(kind *string, id *int32) (Ref, bool) {
	if kind == nil || id == nil || len(*kind) != 1 {
		return Ref{}, false
	}
	return Ref{(*kind)[0], *id}, true
}

// LoadGame reads the version cur names from store.
func LoadGame(ctx context.Context, store blob.Store, cur *syncer.Current) (*Game, error) {
	v := cur.Version
	g := &Game{
		Version: v, Build: cur.Build, PublishedAt: cur.PublishedAt, LoadedAt: time.Now().UTC(),
		Items: map[int32]*Item{}, NPCs: map[int32]*NPC{}, Objects: map[int32]string{}, Quests: map[int32]*Quest{},
		Areas: map[int32]*Area{}, UIMaps: map[int32]*UIMap{}, uiArea: map[int32]int32{},
		vendx: map[[2]int32]*VendorDetail{}, teach: map[int32][]Teach{}, Rows: map[string]int{},
	}
	rows := g.Rows
	errs := []error{
		each(ctx, store, "item", v, rows, func(r *fdb.Item) {
			g.Items[r.ItemID] = &Item{ID: r.ItemID, Name: str(r.Name), Quality: r.Quality, RequiredLevel: r.RequiredLevel,
				ItemLevel: r.ItemLevel, Class: r.Class, Subclass: r.Subclass, InventoryType: r.InventoryType, Icon: r.Icon,
				RequiredSkill: r.RequiredSkill, RequiredSkillRank: r.RequiredSkillRank, AllowableClass: r.AllowableClass,
				AllowableRaces: r.AllowableRaces, MinFaction: r.MinFaction, MinReputation: r.MinReputation,
				lower: strings.ToLower(str(r.Name))}
		}),
		each(ctx, store, "npc", v, rows, func(r *fdb.NPC) {
			g.NPCs[r.NPCID] = &NPC{ID: r.NPCID, Name: str(r.Name), Subname: str(r.Subname), MinLevel: r.MinLevel,
				MaxLevel: r.MaxLevel, Rank: r.Rank, lower: strings.ToLower(str(r.Name))}
		}),
		each(ctx, store, "obj", v, rows, func(r *fdb.Object) { g.Objects[r.ObjectID] = str(r.Name) }),
		each(ctx, store, "area", v, rows, func(r *fdb.Area) {
			a := &Area{ID: r.AreaID, Name: str(r.Name), Continent: r.Continent, ExplorationLevel: r.ExplorationLevel,
				FactionMask: r.FactionMask, lower: strings.ToLower(str(r.Name))}
			if r.Parent != nil {
				a.Parent = *r.Parent
			}
			g.Areas[r.AreaID] = a
		}),
		each(ctx, store, "umap", v, rows, func(r *fdb.UIMap) {
			m := &UIMap{ID: r.UIMapID, Name: str(r.Name)}
			if r.Parent != nil {
				m.Parent = *r.Parent
			}
			g.UIMaps[r.UIMapID] = m
		}),
		each(ctx, store, "zbord", v, rows, func(r *fdb.RawEntry) {
			var z struct {
				UI int32 `json:"ui"`
			}
			var id int32
			if _, err := fmt.Sscan(r.Key, &id); err == nil && json.Unmarshal([]byte(r.Value), &z) == nil && z.UI != 0 {
				g.uiArea[z.UI] = id
			}
		}),
	}
	quest := func(id int32) *Quest {
		q := g.Quests[id]
		if q == nil {
			q = &Quest{ID: id}
			g.Quests[id] = q
		}
		return q
	}
	errs = append(errs,
		each(ctx, store, "quest", v, rows, func(r *fdb.Quest) {
			q := quest(r.QuestID)
			q.Name, q.Level, q.MinLevel, q.lower = str(r.Name), r.Level, r.MinLevel, strings.ToLower(str(r.Name))
		}),
		each(ctx, store, "qx", v, rows, func(r *fdb.QuestDetail) {
			q := quest(r.QuestID)
			q.ZoneOrSort, q.RequiredRaces, q.RequiredClasses = r.ZoneOrSort, r.RequiredRaces, r.RequiredClasses
			q.PreQuestSingle, q.PreQuestGroup, q.NextInChain, q.BreadcrumbFor = r.PreQuestSingle, r.PreQuestGroup, r.NextInChain, r.BreadcrumbFor
			q.RequiredSkill, q.ReputationRewards, q.SourceItem = r.RequiredSkill, r.ReputationRewards, r.SourceItem
			q.ItemObjectives, q.CreatureObjectives, q.ObjectObjectives = r.ItemObjectives, r.CreatureObjectives, r.ObjectObjectives
		}),
		each(ctx, store, "qrw", v, rows, func(r *fdb.QuestReward) {
			q := quest(r.QuestID)
			q.Money, q.XP, q.ChoiceItems, q.FixedItems = r.Money, r.XP, r.ChoiceItems, r.FixedItems
		}),
		each(ctx, store, "qg", v, rows, func(r *fdb.QuestRelation) {
			if ref, ok := refOf(r.Kind, r.ID); ok {
				q := quest(r.QuestID)
				q.Givers = append(q.Givers, ref)
			}
		}),
		each(ctx, store, "qe", v, rows, func(r *fdb.QuestRelation) {
			if ref, ok := refOf(r.Kind, r.ID); ok {
				q := quest(r.QuestID)
				q.Enders = append(q.Enders, ref)
			}
		}),
	)

	var drops []kv[int32, Drop]
	dropTable := func(table string, kind byte) error {
		return each(ctx, store, table, v, rows, func(r *fdb.Drop) {
			if r.SourceID == nil {
				return
			}
			c := int32(0)
			if r.Chance != nil {
				c = *r.Chance
			}
			drops = append(drops, kv[int32, Drop]{r.ItemID, Drop{Ref{kind, *r.SourceID}, c}})
		})
	}
	errs = append(errs, dropTable("drop", 'c'), dropTable("odrop", 'o'), dropTable("idrop", 'i'))

	var vend []kv[int32, int32]
	errs = append(errs,
		each(ctx, store, "vend", v, rows, func(r *fdb.ItemVendor) {
			if r.NPCID != nil {
				vend = append(vend, kv[int32, int32]{r.ItemID, *r.NPCID})
			}
		}),
		each(ctx, store, "vendx", v, rows, func(r *fdb.VendorItem) {
			d := &VendorDetail{Price: r.Price, Stack: r.Stack, Limited: r.Limited, Requirements: r.Requirements, Usable: r.Usable}
			if r.Costs != nil {
				d.Costs = json.RawMessage(*r.Costs)
			}
			g.vendx[[2]int32{r.NPCID, r.ItemID}] = d
			vend = append(vend, kv[int32, int32]{r.ItemID, r.NPCID})
		}),
	)

	var rew []kv[int32, questReward]
	errs = append(errs, each(ctx, store, "rew", v, rows, func(r *fdb.ItemQuest) {
		if r.QuestID != nil {
			rew = append(rew, kv[int32, questReward]{r.ItemID, questReward{Quest: *r.QuestID}})
		}
	}))

	var spawns []kv[Ref, Point]
	errs = append(errs, each(ctx, store, "spz", v, rows, func(r *fdb.Spawn) {
		if r.Map == nil || r.X == nil || r.Y == nil || len(r.Kind) != 1 {
			return
		}
		spawns = append(spawns, kv[Ref, Point]{Ref{r.Kind[0], r.ID}, Point{*r.Map, float32(*r.X), float32(*r.Y)}})
	}))

	sla := map[int32][]fdb.SkillLineAbility{}
	errs = append(errs, each(ctx, store, "sla", v, rows, func(r *fdb.SkillLineAbility) {
		if r.SkillLine != nil {
			sla[r.SpellID] = append(sla[r.SpellID], fdb.SkillLineAbility{SpellID: r.SpellID, SkillLine: r.SkillLine,
				MinRank: r.MinRank, TrivialLow: r.TrivialLow, TrivialHigh: r.TrivialHigh})
		}
	}))
	var teachRows []fdb.ItemEffect
	errs = append(errs, each(ctx, store, "ieff", v, rows, func(r *fdb.ItemEffect) {
		if r.SpellID != nil && r.Trigger != nil && *r.Trigger == 6 {
			teachRows = append(teachRows, fdb.ItemEffect{ItemID: r.ItemID, SpellID: r.SpellID})
		}
	}))
	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("version %s: %w", v, err)
	}

	for _, e := range teachRows {
		ls := sla[*e.SpellID]
		if len(ls) == 0 {
			g.teach[e.ItemID] = append(g.teach[e.ItemID], Teach{Spell: *e.SpellID})
		}
		for _, l := range ls {
			g.teach[e.ItemID] = append(g.teach[e.ItemID], Teach{Spell: *e.SpellID, SkillLine: l.SkillLine, MinRank: l.MinRank,
				Trivial: [2]*int32{l.TrivialLow, l.TrivialHigh}})
		}
	}

	g.drops = group(drops, func(a, b Drop) bool { return byChance(a.Chance, b.Chance, a.Source.ID, b.Source.ID) })
	inv := make([]kv[Ref, ItemChance], len(drops))
	for i, d := range drops {
		inv[i] = kv[Ref, ItemChance]{d.v.Source, ItemChance{d.k, d.v.Chance}}
	}
	drops = nil
	g.dropsBy = group(inv, func(a, b ItemChance) bool { return byChance(a.Chance, b.Chance, a.Item, b.Item) })

	vend = dedupe(vend)
	g.vendors = group(vend, func(a, b int32) bool { return a < b })
	sells := make([]kv[int32, int32], len(vend))
	for i, p := range vend {
		sells[i] = kv[int32, int32]{p.v, p.k}
	}
	g.sells = group(sells, func(a, b int32) bool { return a < b })

	var obj []kv[int32, int32]
	var gives, ends []kv[Ref, int32]
	var zq []kv[int32, int32]
	for _, q := range g.Quests {
		for _, it := range q.FixedItems {
			rew = append(rew, kv[int32, questReward]{it, questReward{Quest: q.ID}})
		}
		for _, it := range q.ChoiceItems {
			rew = append(rew, kv[int32, questReward]{it, questReward{Quest: q.ID, Choice: true}})
		}
		for _, it := range q.ItemObjectives {
			obj = append(obj, kv[int32, int32]{it, q.ID})
		}
		for _, r := range q.Givers {
			gives = append(gives, kv[Ref, int32]{r, q.ID})
		}
		for _, r := range q.Enders {
			ends = append(ends, kv[Ref, int32]{r, q.ID})
		}
		if q.ZoneOrSort != nil && *q.ZoneOrSort > 0 {
			zq = append(zq, kv[int32, int32]{*q.ZoneOrSort, q.ID})
		}
	}
	// rew and qrw overlap: keep one entry per (item, quest), a choice when
	// qrw says so.
	sort.Slice(rew, func(i, j int) bool {
		if rew[i].k != rew[j].k {
			return rew[i].k < rew[j].k
		}
		if rew[i].v.Quest != rew[j].v.Quest {
			return rew[i].v.Quest < rew[j].v.Quest
		}
		return rew[i].v.Choice && !rew[j].v.Choice
	})
	out := rew[:0]
	for i, r := range rew {
		if i > 0 && r.k == rew[i-1].k && r.v.Quest == rew[i-1].v.Quest {
			continue
		}
		out = append(out, r)
	}
	g.rewardOf = group(out, func(a, b questReward) bool { return a.Quest < b.Quest })
	g.objectiveOf = group(dedupe(obj), func(a, b int32) bool { return a < b })
	g.gives = group(dedupe(gives), func(a, b int32) bool { return a < b })
	g.ends = group(dedupe(ends), func(a, b int32) bool { return a < b })
	g.zoneQuests = group(zq, func(a, b int32) bool { return a < b })

	g.spawns = group(spawns, func(a, b Point) bool {
		if a.Map != b.Map {
			return a.Map < b.Map
		}
		if a.X != b.X {
			return a.X < b.X
		}
		return a.Y < b.Y
	})
	spawns = nil
	g.maps = make(map[Ref][]mapCount, len(g.spawns))
	var zn []kv[int32, int32]
	for ref, pts := range g.spawns {
		var mc []mapCount
		for _, p := range pts { // sorted by map
			if n := len(mc); n > 0 && mc[n-1].Map == p.Map {
				mc[n-1].N++
			} else {
				mc = append(mc, mapCount{p.Map, 1})
			}
		}
		sort.SliceStable(mc, func(i, j int) bool { return mc[i].N > mc[j].N })
		g.maps[ref] = mc
		if ref.Kind == 'c' {
			for _, m := range mc {
				if a, ok := g.uiArea[m.Map]; ok {
					zn = append(zn, kv[int32, int32]{a, ref.ID})
				}
			}
		}
	}
	g.zoneNPCs = group(dedupe(zn), func(a, b int32) bool { return a < b })

	var sub []kv[int32, int32]
	for _, a := range g.Areas {
		if a.Parent != 0 {
			sub = append(sub, kv[int32, int32]{a.Parent, a.ID})
		}
	}
	g.subzones = group(sub, func(a, b int32) bool { return a < b })
	for ui, area := range g.uiArea {
		if a := g.Areas[area]; a != nil {
			a.UIMap = ui
		}
	}
	return g, nil
}

// byChance orders by chance (highest first; unknown, 0, last), then id.
func byChance(a, b, ida, idb int32) bool {
	if a != b {
		return a > b
	}
	return ida < idb
}

type kv[K comparable, V any] struct {
	k K
	v V
}

// group turns pairs into a map of slices that share one backing array, each
// slice sorted by less.
func group[K comparable, V any](pairs []kv[K, V], less func(a, b V) bool) map[K][]V {
	counts := map[K]int{}
	for _, p := range pairs {
		counts[p.k]++
	}
	backing := make([]V, len(pairs))
	start := make(map[K]int, len(counts))
	off := 0
	for k, n := range counts {
		start[k] = off
		off += n
	}
	fill := make(map[K]int, len(counts))
	for _, p := range pairs {
		backing[start[p.k]+fill[p.k]] = p.v
		fill[p.k]++
	}
	out := make(map[K][]V, len(counts))
	for k, s := range start {
		n := counts[k]
		vs := backing[s : s+n : s+n]
		sort.SliceStable(vs, func(i, j int) bool { return less(vs[i], vs[j]) })
		out[k] = vs
	}
	return out
}

func dedupe[K, V comparable](pairs []kv[K, V]) []kv[K, V] {
	seen := make(map[kv[K, V]]bool, len(pairs))
	out := pairs[:0]
	for _, p := range pairs {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}
