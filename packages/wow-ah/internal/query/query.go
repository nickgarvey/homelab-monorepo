// Package query is the logic behind the auction HTTP API (internal/httpapi):
// the six queries over what the collector saved (internal/reader), with
// their argument checks, defaults and caps, and the shape of their results.
// Data only, no analysis. The API marshals these result types and the WoW
// Forever front end (internal/forevermcp) decodes its bodies into them, so
// the auction MCP tools (internal/mcpserver) give the same JSON whether they
// call the API or this package directly.
//
// Errors caused by the arguments match reader.ErrInvalid or
// reader.ErrNotFound (errors.Is); others are the store's.
package query

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"homelab/wow-ah/internal/collector"
	"homelab/wow-ah/internal/items"
	"homelab/wow-ah/internal/reader"
	"homelab/wow-ah/internal/snapshot"
)

// Limits on the arguments: the defaults and caps of limit and max_rows, and
// the longest item_listings range. Snapshot ranges are limited by the reader
// (62 days).
const (
	SearchLimit       = 20
	SearchLimitMax    = 100
	ListingsLimit     = 100
	ListingsLimitMax  = 1000
	ItemRowsLimit     = 2000
	ItemRowsLimitMax  = 10000
	ItemListingsRange = 14 * 24 * time.Hour
)

// Money formats copper as "1g 2s 3c".
func Money(c int64) string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	g, s, cc := c/10000, c/100%100, c%100
	var parts []string
	if g > 0 {
		parts = append(parts, fmt.Sprintf("%dg", g))
	}
	if g > 0 || s > 0 {
		parts = append(parts, fmt.Sprintf("%ds", s))
	}
	parts = append(parts, fmt.Sprintf("%dc", cc))
	return sign + strings.Join(parts, " ")
}

func ago(now, t time.Time) string {
	d := now.Sub(t)
	switch {
	case d < 0:
		return "in the future"
	case d < 2*time.Minute:
		return "just now"
	case d < 2*time.Hour:
		return fmt.Sprintf("%d minutes ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d hours ago", int(d.Hours()))
	}
	return fmt.Sprintf("%d days ago", int(d.Hours()/24))
}

