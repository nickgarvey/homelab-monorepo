// Package mcpserver is the WoW auction MCP server: read-only tools over what
// the collector saved (internal/reader). Data only, no analysis: the tools
// return the collector's status, item details, the list of snapshots, and
// listings as stored (ait nix-kgIKT.6).
package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homelab/wow-ah/internal/collector"
	"homelab/wow-ah/internal/items"
	"homelab/wow-ah/internal/reader"
	"homelab/wow-ah/internal/snapshot"
)

const instructions = `World of Warcraft: Forever auction house data from the homelab's own collector:
every listing of every US auction house, saved about hourly as Blizzard publishes
it, and kept forever. Read-only, and data only: these tools return what was
stored, without estimates or analysis.

Houses are numbers; ` + "`status`" + ` lists them with names. The user's are 116 (Booty Bay,
"Blackwater Auction House", neutral) and 110 (their Alliance house).

Prices are copper (1g = 100s = 10000c); each comes with a formatted form.
"auctions" are items listed one by one (buyout and bid are for the whole
stack, unit_price is buyout / quantity); "commodities" are stackable goods
with a unit price. Every time is UTC with an age; say how old a snapshot is,
and call ` + "`status`" + ` when freshness matters (a house is stale after 2 hours
without a new snapshot).

For anything over many snapshots or houses, the data is also in Parquet for
DuckDB (k8s/manifests/mcp-wow-ah/README.md, "Bulk analysis").`

func boolPtr(b bool) *bool { return &b }

var readOnly = &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: boolPtr(false), IdempotentHint: true}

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

type Server struct {
	R   *reader.Reader
	Now func() time.Time
}

