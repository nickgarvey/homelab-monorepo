package fdb

import (
	"encoding/json"
	"reflect"
	"sort"
	"strconv"
)

// The column map. Column meanings are forever-db's, at commit
// c6f98052cdae8f56b1901322684d381a08cd423f (release 2026.11.29.62):
//   - tools/import_base.py docstring: npc, obj, item (first 3), quest, qg,
//     qe, drop, odrop, idrop, vend, rew, spw; qrw from its quest_template
//     import;
//   - tools/import_client.py docstring: item (all 14), taxi, umap, area, sla,
//     ieff;
//   - tools/build.py: vendx (its "vendors" block);
//   - tools/import_addons.py quest_extra: qx;
//   - tools/merge.py docstring: spz;
//   - README.md "Tables" for all of them.
//
// fdb:"N" is the position in the source array, fdb:"key" the table's key.
// Every table without an entry here is written by rawTable.
var specs = map[string]encoder{
	"item":  positional[Item](),
	"npc":   positional[NPC](),
	"obj":   positional[Object](),
	"quest": positional[Quest](),
	"qg":    questRelations,
	"qe":    questRelations,
	"qx":    positional[QuestDetail](),
	"qrw":   positional[QuestReward](),
	"rew":   idList[ItemQuest](),
	"drop":  listOf[Drop](),
	"odrop": listOf[Drop](),
	"idrop": listOf[Drop](),
	"vend":  idList[ItemVendor](),
	"vendx": vendorItems,
	"spw":   worldSpawns,
	"spz":   mapSpawns,
	"ieff":  listOf[ItemEffect](),
	"sla":   listOf[SkillLineAbility](),
	"area":  positional[Area](),
	"umap":  positional[UIMap](),
	"taxi":  positional[Taxi](),
}

// Item is item: [name, quality, reqLevel, itemLevel, class, subclass,
// inventoryType, icon, allowableClass, requiredSkill, requiredSkillRank,
// allowableRaces, minFaction, minReputation]. Rows from the base sources
// alone have only the first three.
type Item struct {
	ItemID            int32   `parquet:"item_id" fdb:"key"`
	Name              *string `parquet:"name" fdb:"0"`
	Quality           *int32  `parquet:"quality" fdb:"1"`
	RequiredLevel     *int32  `parquet:"required_level" fdb:"2"`
	ItemLevel         *int32  `parquet:"item_level" fdb:"3"`
	Class             *int32  `parquet:"class" fdb:"4"`
	Subclass          *int32  `parquet:"subclass" fdb:"5"`
	InventoryType     *int32  `parquet:"inventory_type" fdb:"6"`
	Icon              *int64  `parquet:"icon" fdb:"7"` // icon file data ID
	AllowableClass    *int64  `parquet:"allowable_class" fdb:"8"`
	RequiredSkill     *int32  `parquet:"required_skill" fdb:"9"`
	RequiredSkillRank *int32  `parquet:"required_skill_rank" fdb:"10"`
	AllowableRaces    *int64  `parquet:"allowable_races" fdb:"11"`
	MinFaction        *int32  `parquet:"min_faction" fdb:"12"`    // reputation needed to buy or use it
	MinReputation     *int32  `parquet:"min_reputation" fdb:"13"` // 0 Hated ... 7 Exalted
	Extra             *JSON   `parquet:"extra"`
}

// NPC is npc: [name, subname, minLevel, maxLevel, rank].
type NPC struct {
	NPCID    int32   `parquet:"npc_id" fdb:"key"`
	Name     *string `parquet:"name" fdb:"0"`
	Subname  *string `parquet:"subname" fdb:"1"`
	MinLevel *int32  `parquet:"min_level" fdb:"2"`
	MaxLevel *int32  `parquet:"max_level" fdb:"3"`
	Rank     *int32  `parquet:"rank" fdb:"4"`
	Extra    *JSON   `parquet:"extra"`
}

