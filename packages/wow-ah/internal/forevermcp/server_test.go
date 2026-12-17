package forevermcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homelab/wow-ah/internal/blob"
	"homelab/wow-ah/internal/httpapi"
	"homelab/wow-ah/internal/mcpserver"
	"homelab/wow-ah/internal/query"
	"homelab/wow-ah/internal/query/querytest"
	"homelab/wow-ah/internal/reader"
	"homelab/wow-ah/internal/snapshot"
)

func p64(v int64) *int64 { return &v }

// t3 is a third commodities snapshot of house 116 that extraFixture adds,
// an hour after querytest's second: Green Dye's listing 1 bought down from
// 20 to 12, listing 2 (5, SHORT) gone, and listing 4 (7) new.
var t3 = time.Date(2026, 11, 29, 7, 26, 13, 0, time.UTC)

func extraFixture(t *testing.T) *blob.Memory {
	m := querytest.Fixture(t)
	rows := []snapshot.Listing{
		{SnapshotTime: t3, Kind: "commodities", AuctionID: 1, ItemID: 2605, Quantity: 12, UnitPrice: p64(700), TimeLeft: "LONG"},
		{SnapshotTime: t3, Kind: "commodities", AuctionID: 4, ItemID: 2605, Quantity: 7, UnitPrice: p64(600), TimeLeft: "LONG"},
		{SnapshotTime: t3, Kind: "commodities", AuctionID: 3, ItemID: 3240, Quantity: 10, UnitPrice: p64(112), TimeLeft: "LONG"},
	}
	b, err := snapshot.Parquet(rows)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Put(context.Background(), snapshot.ListingsKey(116, "commodities", t3), b, ""); err != nil {
		t.Fatal(err)
	}
	return m
}

// auctionAPI is the real auction API (internal/httpapi) over store, read at now.
func auctionAPI(t *testing.T, store blob.Store, now time.Time) string {
	clock := func() time.Time { return now }
	mux := http.NewServeMux()
	(&httpapi.API{Q: &query.Service{R: &reader.Reader{Blob: store, Now: clock}, Now: clock}}).Register(mux)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts.URL
}

// The fake game data API: canned bodies in the API's shapes.
var gameBodies = map[string]string{
	"/items/2605": `{"version":"v1","item":{"id":2605,"name":"Green Dye"},
		"sources":{"drops":{"items":[{"source":{"kind":"npc","id":7,"name":"Kobold","zones":[{"area_id":12,"ui_map":1429,"name":"Elwynn Forest"}]},"chance_pct":1.5}],"total":31,"truncated":true},
			"vendors":{"items":[{"npc":{"id":1286,"name":"Edna Mullby"},"zones":[{"name":"Stormwind City"}],"recorded":{"price":90,"stack":1}}],"total":1,"truncated":false},
			"quest_rewards":{"items":[],"total":0,"truncated":false},"crafted_by":{"items":[],"total":0,"truncated":false}},
		"uses":{"reagent_in":{"items":[{"quantity":2,"recipe":{"id":101,"name":"Green Thing","profession":"Tailoring","crafted_item":{"id":9851,"name":"Cutthroat's Vest"},"reagents":[]}}],"total":1,"truncated":false},
			"quest_objective":{"items":[{"id":92,"name":"Redridge Goulash","level":18}],"total":1,"truncated":false}}}`,
	"/items/3240": `{"version":"v1","item":{"id":3240,"name":"Coarse Weightstone"},"sources":{"vendors":{"items":[{"npc":{"id":5,"name":"Smith"}}],"total":1,"truncated":false}}}`,
	"/items/4470": `{"version":"v1","item":{"id":4470,"name":"Simple Wood"},"sources":{"vendors":{"items":[{"npc":{"id":6,"name":"Carpenter"},"recorded":{"price":45}},{"npc":{"id":8,"name":"Other"},"recorded":{"price":38}}],"total":2,"truncated":false}}}`,
	"/items/9851": `{"version":"v1","item":{"id":9851,"name":"Cutthroat's Vest"},"sources":{"crafted_by":{"items":[
		{"id":100,"name":"Cutthroat's Vest","profession":"Leatherworking","crafted_item":{"id":9851,"name":"Cutthroat's Vest"},"crafted_quantity":1,
		 "reagents":[{"item":{"id":2605,"name":"Green Dye"},"quantity":2},{"item":{"id":3240,"name":"Coarse Weightstone"},"quantity":1},{"item":{"id":4470,"name":"Simple Wood"},"quantity":1}]},
		{"id":101,"name":"Green Thing","profession":"Tailoring"}],"total":2,"truncated":false}}}`,
	"/recipes/101": `{"version":"v1","recipe":{"id":101,"name":"Green Thing","profession":"Tailoring","crafted_item":{"id":9851,"name":"Cutthroat's Vest"},"crafted_quantity":1,
		"reagents":[{"item":{"id":2605,"name":"Green Dye"},"quantity":2}]}}`,
	"/npcs/2622": `{"version":"v1","npc":{"id":2622,"name":"Sly Garrett"},"sells":{"items":[],"total":0,"truncated":false}}`,
	"/quests/92": `{"version":"v1","quest":{"id":92,"name":"Redridge Goulash"}}`,
	"/zones/33":  `{"version":"v1","zone":{"id":33,"name":"Stranglethorn Vale"}}`,
	"/search":    `{"version":"v1","items":[{"kind":"item","id":3712,"name":"Turtle Meat"}],"total":1,"truncated":false}`,
}