func (s *Server) now() time.Time {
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

type NoArgs struct{}

func (s *Server) status(ctx context.Context, _ *mcp.CallToolRequest, _ NoArgs) (*mcp.CallToolResult, StatusOut, error) {
	st, err := s.R.Status(ctx)
	if err != nil {
		return nil, StatusOut{}, err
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
	return nil, out, nil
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
	Namespace     string    `json:"data_version" jsonschema:"Blizzard's static data namespace this version came from"`
	LastModified  time.Time `json:"last_modified"`
}

func itemOut(r items.Record) ItemOut {
	return ItemOut{ItemID: r.ItemID, Name: r.Name, Quality: r.Quality, Level: r.Level, RequiredLevel: r.RequiredLevel,
		ItemClass: r.ItemClass, ItemSubclass: r.ItemSubclass, SellPrice: r.SellPrice, SellPriceText: Money(r.SellPrice),
		PurchasePrice: r.PurchasePrice, IsStackable: r.IsStackable, MaxCount: r.MaxCount, Namespace: r.Namespace,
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

func (s *Server) searchItems(ctx context.Context, _ *mcp.CallToolRequest, in SearchIn) (*mcp.CallToolResult, SearchOut, error) {
	q := strings.ToLower(strings.TrimSpace(in.Query))
	if q == "" {
		return nil, SearchOut{}, errors.New("query is empty")
	}
	limit := clamp(in.Limit, 20, 100)
	all, err := s.R.Items(ctx)
	if err != nil {
		return nil, SearchOut{}, err
	}
	var hits []items.Record
	for _, r := range all {
		if strings.Contains(strings.ToLower(r.Name), q) {
			hits = append(hits, r)
		}
	}
	// Prefix matches first, then shorter names.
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
	return nil, out, nil
}

type ItemIn struct {
	ItemID int32 `json:"item_id"`
}

type ItemDetailOut struct {
	Current  *ItemOut  `json:"current"`
	Versions []ItemOut `json:"versions" jsonschema:"every stored version, oldest first"`
}

func (s *Server) item(ctx context.Context, _ *mcp.CallToolRequest, in ItemIn) (*mcp.CallToolResult, ItemDetailOut, error) {
	vs, err := s.R.ItemVersions(ctx, in.ItemID)
	if err != nil {
		return nil, ItemDetailOut{}, err
	}
	if len(vs) == 0 {
		return nil, ItemDetailOut{}, fmt.Errorf("no details stored for item %d", in.ItemID)
	}
	var out ItemDetailOut
	for _, v := range vs {
		out.Versions = append(out.Versions, itemOut(v))
	}
	cur := out.Versions[len(out.Versions)-1]
	out.Current = &cur
	return nil, out, nil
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

func (s *Server) window(from, to string, def time.Duration) (time.Time, time.Time, error) {
	end := s.now()
	if to != "" {
		t, err := time.Parse(time.RFC3339, to)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("to: %w", err)
		}
		end = t.UTC()
	}
	start := end.Add(-def)
	if from != "" {
		t, err := time.Parse(time.RFC3339, from)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("from: %w", err)
		}
		start = t.UTC()
	}
	return start, end, nil
}

func checkKind(k string) error {
	if k != "" && k != snapshot.Auctions && k != snapshot.Commodities {
		return fmt.Errorf("kind must be auctions or commodities, not %q", k)
	}
	return nil
}

func (s *Server) snapshots(ctx context.Context, _ *mcp.CallToolRequest, in SnapshotsIn) (*mcp.CallToolResult, SnapshotsOut, error) {
	if err := checkKind(in.Kind); err != nil {
		return nil, SnapshotsOut{}, err
	}
	from, to, err := s.window(in.From, in.To, 24*time.Hour)
	if err != nil {
		return nil, SnapshotsOut{}, err
	}
	snaps, err := s.R.Snapshots(ctx, in.House, in.Kind, from, to)
	if err != nil {
		return nil, SnapshotsOut{}, err
	}
	out := SnapshotsOut{House: in.House, From: from, To: to, Snapshots: []SnapshotOut{}}
	now := s.now()
	for _, sn := range snaps {
		out.Snapshots = append(out.Snapshots, SnapshotOut{Time: sn.Time, Age: ago(now, sn.Time), Kind: sn.Kind})
	}
	return nil, out, nil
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

func (s *Server) pick(ctx context.Context, house int, kind string, at time.Time) (*reader.Snapshot, error) {
	if at.IsZero() {
		return s.R.Latest(ctx, house, kind)
	}
	snaps, err := s.R.Snapshots(ctx, house, kind, at.Add(-7*24*time.Hour), at)
	if err != nil {
		return nil, err
	}
	if len(snaps) == 0 {
		return nil, fmt.Errorf("no %s snapshot of house %d in the week before %s", kind, house, at.Format(time.RFC3339))
	}
	return &snaps[len(snaps)-1], nil
}

func (s *Server) listings(ctx context.Context, _ *mcp.CallToolRequest, in ListingsIn) (*mcp.CallToolResult, ListingsOut, error) {
	if err := checkKind(in.Kind); err != nil {
		return nil, ListingsOut{}, err
	}
	var at time.Time
	if in.At != "" {
		t, err := time.Parse(time.RFC3339, in.At)
		if err != nil {
			return nil, ListingsOut{}, fmt.Errorf("at: %w", err)
		}
		at = t.UTC()
	}
	limit := clamp(in.Limit, 100, 1000)
	names, err := s.R.Items(ctx)
	if err != nil {
		return nil, ListingsOut{}, err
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
			return nil, ListingsOut{}, err
		}
		rows, err := s.R.Listings(ctx, *sn)
		if err != nil {
			return nil, ListingsOut{}, err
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
	return nil, out, nil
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

func (s *Server) itemListings(ctx context.Context, _ *mcp.CallToolRequest, in ItemListingsIn) (*mcp.CallToolResult, ItemListingsOut, error) {
	if in.ItemID == 0 {
		return nil, ItemListingsOut{}, errors.New("item_id is required")
	}
	from, to, err := s.window(in.From, in.To, 24*time.Hour)
	if err != nil {
		return nil, ItemListingsOut{}, err
	}
	if to.Sub(from) > 14*24*time.Hour {
		return nil, ItemListingsOut{}, errors.New("the range is longer than 14 days; use DuckDB for bulk analysis")
	}
	maxRows := clamp(in.MaxRows, 2000, 10000)
	houses := in.Houses
	if len(houses) == 0 {
		st, err := s.R.Status(ctx)
		if err != nil {
			return nil, ItemListingsOut{}, err
		}
		for _, h := range st.Houses {
			houses = append(houses, h.ID)
		}
	}
	slices.Sort(houses)
	names, err := s.R.Items(ctx)
	if err != nil {
		return nil, ItemListingsOut{}, err
	}
	out := ItemListingsOut{ItemID: in.ItemID, Name: names[in.ItemID].Name, From: from, To: to, Snapshots: []ItemSnapshot{}}
	rowsOut := 0
	for _, h := range houses {
		snaps, err := s.R.Snapshots(ctx, h, "", from, to)
		if err != nil {
			return nil, ItemListingsOut{}, err
		}
		for _, sn := range snaps {
			rows, err := s.R.Listings(ctx, sn)
			if err != nil {
				return nil, ItemListingsOut{}, err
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
				return nil, out, nil
			}
		}
	}
	return nil, out, nil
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

// New builds the MCP server with its tools.
func New(s *Server) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "wow-ah", Title: "WoW Forever auction houses", Version: "0.1.0"},
		&mcp.ServerOptions{Instructions: instructions})
	mcp.AddTool(srv, &mcp.Tool{Name: "status", Annotations: readOnly, Description: "The collector's health and " +
		"freshness: when it last ran, any error, stale house/kind pairs, the shared request budget, the item backlog, " +
		"the bucket's size, and every house with the time of its newest auctions and commodities snapshots."}, s.status)
	mcp.AddTool(srv, &mcp.Tool{Name: "search_items", Annotations: readOnly, Description: "Items whose name contains " +
		"query: id, name, quality, level, class, vendor sell price."}, s.searchItems)
	mcp.AddTool(srv, &mcp.Tool{Name: "item", Annotations: readOnly, Description: "One item's stored details, current " +
		"and every earlier version (they change when Blizzard republishes the game data)."}, s.item)
	mcp.AddTool(srv, &mcp.Tool{Name: "snapshots", Annotations: readOnly, Description: "The stored snapshots of one " +
		"house between from and to (default the last 24 hours, at most 62 days), oldest first."}, s.snapshots)
	mcp.AddTool(srv, &mcp.Tool{Name: "listings", Annotations: readOnly, Description: "The listings of one house's " +
		"snapshot (the latest, or the newest at or before at), cheapest unit price first, optionally one item only, " +
		"with the total count and units before the limit."}, s.listings)
	mcp.AddTool(srv, &mcp.Tool{Name: "item_listings", Annotations: readOnly, Description: "One item's listings in " +
		"every stored snapshot between from and to (default the last 24 hours, at most 14 days), per house (default " +
		"every house), cheapest first, up to max_rows in total."}, s.itemListings)
	return srv
}

// Handler serves the MCP endpoint at mcpPath and /healthz, answering only
// requests whose Host is allowed ("host", "host:port" or "host:*").
func Handler(srv *mcp.Server, mcpPath string, allowedHosts []string) http.Handler {
	mux := http.NewServeMux()
	mux.Handle(mcpPath, mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" && !hostAllowed(r.Host, allowedHosts) {
			http.Error(w, "host not allowed", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func hostAllowed(host string, allowed []string) bool {
	h, port, err := net.SplitHostPort(host)
	if err != nil {
		h, port = host, ""
	}
	for _, a := range allowed {
		ah, ap, err := net.SplitHostPort(a)
		if err != nil {
			ah, ap = a, ""
		}
		if !strings.EqualFold(ah, h) {
			continue
		}
		if ap == "*" || ap == port {
			return true
		}
	}
	return false
}
