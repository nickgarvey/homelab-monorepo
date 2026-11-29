// Package mcpserver holds the WoW auction MCP tools and the HTTP handler of
// the WoW Forever MCP front end (internal/forevermcp). AddAuctionTools adds
// the six read-only auction tools (status, search_items, item, snapshots,
// listings, item_listings) to a server, answered by the front end's client of
// the auction HTTP API or, in tests, by internal/query directly; both return
// the same results. Data only, no analysis: the tools return the collector's
// status, item details, the list of snapshots, and listings as stored.
package mcpserver

import (
	"context"
	"net"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homelab/wow-ah/internal/query"
)

func boolPtr(b bool) *bool { return &b }

// ReadOnly annotates every tool: none changes anything.
var ReadOnly = &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: boolPtr(false), IdempotentHint: true}

// Tool adapts a query to an MCP tool handler: its result is the tool's
// structured output, and its error the tool's error.
func Tool[In, Out any](f func(context.Context, In) (Out, error)) mcp.ToolHandlerFor[In, Out] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		out, err := f(ctx, in)
		return nil, out, err
	}
}

type NoArgs struct{}

// Auctions is the six queries the auction tools call: the WoW Forever front
// end's client of the auction HTTP API (internal/forevermcp), or
// internal/query's Service, which returns the same results.
type Auctions interface {
	Status(context.Context) (query.StatusOut, error)
	SearchItems(context.Context, query.SearchIn) (query.SearchOut, error)
	Item(context.Context, query.ItemIn) (query.ItemDetailOut, error)
	Snapshots(context.Context, query.SnapshotsIn) (query.SnapshotsOut, error)
	Listings(context.Context, query.ListingsIn) (query.ListingsOut, error)
	ItemListings(context.Context, query.ItemListingsIn) (query.ItemListingsOut, error)
}

// AddAuctionTools adds the six auction tools, answered by q.
func AddAuctionTools(srv *mcp.Server, q Auctions) {
	mcp.AddTool(srv, &mcp.Tool{Name: "status", Annotations: ReadOnly, Description: "The collector's health and " +
		"freshness: when it last ran, any error, stale house/kind pairs, the shared request budget, the item backlog, " +
		"the bucket's size, and every house with the time of its newest auctions and commodities snapshots."},
		Tool(func(ctx context.Context, _ NoArgs) (query.StatusOut, error) { return q.Status(ctx) }))
	mcp.AddTool(srv, &mcp.Tool{Name: "search_items", Annotations: ReadOnly, Description: "Items whose name contains " +
		"query: id, name, quality, level, class, vendor sell price."}, Tool(q.SearchItems))
	mcp.AddTool(srv, &mcp.Tool{Name: "item", Annotations: ReadOnly, Description: "One item's stored details, current " +
		"and every earlier version (they change when Blizzard republishes the game data)."}, Tool(q.Item))
	mcp.AddTool(srv, &mcp.Tool{Name: "snapshots", Annotations: ReadOnly, Description: "The stored snapshots of one " +
		"house between from and to (default the last 24 hours, at most 62 days), oldest first."}, Tool(q.Snapshots))
	mcp.AddTool(srv, &mcp.Tool{Name: "listings", Annotations: ReadOnly, Description: "The listings of one house's " +
		"snapshot (the latest, or the newest at or before at), cheapest unit price first, optionally one item only, " +
		"with the total count and units before the limit."}, Tool(q.Listings))
	mcp.AddTool(srv, &mcp.Tool{Name: "item_listings", Annotations: ReadOnly, Description: "One item's listings in " +
		"every stored snapshot between from and to (default the last 24 hours, at most 14 days), per house (default " +
		"every house), cheapest first, up to max_rows in total."}, Tool(q.ItemListings))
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