// gameAPI serves gameBodies, recording each request's query string.
func gameAPI(t *testing.T, seen map[string]string) string {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if seen != nil {
			seen[r.URL.Path] = r.URL.RawQuery
		}
		if r.URL.Path == "/search" && len(r.URL.Query().Get("q")) < 2 {
			w.WriteHeader(400)
			_, _ = io.WriteString(w, `{"error":"q: at least 2 characters"}`)
			return
		}
		b, ok := gameBodies[r.URL.Path]
		if !ok {
			w.WriteHeader(404)
			_, _ = io.WriteString(w, `{"error":"`+strings.TrimPrefix(r.URL.Path, "/")+` not found"}`)
			return
		}
		_, _ = io.WriteString(w, b)
	}))
	t.Cleanup(ts.Close)
	return ts.URL
}

type rpc struct {
	t   *testing.T
	url string
}

func serve(t *testing.T, h http.Handler) rpc {
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return rpc{t, ts.URL}
}

func (c rpc) call(method string, params any) map[string]any {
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
	var out map[string]any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if err := d.Decode(&out); err != nil || out["result"] == nil {
		c.t.Fatalf("%s: %v: %s", method, err, b)
	}
	return out["result"].(map[string]any)
}

// tool is a tool's structured output, or its error text.
func (c rpc) tool(name string, args map[string]any) (map[string]any, string) {
	c.t.Helper()
	res := c.call("tools/call", map[string]any{"name": name, "arguments": args})
	if isErr, _ := res["isError"].(bool); isErr {
		return nil, res["content"].([]any)[0].(map[string]any)["text"].(string)
	}
	return res["structuredContent"].(map[string]any), ""
}

func (c rpc) ok(name string, args map[string]any) map[string]any {
	c.t.Helper()
	out, e := c.tool(name, args)
	if e != "" {
		c.t.Fatalf("%s(%v): %s", name, args, e)
	}
	return out
}

func front(t *testing.T, store blob.Store, now time.Time, seen map[string]string) rpc {
	f := NewFront(auctionAPI(t, store, now), gameAPI(t, seen), 10*time.Second)
	f.Now = func() time.Time { return now }
	return serve(t, mcpserver.Handler(New(f), "/mcp", []string{"127.0.0.1:*"}))
}

