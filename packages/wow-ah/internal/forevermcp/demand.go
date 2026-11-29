package forevermcp

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"homelab/wow-ah/internal/query"
)

// item_demand's limits: the window and the game data lists.
const (
	DemandHours    = 24
	DemandHoursMax = 14 * 24
	demandList     = 10
)

// How many item_listings rows item_demand reads per house: pages of the
// API's max_rows cap. Variables for the tests.
var (
	demandRows  = query.ItemRowsLimitMax
	demandPages = 3
)

// DemandHouses is item_demand's default houses: the user's Alliance house
// and Blackwater.
var DemandHouses = []int{110, 116}

type ItemDemandIn struct {
	ItemID int32 `json:"item_id"`
	Houses []int `json:"houses,omitempty" jsonschema:"default 110 and 116"`
	Hours  int   `json:"hours,omitempty" jsonschema:"the window, ending now, in hours (default 24, max 336 = 14 days)"`
}

type List[T any] struct {
	Items     []T  `json:"items"`
	Total     int  `json:"total"`
	Truncated bool `json:"truncated"`
}

func listOf[S, T any](l gdList[S], f func(S) T) List[T] {
	out := List[T]{Items: make([]T, 0, len(l.Items)), Total: l.Total, Truncated: l.Truncated}
	for _, s := range l.Items {
		out.Items = append(out.Items, f(s))
	}
	return out
}

type RecipeUse struct {
	RecipeRef
	Quantity    int32      `json:"quantity" jsonschema:"of this item per craft"`
	CraftedItem *gdItemRef `json:"crafted_item,omitempty"`
}

type QuestRef struct {
	ID    int32  `json:"id"`
	Name  string `json:"name,omitempty"`
	Level *int32 `json:"level,omitempty"`
}

type DropRef struct {
	Kind   string   `json:"kind" jsonschema:"npc, object or item (a container)"`
	ID     int32    `json:"id"`
	Name   string   `json:"name,omitempty"`
	Zone   string   `json:"zone,omitempty"`
	Chance *float64 `json:"chance_pct" jsonschema:"null: unknown"`
}

type VendorOut struct {
	VendorRef
	Price *int64 `json:"price,omitempty" jsonschema:"copper, when recorded in game"`
	Stack *int32 `json:"stack,omitempty"`
}

type RewardRef struct {
	QuestRef
	Choice bool `json:"choice" jsonschema:"one of several rewards to choose from"`
}

type TeachRef struct {
	SpellID    int32       `json:"spell_id"`
	Profession string      `json:"profession,omitempty"`
	MinRank    *int32      `json:"min_rank,omitempty"`
	Recipes    []RecipeRef `json:"recipes"`
}

type GameUses struct {
	Recipes List[RecipeUse] `json:"recipes" jsonschema:"recipes taking it as a reagent"`
	Quests  List[QuestRef]  `json:"quests" jsonschema:"quests needing it as an objective"`
}

type GameSources struct {
	Drops        List[DropRef]   `json:"drops"`
	Vendors      List[VendorOut] `json:"vendors"`
	QuestRewards List[RewardRef] `json:"quest_rewards"`
	CraftedBy    List[RecipeRef] `json:"crafted_by"`
}

type GameOut struct {
	Version string      `json:"version" jsonschema:"the forever-db version"`
	Uses    GameUses    `json:"uses"`
	Sources GameSources `json:"sources"`
	Teaches []TeachRef  `json:"teaches,omitempty" jsonschema:"for a recipe item: what it teaches"`
}

type NowOut struct {
	Snapshots []SnapshotRef `json:"snapshots"`
	Price
}

type WindowOut struct {
	From      time.Time `json:"from"`
	To        time.Time `json:"to"`
	CoveredTo time.Time `json:"covered_to" jsonschema:"the last snapshot counted; before to when truncated"`
	Truncated bool      `json:"truncated" jsonschema:"the item had too many listings to read the whole window"`
	Snapshots int       `json:"snapshots" jsonschema:"snapshots of the item's kind in the window"`
	// Averages and flows over consecutive snapshots.
	AvgUnits          int64 `json:"avg_units_listed" jsonschema:"units on the house, averaged over the snapshots"`
	NewListings       int   `json:"new_listings" jsonschema:"listings that appeared after the window's first snapshot"`
	UnitsListed       int64 `json:"units_listed" jsonschema:"units in those new listings"`
	ListingsGone      int   `json:"listings_gone"`
	UnitsGone         int64 `json:"units_gone" jsonschema:"units that disappeared between consecutive snapshots (listings gone, and stacks bought down): an upper bound on sales, since it includes expiries and cancellations"`
	UnitsGoneNotShort int64 `json:"units_gone_not_short" jsonschema:"units_gone without listings whose time left was SHORT, which may have expired"`
}

