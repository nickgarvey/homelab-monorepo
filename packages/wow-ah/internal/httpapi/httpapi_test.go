package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus"

	"homelab/wow-ah/internal/mcpserver"
	"homelab/wow-ah/internal/query"
	"homelab/wow-ah/internal/query/querytest"
	"homelab/wow-ah/internal/reader"
)

func clock() time.Time { return querytest.Now }

func newAPI(t *testing.T) (*httptest.Server, *prometheus.Registry) {
	r := &reader.Reader{Blob: querytest.Fixture(t), Now: clock}
	reg := prometheus.NewRegistry()
	mux := http.NewServeMux()
	(&API{Q: &query.Service{R: r, Now: clock}, Metrics: NewMetrics(reg, r)}).Register(mux)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts, reg
}

func get(t *testing.T, base, path string) (int, []byte) {
	t.Helper()
	resp, err := http.Get(base + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("%s: Content-Type %q", path, ct)
	}
	return resp.StatusCode, b
}

// mcpTool calls a tool of an MCP server over the same fixture and returns
// its text content (the JSON of its structured output) and isError.
func mcpTool(t *testing.T, base, name string, args map[string]any) (string, bool) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": name, "arguments": args}})
	req, _ := http.NewRequest(http.MethodPost, base+"/mcp", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Protocol-Version", "2025-11-25")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || len(out.Result.Content) != 1 {
		t.Fatalf("%s: %v %+v", name, err, out)
	}
	return out.Result.Content[0].Text, out.Result.IsError
}

// TestSameAsMCP calls each endpoint and the matching MCP tool with the same
// arguments, both over the fixture, and wants the same JSON value. (The bytes
// differ in key order only: the MCP SDK reorders the keys of its structured
// output alphabetically when it checks it against the output schema.)
func TestSameAsMCP(t *testing.T) {
	api, _ := newAPI(t)
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "test", Version: "0"}, nil)
	mcpserver.AddAuctionTools(srv, &query.Service{R: &reader.Reader{Blob: querytest.Fixture(t), Now: clock}, Now: clock})
	mcp := httptest.NewServer(mcpserver.Handler(srv, "/mcp", []string{"127.0.0.1:*"}))
	t.Cleanup(mcp.Close)

	for _, c := range []struct {
		path string
		tool string
		args map[string]any
	}{
		{"/status", "status", map[string]any{}},
		{"/search/items?query=e", "search_items", map[string]any{"query": "e"}},
		{"/search/items?query=e&limit=2", "search_items", map[string]any{"query": "e", "limit": 2}},
		{"/items/2605", "item", map[string]any{"item_id": 2605}},
		{"/houses/116/snapshots", "snapshots", map[string]any{"house": 116}},
		{"/houses/110/snapshots?kind=auctions&from=2026-11-29T06:00:00Z", "snapshots",
			map[string]any{"house": 110, "kind": "auctions", "from": "2026-11-29T06:00:00Z"}},
		{"/houses/116/listings", "listings", map[string]any{"house": 116}},
		{"/houses/116/listings?item_id=2605", "listings", map[string]any{"house": 116, "item_id": 2605}},
		{"/houses/110/listings?kind=commodities&at=2026-11-29T06:00:00Z&limit=1", "listings",
			map[string]any{"house": 110, "kind": "commodities", "at": "2026-11-29T06:00:00Z", "limit": 1}},
		{"/items/2605/listings", "item_listings", map[string]any{"item_id": 2605}},
		{"/items/2605/listings?houses=116,110&max_rows=3", "item_listings",
			map[string]any{"item_id": 2605, "houses": []int{116, 110}, "max_rows": 3}},
		{"/items/2605/listings?houses=116&houses=110&to=2026-11-29T06:00:00Z", "item_listings",
			map[string]any{"item_id": 2605, "houses": []int{116, 110}, "to": "2026-11-29T06:00:00Z"}},
	} {
		code, body := get(t, api.URL, c.path)
		want, isErr := mcpTool(t, mcp.URL, c.tool, c.args)
		if code != 200 || isErr {
			t.Errorf("%s: HTTP %d, MCP isError %v: %s", c.path, code, isErr, body)
			continue
		}
		if !reflect.DeepEqual(decode(t, body), decode(t, []byte(want))) {
			t.Errorf("%s:\n HTTP %s\n MCP  %s", c.path, body, want)
		}
	}
}

func TestErrors(t *testing.T) {
	api, _ := newAPI(t)
	for path, want := range map[string]int{
		"/search/items?query=%20":                         400, // empty query
		"/search/items?query=dye&limit=x":                 400,
		"/search/items?query=dye&lmit=5":                  400, // unknown parameter
		"/items/x":                                        400,
		"/items/1":                                        404, // no details stored
		"/houses/116/snapshots?kind=bogus":                400,
		"/houses/116/snapshots?from=2026-01-01T00:00:00Z": 400, // over 62 days
		"/houses/116/snapshots?to=yesterday":              400,
		"/houses/999/snapshots":                           404,
		"/houses/x/listings":                              400,
		"/houses/999/listings":                            404,
		"/houses/116/listings?at=2026-11-01T00:00:00Z":    404, // no snapshot in the week before
		"/houses/116/listings?item_id=99999999999":        400,
		"/items/0/listings":                               400, // item_id is required
		"/items/2605/listings?from=2026-11-01T00:00:00Z":  400, // over 14 days
		"/items/2605/listings?houses=116,x":               400,
		"/items/2605/listings?houses=999":                 404,
		"/status?verbose=1":                               400,
	} {
		code, body := get(t, api.URL, path)
		var e struct {
			Error string `json:"error"`
		}
		if code != want || json.Unmarshal(body, &e) != nil || e.Error == "" {
			t.Errorf("%s: HTTP %d %s, want %d and an error", path, code, body, want)
		}
	}
	resp, err := http.Post(api.URL+"/status", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST /status: %d", resp.StatusCode)
	}
}

func TestMetrics(t *testing.T) {
	api, reg := newAPI(t)
	get(t, api.URL, "/houses/116/listings")
	get(t, api.URL, "/houses/999/listings")
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]float64{}
	for _, mf := range mfs {
		for _, m := range mf.GetMetric() {
			key := mf.GetName()
			for _, l := range m.GetLabel() {
				key += "," + l.GetName() + "=" + l.GetValue()
			}
			switch {
			case m.Counter != nil:
				got[key] = m.Counter.GetValue()
			case m.Gauge != nil:
				got[key] = m.Gauge.GetValue()
			}
		}
	}
	if got["wowah_api_requests_total,code=200,route=listings"] != 1 ||
		got["wowah_api_requests_total,code=404,route=listings"] != 1 ||
		got["wowah_api_snapshot_cache_bytes"] <= 0 {
		t.Errorf("metrics %v", got)
	}
	if _, ok := got["wowah_api_snapshot_decodes_total"]; !ok {
		t.Errorf("no decodes counter: %v", got)
	}
}

func TestParams(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/?houses=1,%202&houses=3&houses=", nil)
	p := newArgs(r)
	if got := p.ints("houses"); len(got) != 3 || got[0] != 1 || got[1] != 2 || got[2] != 3 || p.done() != nil {
		t.Errorf("houses %v %v", got, p.done())
	}
}

// decode is b as a JSON value, numbers exact.
func decode(t *testing.T, b []byte) any {
	t.Helper()
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	return v
}
