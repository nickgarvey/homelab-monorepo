package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"homelab/wow-ah/internal/blob"
	"homelab/wow-ah/internal/collector"
	"homelab/wow-ah/internal/items"
	"homelab/wow-ah/internal/reader"
	"homelab/wow-ah/internal/snapshot"
)

var now = time.Date(2026, 11, 29, 6, 40, 0, 0, time.UTC)

func p(v int64) *int64 { return &v }

// fixture: houses 110 and 116, two hourly snapshots each, three items.
func fixture(t *testing.T) *blob.Memory {
	t.Helper()
	m := blob.NewMemory()
	ctx := context.Background()
	put := func(key string, b []byte) {
		if err := m.Put(ctx, key, b, ""); err != nil {
			t.Fatal(err)
		}
	}
	t1 := time.Date(2026, 11, 29, 5, 26, 13, 0, time.UTC)
	t2 := t1.Add(time.Hour)
	for _, house := range []int{110, 116} {
		for i, ts := range []time.Time{t1, t2} {
			price := int64(500 + 100*i + house) // changes between snapshots
			auctions := []snapshot.Listing{
				{SnapshotTime: ts, Kind: "auctions", AuctionID: int64(house*10 + i), ItemID: 9851, Quantity: 1,
					Buyout: p(3900), UnitPrice: p(3900), TimeLeft: "LONG"},
			}
			commodities := []snapshot.Listing{
				{SnapshotTime: ts, Kind: "commodities", AuctionID: 1, ItemID: 2605, Quantity: 20, UnitPrice: p(price), TimeLeft: "LONG"},
				{SnapshotTime: ts, Kind: "commodities", AuctionID: 2, ItemID: 2605, Quantity: 5, UnitPrice: p(price - 50), TimeLeft: "SHORT"},
				{SnapshotTime: ts, Kind: "commodities", AuctionID: 3, ItemID: 3240, Quantity: 10, UnitPrice: p(112), TimeLeft: "LONG"},
			}
			for kind, rows := range map[string][]snapshot.Listing{"auctions": auctions, "commodities": commodities} {
				b, err := snapshot.Parquet(rows)
				if err != nil {
					t.Fatal(err)
				}
				put(snapshot.ListingsKey(house, kind, ts), b)
			}
		}
	}
	recs := []items.Record{
		{ItemID: 2605, Name: "Green Dye", Quality: "COMMON", SellPrice: 25, Namespace: "static-1", LastModified: t1.Add(-48 * time.Hour), FetchedAt: t1},
		{ItemID: 3240, Name: "Coarse Weightstone", SellPrice: 10, Namespace: "static-1", LastModified: t1.Add(-48 * time.Hour), FetchedAt: t1},
		{ItemID: 9851, Name: "Cutthroat's Vest", SellPrice: 900, Namespace: "static-1", LastModified: t1.Add(-48 * time.Hour), FetchedAt: t1},
	}
	b, _ := snapshot.Parquet(recs)
	put(items.Key(t1), b)
	// A later version of Green Dye.
	b, _ = snapshot.Parquet([]items.Record{{ItemID: 2605, Name: "Green Dye", SellPrice: 30, Namespace: "static-2",
		LastModified: t2, FetchedAt: t2}})
	put(items.Key(t2), b)

	t2c := t2
	st := collector.Status{Updated: now.Add(-3 * time.Minute), OK: true, Stale: []string{},
		Houses: []collector.HouseStatus{{ID: 110, Name: "Alliance Auction House", Auctions: &t2c, Commodities: &t2c},
			{ID: 116, Name: "Blackwater Auction House", Auctions: &t2c, Commodities: &t2c}}}
	sb, _ := json.Marshal(st)
	put(collector.StatusKey, sb)
	return m
}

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

func newClient(t *testing.T) rpcClient {
	srv := New(&Server{R: &reader.Reader{Blob: fixture(t), Now: func() time.Time { return now }}, Now: func() time.Time { return now }})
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
	srv := New(&Server{R: &reader.Reader{Blob: fixture(t)}})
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

func TestMoney(t *testing.T) {
	for c, want := range map[int64]string{0: "0c", 50: "50c", 100: "1s 0c", 12345: "1g 23s 45c", 10000: "1g 0s 0c"} {
		if got := Money(c); got != want {
			t.Errorf("Money(%d) = %q, want %q", c, got, want)
		}
	}
}