// Object is obj: [name].
type Object struct {
	ObjectID int32   `parquet:"object_id" fdb:"key"`
	Name     *string `parquet:"name" fdb:"0"`
	Extra    *JSON   `parquet:"extra"`
}

// Quest is quest: [title, level, minLevel].
type Quest struct {
	QuestID  int32   `parquet:"quest_id" fdb:"key"`
	Name     *string `parquet:"name" fdb:"0"`
	Level    *int32  `parquet:"level" fdb:"1"`
	MinLevel *int32  `parquet:"min_level" fdb:"2"`
	Extra    *JSON   `parquet:"extra"`
}

// QuestDetail is qx, QuestieDB's quest details (README numbers them from 1;
// positions here are from 0).
type QuestDetail struct {
	QuestID               int32    `parquet:"quest_id" fdb:"key"`
	RequiredRaces         *int64   `parquet:"required_races" fdb:"0"` // race mask
	RequiredClasses       *int64   `parquet:"required_classes" fdb:"1"`
	PreQuestSingle        []int32  `parquet:"pre_quest_single,list" fdb:"2"` // any one of these first
	PreQuestGroup         []int32  `parquet:"pre_quest_group,list" fdb:"3"`  // all of these first
	ExclusiveTo           []int32  `parquet:"exclusive_to,list" fdb:"4"`
	BreadcrumbFor         *int32   `parquet:"breadcrumb_for" fdb:"5"`
	NextInChain           *int32   `parquet:"next_in_chain" fdb:"6"`
	CreatureObjectives    []int32  `parquet:"creature_objectives,list" fdb:"7"`
	ObjectObjectives      []int32  `parquet:"object_objectives,list" fdb:"8"`
	ItemObjectives        []int32  `parquet:"item_objectives,list" fdb:"9"`
	ZoneOrSort            *int32   `parquet:"zone_or_sort" fdb:"10"` // area ID, or a negative quest sort
	QuestFlags            *int64   `parquet:"quest_flags" fdb:"11"`
	SpecialFlags          *int64   `parquet:"special_flags" fdb:"12"`
	RequiredSkill         []int32  `parquet:"required_skill,list" fdb:"13"`     // [skill, value]
	ReputationRewards     []int32  `parquet:"reputation_rewards,list" fdb:"14"` // [faction, value, ...]
	ExplorationSpots      *JSON    `parquet:"exploration_spots" fdb:"15"`       // {uiMap: [x, y, ...]}, 0-1000
	ParentQuest           *int32   `parquet:"parent_quest" fdb:"16"`
	SourceItem            *int32   `parquet:"source_item" fdb:"17"`                  // item the quest gives you to start it
	RequiredMinRep        []int32  `parquet:"required_min_rep,list" fdb:"18"`        // [faction, value]
	Breadcrumbs           []int32  `parquet:"breadcrumbs,list" fdb:"19"`             // quests that lead here
	RequiredSourceItems   []int32  `parquet:"required_source_items,list" fdb:"20"`   // items you make the objective from
	ExtraObjectiveSpots   *JSON    `parquet:"extra_objective_spots" fdb:"21"`        // {uiMap: [x, y, ...]}
	ExtraObjectiveTargets []string `parquet:"extra_objective_targets,list" fdb:"22"` // "c123", "o45", "i67"
	Extra                 *JSON    `parquet:"extra"`
}

// QuestReward is qrw: [money in copper, full XP (before the grey-quest
// penalty), choice items, fixed items].
type QuestReward struct {
	QuestID     int32   `parquet:"quest_id" fdb:"key"`
	Money       *int64  `parquet:"money" fdb:"0"`
	XP          *int32  `parquet:"xp" fdb:"1"`
	ChoiceItems []int32 `parquet:"choice_items,list" fdb:"2"`
	FixedItems  []int32 `parquet:"fixed_items,list" fdb:"3"`
	Extra       *JSON   `parquet:"extra"`
}