// Service runs the queries against R. Now is the clock for ages and default
// ranges (default time.Now).
type Service struct {
	R   *reader.Reader
	Now func() time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// --- status

type HouseOut struct {
	ID                      int        `json:"id"`
	Name                    string     `json:"name"`
	AuctionsLastModified    *time.Time `json:"auctions_last_modified,omitempty"`
	AuctionsAge             string     `json:"auctions_age,omitempty"`
	CommoditiesLastModified *time.Time `json:"commodities_last_modified,omitempty"`
	CommoditiesAge          string     `json:"commodities_age,omitempty"`
}

type StatusOut struct {
	Updated          time.Time             `json:"updated"`
	UpdatedAge       string                `json:"updated_age"`
	OK               bool                  `json:"ok" jsonschema:"whether the collector's last cycle finished without error"`
	Error            string                `json:"error,omitempty"`
	Stale            []string              `json:"stale" jsonschema:"house/kind pairs with no new snapshot for over 2 hours"`
	RequestsLastHour *int64                `json:"requests_last_hour,omitempty" jsonschema:"Battle.net requests in the shared budget over the last hour (limit 18000)"`
	BucketBytes      int64                 `json:"bucket_bytes"`
	Items            collector.ItemsStatus `json:"items"`
	Houses           []HouseOut            `json:"houses"`
}

// Status is the collector's health and every house's freshness.
func (s *Service) Status(ctx context.Context) (StatusOut, error) {
	st, err := s.R.Status(ctx)
	if err != nil {
		return StatusOut{}, err
	}
	now := s.now()
	out := StatusOut{Updated: st.Updated, UpdatedAge: ago(now, st.Updated), OK: st.OK, Error: st.Error,
		Stale: st.Stale, RequestsLastHour: st.RequestsLastHour, BucketBytes: st.BucketBytes, Items: st.Items}
	for _, h := range st.Houses {
		ho := HouseOut{ID: h.ID, Name: h.Name, AuctionsLastModified: h.Auctions, CommoditiesLastModified: h.Commodities}
		if h.Auctions != nil {
			ho.AuctionsAge = ago(now, *h.Auctions)
		}
		if h.Commodities != nil {
			ho.CommoditiesAge = ago(now, *h.Commodities)
		}
		out.Houses = append(out.Houses, ho)
	}
	return out, nil
}

// Houses is the id of every house the collector polls, from its status.
func (s *Service) Houses(ctx context.Context) ([]int, error) {
	st, err := s.R.Status(ctx)
	if err != nil {
		return nil, err
	}
	var ids []int
	for _, h := range st.Houses {
		ids = append(ids, h.ID)
	}
	return ids, nil
}

// --- items

type ItemOut struct {
	ItemID        int32     `json:"item_id"`
	Name          string    `json:"name"`
	Quality       string    `json:"quality,omitempty"`
	Level         int32     `json:"level,omitempty"`
	RequiredLevel int32     `json:"required_level,omitempty"`
	ItemClass     string    `json:"item_class,omitempty"`
	ItemSubclass  string    `json:"item_subclass,omitempty"`
	SellPrice     int64     `json:"sell_price" jsonschema:"what a vendor pays, copper"`
	SellPriceText string    `json:"sell_price_text"`
	PurchasePrice int64     `json:"purchase_price,omitempty"`
	IsStackable   bool      `json:"is_stackable"`
	MaxCount      int32     `json:"max_count,omitempty"`
	Effects       []string  `json:"effects,omitempty" jsonschema:"the tooltip text of the item's spells: what it does on use or gives when equipped"`
	Namespace     string    `json:"data_version" jsonschema:"Blizzard's static data namespace this version came from"`
	LastModified  time.Time `json:"last_modified"`
}

func itemOut(r items.Record) ItemOut {
	return ItemOut{ItemID: r.ItemID, Name: r.Name, Quality: r.Quality, Level: r.Level, RequiredLevel: r.RequiredLevel,
		ItemClass: r.ItemClass, ItemSubclass: r.ItemSubclass, SellPrice: r.SellPrice, SellPriceText: Money(r.SellPrice),
		PurchasePrice: r.PurchasePrice, IsStackable: r.IsStackable, MaxCount: r.MaxCount, Effects: r.Effects(), Namespace: r.Namespace,
		LastModified: r.LastModified}
}

type SearchIn struct {
	Query string `json:"query" jsonschema:"part of an item name, case-insensitive"`
	Limit int    `json:"limit,omitempty" jsonschema:"at most this many (default 20, max 100)"`
}

type SearchOut struct {
	Items []ItemOut `json:"items"`
	Note  string    `json:"note"`
}

// SearchItems is the items whose name contains in.Query, prefix matches
// first, then shorter names.
func (s *Service) SearchItems(ctx context.Context, in SearchIn) (SearchOut, error) {
	q := strings.ToLower(strings.TrimSpace(in.Query))
	if q == "" {
		return SearchOut{}, reader.Invalid("query is empty")
	}
	limit := clamp(in.Limit, SearchLimit, SearchLimitMax)
	all, err := s.R.Items(ctx)
	if err != nil {
		return SearchOut{}, err
	}
	var hits []items.Record
	for _, r := range all {
		if strings.Contains(strings.ToLower(r.Name), q) {
			hits = append(hits, r)
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		a, b := strings.ToLower(hits[i].Name), strings.ToLower(hits[j].Name)
		pa, pb := strings.HasPrefix(a, q), strings.HasPrefix(b, q)
		if pa != pb {
			return pa
		}
		if len(a) != len(b) {
			return len(a) < len(b)
		}
		return a < b
	})
	out := SearchOut{Note: "Only items seen in a stored snapshot whose details Blizzard's API returned are searchable; some old item ids have none."}
	for _, r := range hits[:min(limit, len(hits))] {
		out.Items = append(out.Items, itemOut(r))
	}
	return out, nil
}

type ItemIn struct {
	ItemID int32 `json:"item_id"`
}

type ItemDetailOut struct {
	Current  *ItemOut  `json:"current"`
	Versions []ItemOut `json:"versions" jsonschema:"every stored version, oldest first"`
}

// Item is one item's stored details, current and every version.
func (s *Service) Item(ctx context.Context, in ItemIn) (ItemDetailOut, error) {
	vs, err := s.R.ItemVersions(ctx, in.ItemID)
	if err != nil {
		return ItemDetailOut{}, err
	}
	if len(vs) == 0 {
		return ItemDetailOut{}, reader.NotFound("no details stored for item %d", in.ItemID)
	}
	var out ItemDetailOut
	for _, v := range vs {
		out.Versions = append(out.Versions, itemOut(v))
	}
	cur := out.Versions[len(out.Versions)-1]
	out.Current = &cur
	return out, nil
}

// --- snapshots

type SnapshotsIn struct {
	House int    `json:"house"`
	Kind  string `json:"kind,omitempty" jsonschema:"auctions or commodities; default both"`
	From  string `json:"from,omitempty" jsonschema:"RFC 3339 start; default 24 hours before to"`
	To    string `json:"to,omitempty" jsonschema:"RFC 3339 end; default now"`
}

type SnapshotOut struct {
	Time time.Time `json:"time"`
	Age  string    `json:"age"`
	Kind string    `json:"kind"`
}

type SnapshotsOut struct {
	House     int           `json:"house"`
	From      time.Time     `json:"from"`
	To        time.Time     `json:"to"`
	Snapshots []SnapshotOut `json:"snapshots"`
}

func (s *Service) window(from, to string, def time.Duration) (time.Time, time.Time, error) {
	end := s.now()
	if to != "" {
		t, err := time.Parse(time.RFC3339, to)
		if err != nil {
			return time.Time{}, time.Time{}, reader.Invalid("to: %v", err)
		}
		end = t.UTC()
	}
	start := end.Add(-def)
	if from != "" {
		t, err := time.Parse(time.RFC3339, from)
		if err != nil {
			return time.Time{}, time.Time{}, reader.Invalid("from: %v", err)
		}
		start = t.UTC()
	}
	return start, end, nil
}

func checkKind(k string) error {
	if k != "" && k != snapshot.Auctions && k != snapshot.Commodities {
		return reader.Invalid("kind must be auctions or commodities, not %q", k)
	}
	return nil
}

// Snapshots is the stored snapshots of one house in a range, oldest first.
func (s *Service) Snapshots(ctx context.Context, in SnapshotsIn) (SnapshotsOut, error) {
	if err := checkKind(in.Kind); err != nil {
		return SnapshotsOut{}, err
	}
	from, to, err := s.window(in.From, in.To, 24*time.Hour)
	if err != nil {
		return SnapshotsOut{}, err
	}
	snaps, err := s.R.Snapshots(ctx, in.House, in.Kind, from, to)
	if err != nil {
		return SnapshotsOut{}, err
	}
	out := SnapshotsOut{House: in.House, From: from, To: to, Snapshots: []SnapshotOut{}}
	now := s.now()
	for _, sn := range snaps {
		out.Snapshots = append(out.Snapshots, SnapshotOut{Time: sn.Time, Age: ago(now, sn.Time), Kind: sn.Kind})
	}
	return out, nil
}

// --- listings

type ListingOut struct {
	AuctionID     int64  `json:"auction_id"`
	ItemID        int32  `json:"item_id"`
	Name          string `json:"name,omitempty"`
	Quantity      int32  `json:"quantity"`
	UnitPrice     *int64 `json:"unit_price,omitempty"`
	UnitPriceText string `json:"unit_price_text,omitempty"`
	Buyout        *int64 `json:"buyout,omitempty" jsonschema:"auctions: for the whole stack"`
	BuyoutText    string `json:"buyout_text,omitempty"`
	Bid           *int64 `json:"bid,omitempty" jsonschema:"auctions: for the whole stack"`
	TimeLeft      string `json:"time_left"`
}

func price(v int64) *int64 {
	if v < 0 {
		return nil
	}
	return &v
}

func listingOut(l reader.Row, names map[int32]items.Record) ListingOut {
	o := ListingOut{AuctionID: l.AuctionID, ItemID: l.ItemID, Name: names[l.ItemID].Name, Quantity: l.Quantity,
		UnitPrice: price(l.UnitPrice), Buyout: price(l.Buyout), Bid: price(l.Bid), TimeLeft: l.TimeLeft.String()}
	if l.UnitPrice >= 0 {
		o.UnitPriceText = Money(l.UnitPrice)
	}
	if l.Buyout >= 0 {
		o.BuyoutText = Money(l.Buyout)
	}
	return o
}

// byPrice orders listings cheapest unit price first, no-buyout last.
func byPrice(ls []reader.Row) {
	sort.SliceStable(ls, func(i, j int) bool {
		a, b := ls[i].UnitPrice, ls[j].UnitPrice
		switch {
		case a < 0:
			return false
		case b < 0:
			return true
		}
		return a < b
	})
}

type ListingsIn struct {
	House  int    `json:"house"`
	Kind   string `json:"kind,omitempty" jsonschema:"auctions or commodities; default both"`
	ItemID int32  `json:"item_id,omitempty" jsonschema:"only this item; default every item"`
	At     string `json:"at,omitempty" jsonschema:"RFC 3339: the newest snapshot at or before this time; default the latest"`
	Limit  int    `json:"limit,omitempty" jsonschema:"at most this many listings per kind, cheapest first (default 100, max 1000)"`
}

type SnapshotListings struct {
	Kind      string       `json:"kind"`
	Time      time.Time    `json:"snapshot_time"`
	Age       string       `json:"age"`
	Total     int          `json:"total" jsonschema:"listings matching, before the limit"`
	Units     int64        `json:"units" jsonschema:"units in the matching listings"`
	Listings  []ListingOut `json:"listings"`
	Truncated bool         `json:"truncated"`
}

type ListingsOut struct {
	House     int                `json:"house"`
	Snapshots []SnapshotListings `json:"snapshots"`
}

func (s *Service) pick(ctx context.Context, house int, kind string, at time.Time) (*reader.Snapshot, error) {
	if at.IsZero() {
		return s.R.Latest(ctx, house, kind)
	}
	snaps, err := s.R.Snapshots(ctx, house, kind, at.Add(-7*24*time.Hour), at)
	if err != nil {
		return nil, err
	}
	if len(snaps) == 0 {
		return nil, reader.NotFound("no %s snapshot of house %d in the week before %s", kind, house, at.Format(time.RFC3339))
	}
	return &snaps[len(snaps)-1], nil
}

// Listings is the listings of one house's snapshot (the latest, or the
// newest at or before in.At), per kind, cheapest first.
func (s *Service) Listings(ctx context.Context, in ListingsIn) (ListingsOut, error) {
	if err := checkKind(in.Kind); err != nil {
		return ListingsOut{}, err
	}
	var at time.Time
	if in.At != "" {
		t, err := time.Parse(time.RFC3339, in.At)
		if err != nil {
			return ListingsOut{}, reader.Invalid("at: %v", err)
		}
		at = t.UTC()
	}
	limit := clamp(in.Limit, ListingsLimit, ListingsLimitMax)
	names, err := s.R.Items(ctx)
	if err != nil {
		return ListingsOut{}, err
	}
	kinds := snapshot.Kinds
	if in.Kind != "" {
		kinds = []string{in.Kind}
	}
	out := ListingsOut{House: in.House}
	now := s.now()
	for _, k := range kinds {
		sn, err := s.pick(ctx, in.House, k, at)
		if err != nil {
			return ListingsOut{}, err
		}
		rows, err := s.R.Listings(ctx, *sn)
		if err != nil {
			return ListingsOut{}, err
		}
		var match []reader.Row
		var units int64
		for _, l := range rows {
			if in.ItemID == 0 || l.ItemID == in.ItemID {
				match = append(match, l)
				units += int64(l.Quantity)
			}
		}
		if in.ItemID != 0 && len(match) == 0 && len(kinds) > 1 {
			continue // the item is the other kind
		}
		byPrice(match)
		sl := SnapshotListings{Kind: k, Time: sn.Time, Age: ago(now, sn.Time), Total: len(match), Units: units,
			Listings: []ListingOut{}, Truncated: len(match) > limit}
		for _, l := range match[:min(limit, len(match))] {
			sl.Listings = append(sl.Listings, listingOut(l, names))
		}
		out.Snapshots = append(out.Snapshots, sl)
	}
	return out, nil
}

type ItemListingsIn struct {
	ItemID  int32  `json:"item_id"`
	Houses  []int  `json:"houses,omitempty" jsonschema:"default every house"`
	From    string `json:"from,omitempty" jsonschema:"RFC 3339 start; default 24 hours before to"`
	To      string `json:"to,omitempty" jsonschema:"RFC 3339 end; default now"`
	MaxRows int    `json:"max_rows,omitempty" jsonschema:"stop after this many listings in total (default 2000, max 10000)"`
}

type ItemSnapshot struct {
	House    int          `json:"house"`
	Kind     string       `json:"kind"`
	Time     time.Time    `json:"snapshot_time"`
	Units    int64        `json:"units"`
	Listings []ListingOut `json:"listings" jsonschema:"cheapest first"`
}

type ItemListingsOut struct {
	ItemID    int32          `json:"item_id"`
	Name      string         `json:"name,omitempty"`
	From      time.Time      `json:"from"`
	To        time.Time      `json:"to"`
	Snapshots []ItemSnapshot `json:"snapshots" jsonschema:"every stored snapshot in the range that lists the item, by house then time"`
	Truncated bool           `json:"truncated"`
}

// ItemListings is one item's listings in every stored snapshot of a range,
// by house then time, up to in.MaxRows listings in total.
func (s *Service) ItemListings(ctx context.Context, in ItemListingsIn) (ItemListingsOut, error) {
	if in.ItemID == 0 {
		return ItemListingsOut{}, reader.Invalid("item_id is required")
	}
	from, to, err := s.window(in.From, in.To, 24*time.Hour)
	if err != nil {
		return ItemListingsOut{}, err
	}
	if to.Sub(from) > ItemListingsRange {
		return ItemListingsOut{}, reader.Invalid("the range is longer than 14 days; use DuckDB for bulk analysis")
	}
	maxRows := clamp(in.MaxRows, ItemRowsLimit, ItemRowsLimitMax)
	houses := slices.Clone(in.Houses)
	if len(houses) == 0 {
		if houses, err = s.Houses(ctx); err != nil {
			return ItemListingsOut{}, err
		}
	}
	slices.Sort(houses)
	names, err := s.R.Items(ctx)
	if err != nil {
		return ItemListingsOut{}, err
	}
	out := ItemListingsOut{ItemID: in.ItemID, Name: names[in.ItemID].Name, From: from, To: to, Snapshots: []ItemSnapshot{}}
	rowsOut := 0
	for _, h := range houses {
		snaps, err := s.R.Snapshots(ctx, h, "", from, to)
		if err != nil {
			return ItemListingsOut{}, err
		}
		for _, sn := range snaps {
			rows, err := s.R.Listings(ctx, sn)
			if err != nil {
				return ItemListingsOut{}, err
			}
			var match []reader.Row
			var units int64
			for _, l := range rows {
				if l.ItemID == in.ItemID {
					match = append(match, l)
					units += int64(l.Quantity)
				}
			}
			if len(match) == 0 {
				continue
			}
			byPrice(match)
			is := ItemSnapshot{House: h, Kind: sn.Kind, Time: sn.Time, Units: units}
			for _, l := range match {
				if rowsOut == maxRows {
					out.Truncated = true
					break
				}
				is.Listings = append(is.Listings, listingOut(l, names))
				rowsOut++
			}
			out.Snapshots = append(out.Snapshots, is)
			if out.Truncated {
				return out, nil
			}
		}
	}
	return out, nil
}

func clamp(v, def, max int) int {
	if v <= 0 {
		return def
	}
	if v > max {
		return max
	}
	return v
}
