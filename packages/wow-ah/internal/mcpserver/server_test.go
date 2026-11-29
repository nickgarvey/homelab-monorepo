package mcpserver

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homelab/wow-ah/internal/query"
	"homelab/wow-ah/internal/query/querytest"
	"homelab/wow-ah/internal/reader"
)

type rpcClient struct {
	t   *testing.T
	url string
}

func (c rpcClient) call(method string, params any) map[string]any {
	c.t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	req, _ := http.NewRequest(http.MethodPost, c.url+"/mcp", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Protocol-Version", "2025-11-25")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		c.t.Fatalf("%s: HTTP %d: %s", method, resp.StatusCode, b)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		c.t.Fatalf("%s: %v: %s", method, err, b)
	}
	if e, ok := out["error"]; ok {
		c.t.Fatalf("%s: %v", method, e)
	}
	return out["result"].(map[string]any)
}

// tool calls a tool and returns its structured content, failing on a tool
// error unless wantErr.
func (c rpcClient) tool(name string, args map[string]any, wantErr bool) map[string]any {
	c.t.Helper()
	res := c.call("tools/call", map[string]any{"name": name, "arguments": args})
	isErr, _ := res["isError"].(bool)
	if isErr != wantErr {
		c.t.Fatalf("%s(%v): isError=%v: %v", name, args, isErr, res["content"])
	}
	sc, _ := res["structuredContent"].(map[string]any)
	return sc
}

// newServer has the auction tools answered in process by internal/query over
// the fixture, at querytest.Now.
func newServer(t *testing.T) *mcp.Server {
	clock := func() time.Time { return querytest.Now }
	srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	AddAuctionTools(srv, &query.Service{R: &reader.Reader{Blob: querytest.Fixture(t), Now: clock}, Now: clock})
	return srv
}

func newClient(t *testing.T) rpcClient {
	srv := newServer(t)
	ts := httptest.NewServer(Handler(srv, "/mcp", []string{"127.0.0.1:*"}))
	t.Cleanup(ts.Close)
	c := rpcClient{t: t, url: ts.URL}
	c.call("initialize", map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "test", "version": "0"}})
	return c
}

func TestTools(t *testing.T) {
	c := newClient(t)
	list := c.call("tools/list", map[string]any{})["tools"].([]any)
	var names []string
	for _, tl := range list {
		tm := tl.(map[string]any)
		names = append(names, tm["name"].(string))
		if tm["annotations"].(map[string]any)["readOnlyHint"] != true {
			t.Errorf("%s not read-only", tm["name"])
		}
		if tm["outputSchema"] == nil {
			t.Errorf("%s has no output schema", tm["name"])
		}
	}
	if strings.Join(names, ",") != "item,item_listings,listings,search_items,snapshots,status" {
		t.Errorf("tools %v", names)
	}
}

func TestStatus(t *testing.T) {
	c := newClient(t)
	s := c.tool("status", map[string]any{}, false)
	if s["ok"] != true || s["updated_age"] != "3 minutes ago" || len(s["houses"].([]any)) != 2 {
		t.Errorf("status %v", s)
	}
	h := s["houses"].([]any)[1].(map[string]any)
	if h["name"] != "Blackwater Auction House" || h["auctions_age"] != "13 minutes ago" {
		t.Errorf("house %v", h)
	}
}

func TestSearchAndItem(t *testing.T) {
	c := newClient(t)
	s := c.tool("search_items", map[string]any{"query": "dye"}, false)
	its := s["items"].([]any)
	if len(its) != 1 {
		t.Fatalf("search %v", s)
	}
	it := its[0].(map[string]any)
	// The newer version wins.
	if it["name"] != "Green Dye" || it["sell_price"] != 30.0 || it["sell_price_text"] != "30c" || it["data_version"] != "static-2" {
		t.Errorf("item %v", it)
	}
	d := c.tool("item", map[string]any{"item_id": 2605}, false)
	if len(d["versions"].([]any)) != 2 || d["current"].(map[string]any)["sell_price"] != 30.0 {
		t.Errorf("item detail %v", d)
	}
	c.tool("item", map[string]any{"item_id": 1}, true)
	c.tool("search_items", map[string]any{"query": " "}, true)
}

func TestSnapshots(t *testing.T) {
	c := newClient(t)
	s := c.tool("snapshots", map[string]any{"house": 116, "kind": "commodities"}, false)
	sn := s["snapshots"].([]any)
	if len(sn) != 2 || sn[0].(map[string]any)["time"] != "2026-11-29T05:26:13Z" {
		t.Errorf("snapshots %v", s)
	}
	c.tool("snapshots", map[string]any{"house": 116, "kind": "bogus"}, true)
	c.tool("snapshots", map[string]any{"house": 116, "from": "2026-01-01T00:00:00Z"}, true) // over 62 days
}

func TestListings(t *testing.T) {
	c := newClient(t)
	// Latest snapshot, one item: only the commodities kind has it.
	s := c.tool("listings", map[string]any{"house": 116, "item_id": 2605}, false)
	snaps := s["snapshots"].([]any)
	if len(snaps) != 1 {
		t.Fatalf("listings %v", s)
	}
	sl := snaps[0].(map[string]any)
	ls := sl["listings"].([]any)
	first := ls[0].(map[string]any)
	// Cheapest first; prices from the later snapshot (600 + 116 - 50).
	if sl["snapshot_time"] != "2026-11-29T06:26:13Z" || sl["total"] != 2.0 || sl["units"] != 25.0 ||
		first["unit_price"] != 666.0 || first["unit_price_text"] != "6s 66c" || first["name"] != "Green Dye" {
		t.Errorf("snapshot %v", sl)
	}
	// An earlier time picks the earlier snapshot; the limit truncates.
	s = c.tool("listings", map[string]any{"house": 110, "kind": "commodities", "at": "2026-11-29T06:00:00Z", "limit": 1}, false)
	sl = s["snapshots"].([]any)[0].(map[string]any)
	if sl["snapshot_time"] != "2026-11-29T05:26:13Z" || sl["truncated"] != true || len(sl["listings"].([]any)) != 1 {
		t.Errorf("at/limit %v", sl)
	}
}

func TestItemListings(t *testing.T) {
	c := newClient(t)
	s := c.tool("item_listings", map[string]any{"item_id": 2605, "houses": []int{116, 110}}, false)
	sn := s["snapshots"].([]any)
	// Two houses x two snapshots, house order then time.
	if len(sn) != 4 || sn[0].(map[string]any)["house"] != 110.0 || s["name"] != "Green Dye" {
		t.Fatalf("item_listings %v", s)
	}
	s = c.tool("item_listings", map[string]any{"item_id": 2605, "max_rows": 3}, false)
	if s["truncated"] != true {
		t.Errorf("max_rows not applied: %v", s)
	}
	c.tool("item_listings", map[string]any{"item_id": 2605, "from": "2026-11-01T00:00:00Z"}, true) // over 14 days
}

func TestHostCheck(t *testing.T) {
	srv := newServer(t)
	h := Handler(srv, "/mcp", []string{"mcp.home.garvey.sh"})
	req := httptest.NewRequest(http.MethodPost, "http://evil.example/mcp", strings.NewReader("{}"))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Errorf("foreign host: %d", w.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "http://evil.example/healthz", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Errorf("healthz: %d", w.Code)
	}
}