// QuestRelation is a row of qg (quest givers) or qe (quest enders):
// quest -> ["c123" creature, "o45" object, ...].
type QuestRelation struct {
	QuestID int32   `parquet:"quest_id"`
	Kind    *string `parquet:"kind"` // c creature, o object
	ID      *int32  `parquet:"id"`
	Extra   *JSON   `parquet:"extra"` // the reference, when it is not <letter><number>
}

// ItemQuest is rew: item -> [quest, ...], the quests that reward it.
type ItemQuest struct {
	ItemID  int32  `parquet:"item_id" fdb:"key"`
	QuestID *int32 `parquet:"quest_id" fdb:"0"`
	Extra   *JSON  `parquet:"extra"`
}

// ItemVendor is vend: item -> [npc, ...], the vendors that sell it.
type ItemVendor struct {
	ItemID int32  `parquet:"item_id" fdb:"key"`
	NPCID  *int32 `parquet:"npc_id" fdb:"0"`
	Extra  *JSON  `parquet:"extra"`
}

// Drop is drop (source: creature), odrop (object) or idrop (container
// item): item -> [[source, chance per 10000 (0: unknown)], ...].
type Drop struct {
	ItemID   int32  `parquet:"item_id" fdb:"key"`
	SourceID *int32 `parquet:"source_id" fdb:"0"`
	Chance   *int32 `parquet:"chance" fdb:"1"`
	Extra    *JSON  `parquet:"extra"`
}

// VendorItem is vendx, vendor details recorded in game: npc -> {item: {p
// price, s stack, n limited, c other costs, r requirements, u usable}}.
type VendorItem struct {
	NPCID        int32    `parquet:"npc_id"`
	ItemID       int32    `parquet:"item_id"`
	Price        *int64   `parquet:"price" fdb:"p"` // copper
	Stack        *int32   `parquet:"stack" fdb:"s"`
	Limited      *int32   `parquet:"limited" fdb:"n"`
	Costs        *JSON    `parquet:"costs" fdb:"c"` // other currencies or items
	Requirements []string `parquet:"requirements,list" fdb:"r"`
	Usable       *bool    `parquet:"usable" fdb:"u"` // false: the recorder could not use it; absent otherwise
	Extra        *JSON    `parquet:"extra"`
}

// Spawn is one point of spw ("c123"/"o45" -> [[map, x, y, x, y, ...], ...],
// world coordinates) or spz ("c123" -> {uiMap: [x, y, ...]}, map positions
// 0-1000).
type Spawn struct {
	Kind  string   `parquet:"kind"` // c creature, o object
	ID    int32    `parquet:"id"`
	Map   *int32   `parquet:"map"` // spw: continent map ID; spz: uiMap ID
	X     *float64 `parquet:"x"`
	Y     *float64 `parquet:"y"`
	Extra *JSON    `parquet:"extra"` // a group that is not a list of numbers
}

// ItemEffect is ieff: item -> [[spell, trigger, charges, cooldownMs,
// categoryCooldownMs], ...]. A recipe item's teaching spell has trigger 6.
type ItemEffect struct {
	ItemID             int32  `parquet:"item_id" fdb:"key"`
	SpellID            *int32 `parquet:"spell_id" fdb:"0"`
	Trigger            *int32 `parquet:"trigger" fdb:"1"`
	Charges            *int32 `parquet:"charges" fdb:"2"`
	CooldownMs         *int64 `parquet:"cooldown_ms" fdb:"3"`
	CategoryCooldownMs *int64 `parquet:"category_cooldown_ms" fdb:"4"`
	Extra              *JSON  `parquet:"extra"`
}

