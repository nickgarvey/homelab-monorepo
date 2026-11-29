// Package httpapi serves internal/query as a read-only JSON API, one GET
// endpoint per MCP tool, for the WoW Forever MCP front end (ait nix-QXYA4):
//
//	GET /status                    status
//	GET /search/items              search_items: query, limit
//	GET /items/{id}                item
//	GET /houses/{house}/snapshots  snapshots: kind, from, to
//	GET /houses/{house}/listings   listings: kind, item_id, at, limit
//	GET /items/{id}/listings       item_listings: houses, from, to, max_rows
//
// Query parameters have the tool arguments' names; houses is repeated or
// comma-separated. A body is the tool's structured output: the same JSON the
// MCP tool returns for the same arguments, its keys in field order rather
// than the MCP SDK's alphabetical order. Errors are
// {"error": "..."}: 400 for a bad or unknown parameter, 404 for an item with
// no stored details, a house the collector does not poll, or no snapshot in
// the range looked at, and 500 for the store's errors.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"homelab/wow-ah/internal/query"
	"homelab/wow-ah/internal/reader"
)

// API serves Q. Log and Metrics may be nil.
type API struct {
	Q       *query.Service
	Log     *slog.Logger
	Metrics *Metrics
}

// Metrics are the API's Prometheus metrics, prefixed wowah_api_.
type Metrics struct {
	requests *prometheus.CounterVec
	duration *prometheus.HistogramVec
}

// NewMetrics registers the API's metrics on reg, with r's snapshot cache.
func NewMetrics(reg prometheus.Registerer, r *reader.Reader) *Metrics {
	m := &Metrics{
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "wowah_api_requests_total",
			Help: "API requests by route and HTTP status."}, []string{"route", "code"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "wowah_api_request_duration_seconds",
			Help:    "API request latency by route.",
			Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 30}}, []string{"route"}),
	}
	reg.MustRegister(m.requests, m.duration,
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "wowah_api_snapshot_cache_bytes",
			Help: "Memory held by decoded snapshots (limit CACHE_MB)."}, func() float64 { return float64(r.CachedBytes()) }),
		prometheus.NewCounterFunc(prometheus.CounterOpts{Name: "wowah_api_snapshot_decodes_total",
			Help: "Snapshots read from the bucket and decoded (cache misses)."}, func() float64 {
			reader.Decodes.Lock()
			defer reader.Decodes.Unlock()
			return float64(reader.Decodes.N)
		}))
	return m
}

// args reads a request's query parameters, refusing any it does not ask for.
type args struct {
	v    url.Values
	used map[string]bool
	err  error
}

func newArgs(r *http.Request) *args { return &args{v: r.URL.Query(), used: map[string]bool{}} }

func (a *args) fail(err error) {
	if a.err == nil {
		a.err = err
	}
}

func (a *args) str(name string) string {
	a.used[name] = true
	return a.v.Get(name)
}

func (a *args) int(name string) int {
	s := a.str(name)
	if s == "" {
		return 0
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		a.fail(reader.Invalid("%s: not a number: %q", name, s))
	}
	return n
}

func (a *args) ints(name string) []int {
	a.used[name] = true
	var out []int
	for _, v := range a.v[name] {
		for _, s := range strings.Split(v, ",") {
			if s = strings.TrimSpace(s); s == "" {
				continue
			}
			n, err := strconv.Atoi(s)
			if err != nil {
				a.fail(reader.Invalid("%s: not a number: %q", name, s))
			}
			out = append(out, n)
		}
	}
	return out
}

