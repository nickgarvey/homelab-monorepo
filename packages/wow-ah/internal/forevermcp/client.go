package forevermcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"homelab/wow-ah/internal/query"
)

// maxBody caps a response read from an API.
const maxBody = 64 << 20

// APIError is an API's answer to a bad request (400) or a missing thing
// (404). Its message is the API's own, which for the auction API is the
// message the old MCP's tools gave for the same arguments.
type APIError struct {
	Code int
	Msg  string
}

func (e *APIError) Error() string { return e.Msg }

// client GETs JSON from one of the two APIs.
type client struct {
	name string // for errors: "auction API", "game data API"
	base string
	http *http.Client
}

func (c *client) get(ctx context.Context, path string, q url.Values, out any) error {
	u := strings.TrimRight(c.base, "/") + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", c.name, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return fmt.Errorf("%s: %w", c.name, err)
	}
	if len(b) > maxBody {
		return fmt.Errorf("%s: response over %d MiB", c.name, maxBody>>20)
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(b, &e)
		switch {
		case e.Error != "" && (resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusNotFound):
			return &APIError{Code: resp.StatusCode, Msg: e.Error}
		case e.Error != "":
			return fmt.Errorf("%s: HTTP %d: %s", c.name, resp.StatusCode, e.Error)
		}
		return fmt.Errorf("%s: HTTP %d for %s", c.name, resp.StatusCode, path)
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber() // a pass-through map keeps numbers exact
	if err := d.Decode(out); err != nil {
		return fmt.Errorf("%s: decoding %s: %w", c.name, path, err)
	}
	return nil
}

// params builds a query string, leaving out empty strings and zero numbers
// (the APIs' defaults).
type params url.Values

func (p params) str(k, v string) params {
	if v != "" {
		url.Values(p).Set(k, v)
	}
	return p
}

func (p params) int(k string, v int) params {
	if v != 0 {
		url.Values(p).Set(k, strconv.Itoa(v))
	}
	return p
}

func (p params) ints(k string, vs []int) params {
	if len(vs) > 0 {
		s := make([]string, len(vs))
		for i, v := range vs {
			s[i] = strconv.Itoa(v)
		}
		url.Values(p).Set(k, strings.Join(s, ","))
	}
	return p
}

// Auctions answers the six auction tools from the auction API
// (packages/wow-ah/internal/httpapi), whose bodies are internal/query's
// result types; it implements mcpserver.Auctions.
type Auctions struct{ c *client }

// NewAuctions is a client of the auction API at base.
func NewAuctions(base string, hc *http.Client) *Auctions {
	return &Auctions{&client{name: "auction API", base: base, http: hc}}
}

func (a *Auctions) Status(ctx context.Context) (query.StatusOut, error) {
	var out query.StatusOut
	return out, a.c.get(ctx, "/status", nil, &out)
}

func (a *Auctions) SearchItems(ctx context.Context, in query.SearchIn) (query.SearchOut, error) {
	var out query.SearchOut
	// query is always sent, so an empty one gets the query's own error.
	q := url.Values{"query": {in.Query}}
	params(q).int("limit", in.Limit)
	return out, a.c.get(ctx, "/search/items", q, &out)
}

func (a *Auctions) Item(ctx context.Context, in query.ItemIn) (query.ItemDetailOut, error) {
	var out query.ItemDetailOut
	return out, a.c.get(ctx, fmt.Sprintf("/items/%d", in.ItemID), nil, &out)
}

func (a *Auctions) Snapshots(ctx context.Context, in query.SnapshotsIn) (query.SnapshotsOut, error) {
	var out query.SnapshotsOut
	q := params{}.str("kind", in.Kind).str("from", in.From).str("to", in.To)
	return out, a.c.get(ctx, fmt.Sprintf("/houses/%d/snapshots", in.House), url.Values(q), &out)
}

func (a *Auctions) Listings(ctx context.Context, in query.ListingsIn) (query.ListingsOut, error) {
	var out query.ListingsOut
	q := params{}.str("kind", in.Kind).int("item_id", int(in.ItemID)).str("at", in.At).int("limit", in.Limit)
	return out, a.c.get(ctx, fmt.Sprintf("/houses/%d/listings", in.House), url.Values(q), &out)
}

func (a *Auctions) ItemListings(ctx context.Context, in query.ItemListingsIn) (query.ItemListingsOut, error) {
	var out query.ItemListingsOut
	q := params{}.ints("houses", in.Houses).str("from", in.From).str("to", in.To).int("max_rows", in.MaxRows)
	return out, a.c.get(ctx, fmt.Sprintf("/items/%d/listings", in.ItemID), url.Values(q), &out)
}

// GameData is a client of the game data API (packages/wow-gamedata,
// internal/api).
type GameData struct{ c *client }

// NewGameData is a client of the game data API at base.
func NewGameData(base string, hc *http.Client) *GameData {
	return &GameData{&client{name: "game data API", base: base, http: hc}}
}

// get decodes path into out: a typed struct, or a map for pass-through.
func (g *GameData) get(ctx context.Context, path string, q params, out any) error {
	return g.c.get(ctx, path, url.Values(q), out)
}