// SkillLineAbility is sla: spell -> [[skillLine, minRank, trivialLow,
// trivialHigh, acquire, classMask, numSkillUps, supersedes], ...].
type SkillLineAbility struct {
	SpellID       int32  `parquet:"spell_id" fdb:"key"`
	SkillLine     *int32 `parquet:"skill_line" fdb:"0"`
	MinRank       *int32 `parquet:"min_rank" fdb:"1"`
	TrivialLow    *int32 `parquet:"trivial_low" fdb:"2"`
	TrivialHigh   *int32 `parquet:"trivial_high" fdb:"3"`
	AcquireMethod *int32 `parquet:"acquire_method" fdb:"4"`
	ClassMask     *int64 `parquet:"class_mask" fdb:"5"`
	NumSkillUps   *int32 `parquet:"num_skill_ups" fdb:"6"`
	Supersedes    *int32 `parquet:"supersedes" fdb:"7"` // spell
	Extra         *JSON  `parquet:"extra"`
}

// Area is area, zones and sub-zones: [name, continent, parent,
// explorationLevel, factionMask, flags].
type Area struct {
	AreaID           int32   `parquet:"area_id" fdb:"key"`
	Name             *string `parquet:"name" fdb:"0"`
	Continent        *int32  `parquet:"continent" fdb:"1"`
	Parent           *int32  `parquet:"parent" fdb:"2"` // 0 for a zone
	ExplorationLevel *int32  `parquet:"exploration_level" fdb:"3"`
	FactionMask      *int64  `parquet:"faction_mask" fdb:"4"`
	Flags            *int64  `parquet:"flags" fdb:"5"`
	Extra            *JSON   `parquet:"extra"`
}

// UIMap is umap, UI maps: [name, parent, type, flags].
type UIMap struct {
	UIMapID int32   `parquet:"ui_map_id" fdb:"key"`
	Name    *string `parquet:"name" fdb:"0"`
	Parent  *int32  `parquet:"parent" fdb:"1"`
	Type    *int32  `parquet:"type" fdb:"2"`
	Flags   *int64  `parquet:"flags" fdb:"3"`
	Extra   *JSON   `parquet:"extra"`
}

// Taxi is taxi, flight masters: [name, continent, x, y, z, flags,
// mountHorde, mountAlliance].
type Taxi struct {
	TaxiID        int32    `parquet:"taxi_id" fdb:"key"`
	Name          *string  `parquet:"name" fdb:"0"`
	Continent     *int32   `parquet:"continent" fdb:"1"`
	X             *float64 `parquet:"x" fdb:"2"`
	Y             *float64 `parquet:"y" fdb:"3"`
	Z             *float64 `parquet:"z" fdb:"4"`
	Flags         *int64   `parquet:"flags" fdb:"5"`
	MountHorde    *int32   `parquet:"mount_horde" fdb:"6"`
	MountAlliance *int32   `parquet:"mount_alliance" fdb:"7"`
	Extra         *JSON    `parquet:"extra"`
}

// idList is a table of key -> [id, ...]: one row per id.
func idList[T any]() encoder {
	return func(entries []entry, t *Table) ([]byte, int, error) {
		var rows []T
		for _, e := range entries {
			var list []json.RawMessage
			var probe T
			if json.Unmarshal(e.value, &list) != nil || !setKey(reflect.ValueOf(&probe).Elem(), e.key) {
				t.Skipped++
				continue
			}
			for _, el := range list {
				var r T
				v := reflect.ValueOf(&r).Elem()
				setKey(v, e.key)
				fill(v, map[string]json.RawMessage{"0": el}, t)
				rows = append(rows, r)
			}
		}
		return writeParquet(rows)
	}
}

func questRelations(entries []entry, t *Table) ([]byte, int, error) {
	var rows []QuestRelation
	for _, e := range entries {
		q, err := strconv.ParseInt(e.key, 10, 32)
		var list []json.RawMessage
		if err != nil || json.Unmarshal(e.value, &list) != nil {
			t.Skipped++
			continue
		}
		for _, el := range list {
			r := QuestRelation{QuestID: int32(q)}
			var s string
			if json.Unmarshal(el, &s) == nil {
				if kind, id, ok := splitRef(s); ok {
					r.Kind, r.ID = &kind, &id
					rows = append(rows, r)
					continue
				}
			}
			t.Mismatched++
			j := JSON(el)
			r.Extra = &j
			rows = append(rows, r)
		}
	}
	return writeParquet(rows)
}