// done is the first error: a bad value, then a parameter not asked for.
func (a *args) done() error {
	if a.err != nil {
		return a.err
	}
	var unknown []string
	for k := range a.v {
		if !a.used[k] {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		return reader.Invalid("unknown parameter %s", strings.Join(unknown, ", "))
	}
	return nil
}

func pathInt32(r *http.Request, name string) (int32, error) {
	n, err := strconv.ParseInt(r.PathValue(name), 10, 32)
	if err != nil {
		return 0, reader.Invalid("%s: not a number: %q", name, r.PathValue(name))
	}
	return int32(n), nil
}

func pathInt(r *http.Request, name string) (int, error) {
	n, err := strconv.Atoi(r.PathValue(name))
	if err != nil {
		return 0, reader.Invalid("%s: not a number: %q", name, r.PathValue(name))
	}
	return n, nil
}

// knownHouses fails with ErrNotFound unless the collector polls every house.
func (a *API) knownHouses(ctx context.Context, houses ...int) error {
	known, err := a.Q.Houses(ctx)
	if err != nil {
		return err
	}
	for _, h := range houses {
		if !slices.Contains(known, h) {
			return reader.NotFound("house %d is not an auction house the collector polls; status lists them", h)
		}
	}
	return nil
}

// Register adds the endpoints to mux.
func (a *API) Register(mux *http.ServeMux) {
	a.route(mux, "GET /status", "status", func(r *http.Request) (any, error) {
		if err := newArgs(r).done(); err != nil {
			return nil, err
		}
		return a.Q.Status(r.Context())
	})
	a.route(mux, "GET /search/items", "search_items", func(r *http.Request) (any, error) {
		p := newArgs(r)
		in := query.SearchIn{Query: p.str("query"), Limit: p.int("limit")}
		if err := p.done(); err != nil {
			return nil, err
		}
		return a.Q.SearchItems(r.Context(), in)
	})
	a.route(mux, "GET /items/{id}", "item", func(r *http.Request) (any, error) {
		id, err := pathInt32(r, "id")
		if err != nil {
			return nil, err
		}
		if err := newArgs(r).done(); err != nil {
			return nil, err
		}
		return a.Q.Item(r.Context(), query.ItemIn{ItemID: id})
	})
	a.route(mux, "GET /houses/{house}/snapshots", "snapshots", func(r *http.Request) (any, error) {
		house, err := pathInt(r, "house")
		if err != nil {
			return nil, err
		}
		p := newArgs(r)
		in := query.SnapshotsIn{House: house, Kind: p.str("kind"), From: p.str("from"), To: p.str("to")}
		if err := p.done(); err != nil {
			return nil, err
		}
		if err := a.knownHouses(r.Context(), house); err != nil {
			return nil, err
		}
		return a.Q.Snapshots(r.Context(), in)
	})
	a.route(mux, "GET /houses/{house}/listings", "listings", func(r *http.Request) (any, error) {
		house, err := pathInt(r, "house")
		if err != nil {
			return nil, err
		}
		p := newArgs(r)
		item := p.int("item_id")
		in := query.ListingsIn{House: house, Kind: p.str("kind"), At: p.str("at"), Limit: p.int("limit")}
		if item != int(int32(item)) {
			p.fail(reader.Invalid("item_id: out of range"))
		}
		in.ItemID = int32(item)
		if err := p.done(); err != nil {
			return nil, err
		}
		if err := a.knownHouses(r.Context(), house); err != nil {
			return nil, err
		}
		return a.Q.Listings(r.Context(), in)
	})
	a.route(mux, "GET /items/{id}/listings", "item_listings", func(r *http.Request) (any, error) {
		id, err := pathInt32(r, "id")
		if err != nil {
			return nil, err
		}
		p := newArgs(r)
		in := query.ItemListingsIn{ItemID: id, Houses: p.ints("houses"), From: p.str("from"), To: p.str("to"),
			MaxRows: p.int("max_rows")}
		if err := p.done(); err != nil {
			return nil, err
		}
		if len(in.Houses) > 0 {
			if err := a.knownHouses(r.Context(), in.Houses...); err != nil {
				return nil, err
			}
		}
		return a.Q.ItemListings(r.Context(), in)
	})
}

func (a *API) route(mux *http.ServeMux, pattern, name string, h func(*http.Request) (any, error)) {
	mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		out, err := h(r)
		code := http.StatusOK
		switch {
		case err == nil:
		case errors.Is(err, reader.ErrInvalid):
			code = http.StatusBadRequest
		case errors.Is(err, reader.ErrNotFound):
			code = http.StatusNotFound
		default:
			code = http.StatusInternalServerError
			if a.Log != nil {
				a.Log.Error("request failed", "route", name, "url", r.URL.String(), "error", err)
			}
		}
		if err != nil {
			out = map[string]string{"error": err.Error()}
		}
		b, merr := json.Marshal(out)
		if merr != nil {
			code, b = http.StatusInternalServerError, []byte(fmt.Sprintf(`{"error":%q}`, merr.Error()))
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write(b)
		if a.Metrics != nil {
			a.Metrics.requests.WithLabelValues(name, strconv.Itoa(code)).Inc()
			a.Metrics.duration.WithLabelValues(name).Observe(time.Since(start).Seconds())
		}
	})
}
