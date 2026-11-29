// Package mcpserver is the WoW auction MCP server: read-only tools over what
// the collector saved. Data only, no analysis: the tools return the
// collector's status, item details, the list of snapshots, and listings as
// stored (ait nix-kgIKT.6). The queries themselves, with their limits and
// result types, are internal/query's, shared with the HTTP API.
package mcpserver

import (
	"context"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homelab/wow-ah/internal/query"
	"homelab/wow-ah/internal/reader"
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

type Server struct {
	R   *reader.Reader
	Now func() time.Time
}

func (s *Server) q() *query.Service { return &query.Service{R: s.R, Now: s.Now} }

// tool adapts a query to an MCP tool handler: its result is the tool's
// structured output, and its error the tool's error.
func tool[In, Out any](f func(context.Context, In) (Out, error)) mcp.ToolHandlerFor[In, Out] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		out, err := f(ctx, in)
		return nil, out, err
	}
}

type NoArgs struct{}

// New builds the MCP server with its tools.
func New(s *Server) *mcp.Server {
	q := s.q()
	srv := mcp.NewServer(&mcp.Implementation{Name: "wow-ah", Title: "WoW Forever auction houses", Version: "0.1.0"},
		&mcp.ServerOptions{Instructions: instructions})
	mcp.AddTool(srv, &mcp.Tool{Name: "status", Annotations: readOnly, Description: "The collector's health and " +
		"freshness: when it last ran, any error, stale house/kind pairs, the shared request budget, the item backlog, " +
		"the bucket's size, and every house with the time of its newest auctions and commodities snapshots."},
		tool(func(ctx context.Context, _ NoArgs) (query.StatusOut, error) { return q.Status(ctx) }))
	mcp.AddTool(srv, &mcp.Tool{Name: "search_items", Annotations: readOnly, Description: "Items whose name contains " +
		"query: id, name, quality, level, class, vendor sell price."}, tool(q.SearchItems))
	mcp.AddTool(srv, &mcp.Tool{Name: "item", Annotations: readOnly, Description: "One item's stored details, current " +
		"and every earlier version (they change when Blizzard republishes the game data)."}, tool(q.Item))
	mcp.AddTool(srv, &mcp.Tool{Name: "snapshots", Annotations: readOnly, Description: "The stored snapshots of one " +
		"house between from and to (default the last 24 hours, at most 62 days), oldest first."}, tool(q.Snapshots))
	mcp.AddTool(srv, &mcp.Tool{Name: "listings", Annotations: readOnly, Description: "The listings of one house's " +
		"snapshot (the latest, or the newest at or before at), cheapest unit price first, optionally one item only, " +
		"with the total count and units before the limit."}, tool(q.Listings))
	mcp.AddTool(srv, &mcp.Tool{Name: "item_listings", Annotations: readOnly, Description: "One item's listings in " +
		"every stored snapshot between from and to (default the last 24 hours, at most 14 days), per house (default " +
		"every house), cheapest first, up to max_rows in total."}, tool(q.ItemListings))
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