func jsonOf(t *testing.T, v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The six auction tools, answered over the auction API, are the same as the
// tools answered in process by internal/query: the same definitions, and the
// same output or error for the same arguments.
func TestAuctionToolsSameAsInProcess(t *testing.T) {
	clock := func() time.Time { return querytest.Now }
	in := mcp.NewServer(&mcp.Implementation{Name: "in-process", Version: "0"}, nil)
	mcpserver.AddAuctionTools(in, &query.Service{R: &reader.Reader{Blob: querytest.Fixture(t), Now: clock}, Now: clock})
	inProc := serve(t, mcpserver.Handler(in, "/mcp", []string{"127.0.0.1:*"}))
	viaAPI := front(t, querytest.Fixture(t), querytest.Now, nil)

	defs := func(c rpc) map[string]any {
		out := map[string]any{}
		for _, tl := range c.call("tools/list", map[string]any{})["tools"].([]any) {
			tm := tl.(map[string]any)
			out[tm["name"].(string)] = tm
		}
		return out
	}
	od, nd := defs(inProc), defs(viaAPI)
	if len(od) != 6 {
		t.Fatalf("in-process tools %v", od)
	}
	for name, d := range od {
		if !reflect.DeepEqual(d, nd[name]) {
			t.Errorf("tool %s:\n in process %s\n via API    %s", name, jsonOf(t, d), jsonOf(t, nd[name]))
		}
	}
	var names []string
	for n := range nd {
		names = append(names, n)
	}
	for _, n := range []string{"game_item", "npc", "quest", "zone", "game_search", "crafting_cost", "item_demand"} {
		if nd[n] == nil {
			t.Errorf("no tool %s in %v", n, names)
		}
	}

	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"status", map[string]any{}},
		{"search_items", map[string]any{"query": "e"}},
		{"search_items", map[string]any{"query": "e", "limit": 2}},
		{"search_items", map[string]any{"query": " "}},
		{"item", map[string]any{"item_id": 2605}},
		{"item", map[string]any{"item_id": 1}},
		{"snapshots", map[string]any{"house": 116}},
		{"snapshots", map[string]any{"house": 110, "kind": "auctions", "from": "2026-11-29T06:00:00Z"}},
		{"snapshots", map[string]any{"house": 116, "kind": "bogus"}},
		{"snapshots", map[string]any{"house": 116, "from": "2026-01-01T00:00:00Z"}},
		{"listings", map[string]any{"house": 116}},
		{"listings", map[string]any{"house": 116, "item_id": 2605}},
		{"listings", map[string]any{"house": 110, "kind": "commodities", "at": "2026-11-29T06:00:00Z", "limit": 1}},
		{"listings", map[string]any{"house": 116, "at": "2026-11-01T00:00:00Z"}},
		{"item_listings", map[string]any{"item_id": 2605}},
		{"item_listings", map[string]any{"item_id": 2605, "houses": []int{116, 110}, "max_rows": 3}},
		{"item_listings", map[string]any{"item_id": 2605, "houses": []int{116, 110}, "to": "2026-11-29T06:00:00Z"}},
		{"item_listings", map[string]any{"item_id": 2605, "from": "2026-11-01T00:00:00Z"}},
		{"item_listings", map[string]any{"item_id": 0}},
	} {
		ow, oe := inProc.tool(c.tool, c.args)
		nw, ne := viaAPI.tool(c.tool, c.args)
		if oe != ne || !reflect.DeepEqual(ow, nw) {
			t.Errorf("%s %v:\n in process %s %q\n via API    %s %q", c.tool, c.args, jsonOf(t, ow), oe, jsonOf(t, nw), ne)
		}
	}
}