type HouseDemand struct {
	House  int       `json:"house"`
	Name   string    `json:"name,omitempty"`
	Kind   string    `json:"kind,omitempty" jsonschema:"auctions or commodities; absent when the item had no listing in the window"`
	Now    NowOut    `json:"now"`
	Window WindowOut `json:"window"`
}

type ItemDemandOut struct {
	ItemID int32         `json:"item_id"`
	Name   string        `json:"name,omitempty"`
	Game   *GameOut      `json:"game" jsonschema:"from forever-db and the Battle.net recipes; null when forever-db lacks the item"`
	Houses []HouseDemand `json:"houses"`
	Note   string        `json:"note"`
}

const demandNote = "units_gone is not sales: it counts every unit that disappeared between consecutive snapshots, " +
	"so it includes listings that expired or were cancelled, and is an upper bound on what sold. " +
	"Lists from the game data are capped at 10 and say their total."

// ItemDemand is an item's uses and sources, and its listings on houses now
// and over a window.
func (f *Front) ItemDemand(ctx context.Context, in ItemDemandIn) (ItemDemandOut, error) {
	if in.ItemID == 0 {
		return ItemDemandOut{}, &APIError{Code: 400, Msg: "item_id is required"}
	}
	hours := in.Hours
	switch {
	case hours == 0:
		hours = DemandHours
	case hours < 0 || hours > DemandHoursMax:
		return ItemDemandOut{}, &APIError{Code: 400, Msg: fmt.Sprintf("hours: 1 to %d", DemandHoursMax)}
	}
	houses := slices.Clone(in.Houses)
	if len(houses) == 0 {
		houses = slices.Clone(DemandHouses)
	}
	slices.Sort(houses)
	houses = slices.Compact(houses)
	names, err := f.houseNames(ctx)
	if err != nil {
		return ItemDemandOut{}, err
	}
	for _, h := range houses {
		if err := checkHouse(names, h); err != nil {
			return ItemDemandOut{}, err
		}
	}
	to := f.now().Truncate(time.Second)
	from := to.Add(-time.Duration(hours) * time.Hour)

	out := ItemDemandOut{ItemID: in.ItemID, Houses: make([]HouseDemand, len(houses)), Note: demandNote}
	errs := make([]error, len(houses)+1)
	done := make(chan int, len(houses)+1)
	go func() {
		defer func() { done <- 0 }()
		it, err := f.G.item(ctx, in.ItemID, demandList)
		var ae *APIError
		switch {
		case errors.As(err, &ae) && ae.Code == 404:
		case err != nil:
			errs[0] = err
		default:
			out.Name = it.Item.Name
			out.Game = gameOut(it)
		}
	}()
	for i, h := range houses {
		go func() {
			defer func() { done <- 0 }()
			out.Houses[i], errs[i+1] = f.houseDemand(ctx, h, names[h], in.ItemID, from, to)
		}()
	}
	for range len(houses) + 1 {
		<-done
	}
	if err := errors.Join(errs...); err != nil {
		return ItemDemandOut{}, err
	}
	if out.Name == "" {
		if d, err := f.A.Item(ctx, query.ItemIn{ItemID: in.ItemID}); err == nil && d.Current != nil {
			out.Name = d.Current.Name
		}
	}
	return out, nil
}

func gameOut(it *gdItem) *GameOut {
	recipe := func(r gdRecipe) RecipeRef { return RecipeRef{r.ID, r.Name, r.Profession} }
	quest := func(q gdQuest) QuestRef { return QuestRef{q.ID, q.Name, q.Level} }
	g := &GameOut{Version: it.Version}
	g.Uses.Recipes = listOf(it.Uses.Reagent, func(u gdUse) RecipeUse {
		return RecipeUse{recipe(u.Recipe), u.Quantity, u.Recipe.CraftedItem}
	})
	g.Uses.Quests = listOf(it.Uses.QuestObjective, quest)
	g.Sources.Drops = listOf(it.Sources.Drops, func(d gdDrop) DropRef {
		return DropRef{d.Source.Kind, d.Source.ID, d.Source.Name, zoneName(d.Source.Zones), d.Chance}
	})
	g.Sources.Vendors = listOf(it.Sources.Vendors, func(v gdVendor) VendorOut {
		o := VendorOut{VendorRef: VendorRef{v.NPC.ID, v.NPC.Name, zoneName(v.Zones)}}
		if v.Recorded != nil {
			o.Price, o.Stack = v.Recorded.Price, v.Recorded.Stack
		}
		return o
	})
	g.Sources.QuestRewards = listOf(it.Sources.QuestRewards, func(r gdReward) RewardRef {
		return RewardRef{quest(r.Quest), r.Choice}
	})
	g.Sources.CraftedBy = listOf(it.Sources.CraftedBy, recipe)
	for _, t := range it.Teaches {
		tr := TeachRef{SpellID: t.SpellID, Profession: t.Profession, MinRank: t.MinRank, Recipes: []RecipeRef{}}
		for _, r := range t.Recipes {
			tr.Recipes = append(tr.Recipes, recipe(r))
		}
		g.Teaches = append(g.Teaches, tr)
	}
	return g
}