func vendorItems(entries []entry, t *Table) ([]byte, int, error) {
	var rows []VendorItem
	for _, e := range entries {
		npc, err := strconv.ParseInt(e.key, 10, 32)
		var items map[string]json.RawMessage
		if err != nil || json.Unmarshal(e.value, &items) != nil {
			t.Skipped++
			continue
		}
		start := len(rows)
		for k, raw := range items {
			item, err := strconv.ParseInt(k, 10, 32)
			var members map[string]json.RawMessage
			if err != nil || json.Unmarshal(raw, &members) != nil {
				t.Skipped++
				continue
			}
			r := VendorItem{NPCID: int32(npc), ItemID: int32(item)}
			fill(reflect.ValueOf(&r).Elem(), members, t)
			rows = append(rows, r)
		}
		sortRows(rows[start:], func(a, b VendorItem) bool { return a.ItemID < b.ItemID })
	}
	return writeParquet(rows)
}

func spawnKey(key string, t *Table) (string, int32, bool) {
	kind, id, ok := splitRef(key)
	if !ok {
		t.Skipped++
	}
	return kind, id, ok
}

// points appends a row per (x, y) pair, or one Extra row if pts is not a
// flat list of numbers in pairs.
func points(rows []Spawn, base Spawn, raw json.RawMessage, skip int, t *Table) []Spawn {
	var nums []float64
	if json.Unmarshal(raw, &nums) != nil || len(nums) < skip || (len(nums)-skip)%2 != 0 {
		t.Mismatched++
		j := JSON(raw)
		base.Extra = &j
		return append(rows, base)
	}
	if skip == 1 {
		m := int32(nums[0])
		base.Map = &m
	}
	for i := skip; i+1 < len(nums); i += 2 {
		r := base
		x, y := nums[i], nums[i+1]
		r.X, r.Y = &x, &y
		rows = append(rows, r)
	}
	return rows
}

func worldSpawns(entries []entry, t *Table) ([]byte, int, error) {
	var rows []Spawn
	for _, e := range entries {
		kind, id, ok := spawnKey(e.key, t)
		var groups []json.RawMessage
		if !ok || json.Unmarshal(e.value, &groups) != nil {
			if ok {
				t.Skipped++
			}
			continue
		}
		for _, g := range groups {
			rows = points(rows, Spawn{Kind: kind, ID: id}, g, 1, t)
		}
	}
	return writeParquet(rows)
}

func mapSpawns(entries []entry, t *Table) ([]byte, int, error) {
	var rows []Spawn
	for _, e := range entries {
		kind, id, ok := spawnKey(e.key, t)
		var maps map[string]json.RawMessage
		if !ok || json.Unmarshal(e.value, &maps) != nil {
			if ok {
				t.Skipped++
			}
			continue
		}
		keys := make([]string, 0, len(maps))
		for k := range maps {
			keys = append(keys, k)
		}
		sortRows(keys, keyLess)
		for _, k := range keys {
			base := Spawn{Kind: kind, ID: id}
			m, err := strconv.ParseInt(k, 10, 32)
			if err != nil {
				t.Mismatched++
				b, _ := json.Marshal(map[string]json.RawMessage{k: maps[k]})
				j := JSON(b)
				base.Extra = &j
				rows = append(rows, base)
				continue
			}
			m32 := int32(m)
			base.Map = &m32
			rows = points(rows, base, maps[k], 0, t)
		}
	}
	return writeParquet(rows)
}

func sortRows[T any](s []T, less func(a, b T) bool) {
	sort.Slice(s, func(i, j int) bool { return less(s[i], s[j]) })
}
