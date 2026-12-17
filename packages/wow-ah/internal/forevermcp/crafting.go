package forevermcp

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"homelab/wow-ah/internal/query"
)

// AH cuts on a sale, in percent (docs/wow-forever-auction-house.md, "Fees"):
// 15% on a Blackwater house, 5% on a faction house.
const (
	cutFaction    = 5
	cutBlackwater = 15
)

// cutPct is a house's cut, by its name in the collector's status.
func cutPct(name string) int {
	if strings.Contains(strings.ToLower(name), "blackwater") {
		return cutBlackwater
	}
	return cutFaction
}

type CraftingCostIn struct {
	RecipeID int32 `json:"recipe_id,omitempty" jsonschema:"a Battle.net recipe id (game_item lists them under crafted_by and reagent_in); give this or item_id"`
	ItemID   int32 `json:"item_id,omitempty" jsonschema:"the crafted item, instead of recipe_id; its first recipe is used and any others are listed"`
	House    int   `json:"house" jsonschema:"the auction house to price on, e.g. 116 or 110"`
}

// Price is the lowest unit price of an item on a house in its latest
// snapshot, and the depth there.
type Price struct {
	LowestUnitPrice     *int64 `json:"lowest_unit_price" jsonschema:"copper; null: no listing with a buyout"`
	LowestUnitPriceText string `json:"lowest_unit_price_text,omitempty"`
	Listings            int    `json:"listings"`
	Units               int64  `json:"units"`
}

type VendorRef struct {
	NPCID int32  `json:"npc_id"`
	Name  string `json:"name,omitempty"`
	Zone  string `json:"zone,omitempty"`
}

type ReagentCost struct {
	ItemID   int32  `json:"item_id"`
	Name     string `json:"name,omitempty"`
	Quantity int32  `json:"quantity"`
	Price
	LineCost     *int64 `json:"line_cost" jsonschema:"quantity x lowest_unit_price; null when there is no price"`
	LineCostText string `json:"line_cost_text,omitempty"`
	// Vendor-sold reagents only.
	VendorPrice       *int64      `json:"vendor_price,omitempty" jsonschema:"copper per purchase"`
	VendorPriceText   string      `json:"vendor_price_text,omitempty"`
	VendorPriceSource string      `json:"vendor_price_source,omitempty" jsonschema:"recorded: seen in game by forever-db's recorders; battle.net: the item's purchase_price, before reputation discounts"`
	Vendors           int         `json:"vendors,omitempty" jsonschema:"NPCs that sell it"`
	SomeVendors       []VendorRef `json:"some_vendors,omitempty"`
}

type RecipeRef struct {
	ID         int32  `json:"id"`
	Name       string `json:"name"`
	Profession string `json:"profession,omitempty"`
}

type CraftedOut struct {
	ItemID   int32  `json:"item_id"`
	Name     string `json:"name,omitempty"`
	Quantity int32  `json:"quantity" jsonschema:"made per craft"`
	Price
	SaleValue     *int64 `json:"sale_value" jsonschema:"quantity x lowest_unit_price"`
	SaleValueText string `json:"sale_value_text,omitempty"`
	AfterCut      *int64 `json:"after_cut" jsonschema:"sale_value less the house's cut"`
	AfterCutText  string `json:"after_cut_text,omitempty"`
}

type SnapshotRef struct {
	Kind string    `json:"kind"`
	Time time.Time `json:"snapshot_time"`
	Age  string    `json:"age"`
}

type CraftingCostOut struct {
	House          int           `json:"house"`
	HouseName      string        `json:"house_name,omitempty"`
	CutPct         int           `json:"ah_cut_pct" jsonschema:"the house's cut on a sale: 15 on Blackwater, 5 on a faction house"`
	Recipe         RecipeRef     `json:"recipe"`
	OtherRecipes   []RecipeRef   `json:"other_recipes,omitempty" jsonschema:"other recipes making the same item (item_id given)"`
	Reagents       []ReagentCost `json:"reagents"`
	TotalCost      *int64        `json:"total_cost" jsonschema:"the sum of line_cost; null when a reagent has no price"`
	TotalCostText  string        `json:"total_cost_text,omitempty"`
	PricedCost     int64         `json:"priced_cost" jsonschema:"the sum of the line costs that have a price"`
	PricedCostText string        `json:"priced_cost_text"`
	CheapestCost   *int64        `json:"cheapest_cost,omitempty" jsonschema:"each reagent at the lower of its AH and vendor price; null when one has neither"`
	CheapestText   string        `json:"cheapest_cost_text,omitempty"`
	Crafted        *CraftedOut   `json:"crafted,omitempty" jsonschema:"absent for a recipe with no crafted item (an enchant)"`
	Margin         *int64        `json:"margin" jsonschema:"after_cut - total_cost; null when a price is missing"`
	MarginText     string        `json:"margin_text,omitempty"`
	Missing        []string      `json:"missing_prices" jsonschema:"items with no listing (with a buyout) on the house now"`
	Snapshots      []SnapshotRef `json:"snapshots" jsonschema:"the snapshots the prices come from"`
	Note           string        `json:"note"`
}