func TestGameTools(t *testing.T) {
	seen := map[string]string{}
	c := front(t, querytest.Fixture(t), querytest.Now, seen)
	it := c.ok("game_item", map[string]any{"item_id": 2605, "limit": 5})
	if it["item"].(map[string]any)["name"] != "Green Dye" || seen["/items/2605"] != "limit=5" {
		t.Errorf("game_item %v %q", it, seen["/items/2605"])
	}
	if out := c.ok("npc", map[string]any{"npc_id": 2622}); out["npc"].(map[string]any)["name"] != "Sly Garrett" || seen["/npcs/2622"] != "" {
		t.Errorf("npc %v", out)
	}
	if out := c.ok("quest", map[string]any{"quest_id": 92}); out["quest"].(map[string]any)["name"] != "Redridge Goulash" {
		t.Errorf("quest %v", out)
	}
	if out := c.ok("zone", map[string]any{"zone_id": 33, "limit": 2}); out["zone"].(map[string]any)["name"] != "Stranglethorn Vale" {
		t.Errorf("zone %v", out)
	}
	if out := c.ok("game_search", map[string]any{"query": " turtle meat ", "kind": "item"}); out["total"] != json.Number("1") ||
		seen["/search"] != "kind=item&q=turtle+meat" {
		t.Errorf("game_search %v %q", out, seen["/search"])
	}
	if _, e := c.tool("game_search", map[string]any{"query": "x"}); e != "q: at least 2 characters" {
		t.Errorf("short query: %q", e)
	}
	if _, e := c.tool("npc", map[string]any{"npc_id": 1}); e != "npcs/1 not found" {
		t.Errorf("missing npc: %q", e)
	}
}

func get(m map[string]any, path ...string) any {
	var v any = m
	for _, p := range path {
		v = v.(map[string]any)[p]
	}
	return v
}

func num(v any) int64 {
	n, _ := v.(json.Number).Int64()
	return n
}

func TestCraftingCost(t *testing.T) {
	c := front(t, querytest.Fixture(t), querytest.Now, nil)

	// By crafted item: its first recipe, with a missing reagent price.
	out := c.ok("crafting_cost", map[string]any{"item_id": 9851, "house": 116})
	rs := out["reagents"].([]any)
	dye, stone, wood := rs[0].(map[string]any), rs[1].(map[string]any), rs[2].(map[string]any)
	// Green Dye on 116's latest snapshot: 600 + 116 - 50.
	if num(dye["lowest_unit_price"]) != 666 || num(dye["line_cost"]) != 1332 || num(dye["units"]) != 25 ||
		num(dye["vendor_price"]) != 90 || dye["vendor_price_source"] != "recorded" {
		t.Errorf("dye %v", dye)
	}
	if num(stone["line_cost"]) != 112 || stone["vendor_price"] != nil || num(stone["vendors"]) != 1 {
		t.Errorf("stone %v", stone)
	}
	if wood["lowest_unit_price"] != nil || wood["line_cost"] != nil || num(wood["vendor_price"]) != 38 {
		t.Errorf("wood %v", wood)
	}
	cr := out["crafted"].(map[string]any)
	if out["house_name"] != "Blackwater Auction House" || num(out["ah_cut_pct"]) != 15 ||
		get(out, "recipe", "id") != json.Number("100") || len(out["other_recipes"].([]any)) != 1 ||
		out["total_cost"] != nil || num(out["priced_cost"]) != 1444 || num(out["cheapest_cost"]) != 2*90+112+38 ||
		num(cr["lowest_unit_price"]) != 3900 || num(cr["after_cut"]) != 3315 || out["margin"] != nil ||
		jsonOf(t, out["missing_prices"]) != `["Simple Wood (4470)"]` || len(out["snapshots"].([]any)) != 2 {
		t.Errorf("crafting_cost %s", jsonOf(t, out))
	}

	// By recipe id, every price known, on a faction house: 5% cut.
	out = c.ok("crafting_cost", map[string]any{"recipe_id": 101, "house": 110})
	// Dye on 110: (600 + 110 - 50) x 2 = 1320; the vest 3900 less 5% = 3705.
	if num(out["ah_cut_pct"]) != 5 || num(out["total_cost"]) != 1320 || num(out["margin"]) != 3705-1320 ||
		out["margin_text"] != "23s 85c" || len(out["missing_prices"].([]any)) != 0 {
		t.Errorf("recipe 101 %s", jsonOf(t, out))
	}

	for args, want := range map[string]map[string]any{
		"give recipe_id or item_id, not both":                                      {"house": 116},
		"no recipe makes item 2605 (Green Dye)":                                    {"item_id": 2605, "house": 116},
		"recipes/7 not found":                                                      {"recipe_id": 7, "house": 116},
		"house 999 is not an auction house the collector polls; status lists them": {"recipe_id": 101, "house": 999},
	} {
		if _, e := c.tool("crafting_cost", want); e != args {
			t.Errorf("crafting_cost %v: %q, want %q", want, e, args)
		}
	}
}