// houseDemand reads one house: the item's latest listings, the house's
// snapshots in the window, and the item's listings in each of them
// (item_listings, paged by time up to demandPages pages of demandRows).
func (f *Front) houseDemand(ctx context.Context, house int, name string, item int32, from, to time.Time) (HouseDemand, error) {
	hd := HouseDemand{House: house, Name: name, Window: WindowOut{From: from, To: to, CoveredTo: to}}
	p, ss, err := f.price(ctx, house, item)
	if err != nil {
		return hd, err
	}
	hd.Now = NowOut{Snapshots: ss, Price: p}
	if hd.Now.Snapshots == nil {
		hd.Now.Snapshots = []SnapshotRef{}
	}

	rfc := func(t time.Time) string { return t.Format(time.RFC3339) }
	snaps, err := f.A.Snapshots(ctx, query.SnapshotsIn{House: house, From: rfc(from), To: rfc(to)})
	if err != nil {
		return hd, err
	}
	var listed []query.ItemSnapshot
	pageFrom := from
	for page := 0; ; page++ {
		il, err := f.A.ItemListings(ctx, query.ItemListingsIn{ItemID: item, Houses: []int{house},
			From: rfc(pageFrom), To: rfc(to), MaxRows: demandRows})
		if err != nil {
			return hd, err
		}
		if !il.Truncated {
			listed = append(listed, il.Snapshots...)
			break
		}
		// The last snapshot is cut short: keep the ones before it, and read
		// from it again.
		n := len(il.Snapshots)
		last := il.Snapshots[n-1].Time
		listed = append(listed, il.Snapshots[:n-1]...)
		if n == 1 || page+1 == demandPages {
			hd.Window.Truncated = true
			hd.Window.CoveredTo = last.Add(-time.Second)
			break
		}
		pageFrom = last
	}

	// The item's kind: where it is listed.
	for _, s := range listed {
		hd.Kind = s.Kind
	}
	if hd.Kind == "" && len(ss) > 0 {
		hd.Kind = ss[0].Kind
	}
	if hd.Kind == "" {
		return hd, nil
	}
	byTime := map[int64]query.ItemSnapshot{} // by Unix time
	for _, s := range listed {
		if s.Kind == hd.Kind {
			byTime[s.Time.Unix()] = s
		}
	}
	var seq []time.Time
	for _, s := range snaps.Snapshots {
		if s.Kind == hd.Kind && !s.Time.After(hd.Window.CoveredTo) {
			seq = append(seq, s.Time)
		}
	}
	w := &hd.Window
	w.Snapshots = len(seq)
	if len(seq) > 0 {
		w.CoveredTo = seq[len(seq)-1]
	}
	var unitSum int64
	for i, t := range seq {
		cur := byTime[t.Unix()]
		unitSum += cur.Units
		if i == 0 {
			continue
		}
		prev := map[int64]query.ListingOut{}
		for _, l := range byTime[seq[i-1].Unix()].Listings {
			prev[l.AuctionID] = l
		}
		now := map[int64]int32{}
		for _, l := range cur.Listings {
			now[l.AuctionID] = l.Quantity
			if _, ok := prev[l.AuctionID]; !ok {
				w.NewListings++
				w.UnitsListed += int64(l.Quantity)
			}
		}
		for id, l := range prev {
			q, ok := now[id]
			switch {
			case !ok:
				w.ListingsGone++
				w.UnitsGone += int64(l.Quantity)
				if l.TimeLeft != "SHORT" {
					w.UnitsGoneNotShort += int64(l.Quantity)
				}
			case q < l.Quantity:
				w.UnitsGone += int64(l.Quantity - q)
				w.UnitsGoneNotShort += int64(l.Quantity - q)
			}
		}
	}
	if len(seq) > 0 {
		w.AvgUnits = unitSum / int64(len(seq))
	}
	return hd, nil
}