func money(v *int64) string {
	if v == nil {
		return ""
	}
	return query.Money(*v)
}

func ptr[T any](v T) *T { return &v }

// Front holds the two API clients and the clock.
type Front struct {
	A *Auctions
	G *GameData
	// Corpus, if set, answers search_corpus (corpus.go).
	Corpus *Corpus
	Now    func() time.Time
}

func (f *Front) now() time.Time {
	if f.Now != nil {
		return f.Now().UTC()
	}
	return time.Now().UTC()
}

// houseNames is every house the collector polls, by id, with its name.
func (f *Front) houseNames(ctx context.Context) (map[int]string, error) {
	st, err := f.A.Status(ctx)
	if err != nil {
		return nil, err
	}
	names := map[int]string{}
	for _, h := range st.Houses {
		names[h.ID] = h.Name
	}
	return names, nil
}

func checkHouse(names map[int]string, h int) error {
	if _, ok := names[h]; !ok {
		return &APIError{Code: 404, Msg: fmt.Sprintf("house %d is not an auction house the collector polls; status lists them", h)}
	}
	return nil
}

// price is item's lowest unit price on house now, and the snapshots it
// came from.
func (f *Front) price(ctx context.Context, house int, item int32) (Price, []SnapshotRef, error) {
	ls, err := f.A.Listings(ctx, query.ListingsIn{House: house, ItemID: item, Limit: 1})
	if err != nil {
		return Price{}, nil, err
	}
	var p Price
	var snaps []SnapshotRef
	for _, s := range ls.Snapshots {
		snaps = append(snaps, SnapshotRef{s.Kind, s.Time, s.Age})
		p.Listings += s.Total
		p.Units += s.Units
		if len(s.Listings) > 0 && s.Listings[0].UnitPrice != nil {
			if u := *s.Listings[0].UnitPrice; p.LowestUnitPrice == nil || u < *p.LowestUnitPrice {
				p.LowestUnitPrice = ptr(u)
			}
		}
	}
	p.LowestUnitPriceText = money(p.LowestUnitPrice)
	return p, snaps, nil
}

// someVendors is how many vendors a reagent names; vendorLimit how many it
// reads for a recorded price (the game data API's maximum).
const (
	someVendors = 3
	vendorLimit = 500
)

// vendor fills in r's vendor price, when the game data has vendors for it:
// the cheapest price recorded in game, else Battle.net's purchase_price.
func (f *Front) vendor(ctx context.Context, r *ReagentCost) error {
	it, err := f.G.item(ctx, r.ItemID, vendorLimit)
	if err != nil {
		var ae *APIError
		if errors.As(err, &ae) && ae.Code == 404 {
			return nil // not in forever-db
		}
		return err
	}
	if r.Name == "" {
		r.Name = it.Item.Name
	}
	vs := it.Sources.Vendors
	if vs.Total == 0 {
		return nil
	}
	r.Vendors = vs.Total
	for _, v := range vs.Items {
		if len(r.SomeVendors) < someVendors {
			r.SomeVendors = append(r.SomeVendors, VendorRef{v.NPC.ID, v.NPC.Name, zoneName(v.Zones)})
		}
		if v.Recorded != nil && v.Recorded.Price != nil && (r.VendorPrice == nil || *v.Recorded.Price < *r.VendorPrice) {
			r.VendorPrice, r.VendorPriceSource = ptr(*v.Recorded.Price), "recorded"
		}
	}
	if r.VendorPrice == nil {
		d, err := f.A.Item(ctx, query.ItemIn{ItemID: r.ItemID})
		var ae *APIError
		switch {
		case errors.As(err, &ae) && ae.Code == 404:
		case err != nil:
			return err
		case d.Current != nil && d.Current.PurchasePrice > 0:
			r.VendorPrice, r.VendorPriceSource = ptr(d.Current.PurchasePrice), "battle.net"
		}
	}
	r.VendorPriceText = money(r.VendorPrice)
	return nil
}

// resolve finds the recipe: by id, or the first recipe making item.
func (f *Front) resolve(ctx context.Context, in CraftingCostIn) (gdRecipe, []RecipeRef, error) {
	switch {
	case (in.RecipeID == 0) == (in.ItemID == 0):
		return gdRecipe{}, nil, &APIError{Code: 400, Msg: "give recipe_id or item_id, not both"}
	case in.RecipeID != 0:
		d, err := f.G.recipe(ctx, in.RecipeID)
		if err != nil {
			return gdRecipe{}, nil, err
		}
		return d.Recipe, nil, nil
	}
	it, err := f.G.item(ctx, in.ItemID, 50)
	if err != nil {
		return gdRecipe{}, nil, err
	}
	cb := it.Sources.CraftedBy.Items
	if len(cb) == 0 {
		return gdRecipe{}, nil, &APIError{Code: 404, Msg: fmt.Sprintf("no recipe makes item %d (%s)", in.ItemID, it.Item.Name)}
	}
	var others []RecipeRef
	for _, r := range cb[1:] {
		others = append(others, RecipeRef{r.ID, r.Name, r.Profession})
	}
	return cb[0], others, nil
}