func TestItemDemand(t *testing.T) {
	now := t3.Add(10 * time.Minute)
	c := front(t, extraFixture(t), now, nil)
	out := c.ok("item_demand", map[string]any{"item_id": 2605})
	check := func(out map[string]any) {
		t.Helper()
		g := out["game"].(map[string]any)
		if out["name"] != "Green Dye" || num(get(g, "sources", "drops", "total")) != 31 ||
			get(g, "sources", "drops", "truncated") != true ||
			get(g, "uses", "recipes", "items").([]any)[0].(map[string]any)["quantity"] != json.Number("2") ||
			num(get(g, "sources", "vendors", "items").([]any)[0].(map[string]any)["price"]) != 90 ||
			!strings.Contains(out["note"].(string), "upper bound") {
			t.Errorf("game %s", jsonOf(t, g))
		}
		hs := out["houses"].([]any)
		h110, h116 := hs[0].(map[string]any), hs[1].(map[string]any)
		if h110["house"] != json.Number("110") || num(get(h110, "window", "units_gone")) != 0 ||
			num(get(h110, "window", "snapshots")) != 2 {
			t.Errorf("110 %s", jsonOf(t, h110))
		}
		now116, w := h116["now"].(map[string]any), h116["window"].(map[string]any)
		if h116["kind"] != "commodities" || num(now116["lowest_unit_price"]) != 600 || num(now116["listings"]) != 2 ||
			num(now116["units"]) != 19 {
			t.Errorf("116 now %s", jsonOf(t, now116))
		}
		// t2 -> t3: 8 bought down from listing 1, listing 2's 5 gone (SHORT).
		if num(w["snapshots"]) != 3 || num(w["units_gone"]) != 13 || num(w["units_gone_not_short"]) != 8 ||
			num(w["listings_gone"]) != 1 || num(w["new_listings"]) != 1 || num(w["units_listed"]) != 7 ||
			num(w["avg_units_listed"]) != (25+25+19)/3 || w["truncated"] != false {
			t.Errorf("116 window %s", jsonOf(t, w))
		}
	}
	check(out)

	// Paged in item_listings pages of two rows: the same result.
	defer func(r, p int) { demandRows, demandPages = r, p }(demandRows, demandPages)
	demandRows = 2
	check(c.ok("item_demand", map[string]any{"item_id": 2605, "houses": []int{116, 110, 116}}))

	// Too few pages: the window stops at the last whole snapshot.
	demandPages = 2
	out = c.ok("item_demand", map[string]any{"item_id": 2605, "houses": []int{116}})
	w := get(out, "houses").([]any)[0].(map[string]any)["window"].(map[string]any)
	if w["truncated"] != true || w["covered_to"] != "2026-11-29T06:26:13Z" || num(w["snapshots"]) != 2 {
		t.Errorf("truncated window %s", jsonOf(t, w))
	}

	// An auction (not a commodity), in a 2-hour window.
	out = c.ok("item_demand", map[string]any{"item_id": 9851, "hours": 2})
	if num(get(out, "game", "sources", "crafted_by", "total")) != 2 || out["name"] != "Cutthroat's Vest" || get(out, "houses").([]any)[0].(map[string]any)["kind"] != "auctions" {
		t.Errorf("9851 %s", jsonOf(t, out))
	}

	for want, args := range map[string]map[string]any{
		"item_id is required": {"item_id": 0},
		"hours: 1 to 336":     {"item_id": 2605, "hours": 337},
		"house 999 is not an auction house the collector polls; status lists them": {"item_id": 2605, "houses": []int{999}},
	} {
		if _, e := c.tool("item_demand", args); e != want {
			t.Errorf("item_demand %v: %q, want %q", args, e, want)
		}
	}
}