// CraftingCost prices a recipe's reagents and its crafted item on one house.
func (f *Front) CraftingCost(ctx context.Context, in CraftingCostIn) (CraftingCostOut, error) {
	names, err := f.houseNames(ctx)
	if err != nil {
		return CraftingCostOut{}, err
	}
	if err := checkHouse(names, in.House); err != nil {
		return CraftingCostOut{}, err
	}
	rec, others, err := f.resolve(ctx, in)
	if err != nil {
		return CraftingCostOut{}, err
	}
	out := CraftingCostOut{House: in.House, HouseName: names[in.House], CutPct: cutPct(names[in.House]),
		Recipe: RecipeRef{rec.ID, rec.Name, rec.Profession}, OtherRecipes: others, Missing: []string{},
		Reagents: make([]ReagentCost, len(rec.Reagents)), Snapshots: []SnapshotRef{},
		Note: "Prices are the lowest unit buyout in the house's latest snapshot; buying a quantity can cost more " +
			"when the cheapest listing is small (see units and listings). Vendor prices are per purchase, which is " +
			"one item for most reagents."}

	// Each reagent's price and vendor, at once.
	snaps := map[SnapshotRef]bool{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	errs := make([]error, len(rec.Reagents)+1)
	for i, re := range rec.Reagents {
		out.Reagents[i] = ReagentCost{ItemID: re.Item.ID, Name: re.Item.Name, Quantity: re.Quantity}
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := &out.Reagents[i]
			p, ss, err := f.price(ctx, in.House, r.ItemID)
			if err != nil {
				errs[i] = err
				return
			}
			r.Price = p
			mu.Lock()
			for _, s := range ss {
				snaps[s] = true
			}
			mu.Unlock()
			errs[i] = f.vendor(ctx, r)
		}()
	}
	var crafted *CraftedOut
	if rec.CraftedItem != nil {
		crafted = &CraftedOut{ItemID: rec.CraftedItem.ID, Name: rec.CraftedItem.Name, Quantity: 1}
		if rec.CraftedQuantity != nil && *rec.CraftedQuantity > 0 {
			crafted.Quantity = *rec.CraftedQuantity
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, ss, err := f.price(ctx, in.House, crafted.ItemID)
			if err != nil {
				errs[len(errs)-1] = err
				return
			}
			crafted.Price = p
			mu.Lock()
			for _, s := range ss {
				snaps[s] = true
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return CraftingCostOut{}, err
	}

	var total, cheapest int64
	complete, cheapOK := true, true
	for i := range out.Reagents {
		r := &out.Reagents[i]
		q := int64(r.Quantity)
		best := int64(-1)
		if r.LowestUnitPrice != nil {
			r.LineCost = ptr(q * *r.LowestUnitPrice)
			r.LineCostText = money(r.LineCost)
			total += *r.LineCost
			best = *r.LineCost
		} else {
			complete = false
			out.Missing = append(out.Missing, fmt.Sprintf("%s (%d)", r.Name, r.ItemID))
		}
		if r.VendorPrice != nil && (best < 0 || q**r.VendorPrice < best) {
			best = q * *r.VendorPrice
		}
		if best < 0 {
			cheapOK = false
		} else {
			cheapest += best
		}
	}
	out.PricedCost, out.PricedCostText = total, query.Money(total)
	if complete {
		out.TotalCost, out.TotalCostText = ptr(total), query.Money(total)
	}
	if cheapOK {
		out.CheapestCost, out.CheapestText = ptr(cheapest), query.Money(cheapest)
	}
	if crafted != nil {
		if crafted.LowestUnitPrice != nil {
			v := int64(crafted.Quantity) * *crafted.LowestUnitPrice
			crafted.SaleValue, crafted.SaleValueText = ptr(v), query.Money(v)
			net := v - v*int64(out.CutPct)/100
			crafted.AfterCut, crafted.AfterCutText = ptr(net), query.Money(net)
			if complete {
				out.Margin = ptr(net - total)
				out.MarginText = query.Money(*out.Margin)
			}
		} else {
			out.Missing = append(out.Missing, fmt.Sprintf("%s (%d), the crafted item", crafted.Name, crafted.ItemID))
		}
		out.Crafted = crafted
	}
	for s := range snaps {
		out.Snapshots = append(out.Snapshots, s)
	}
	sortSnaps(out.Snapshots)
	return out, nil
}

func sortSnaps(s []SnapshotRef) {
	slices.SortFunc(s, func(a, b SnapshotRef) int {
		if c := strings.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		return a.Time.Compare(b.Time)
	})
}
