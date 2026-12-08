// Package api serves the current forever-db version from memory, as
// read-only JSON, joined with the wow-ah collector's crafting recipes.
//
// The Loader polls the game data store's current.json and the recipe
// store's recipes/ listing; when either changes it loads the new data next
// to the old, builds a new Index and swaps it in atomically. A failed load
// keeps the old Index.
//
// Endpoints (GET):
//
//	/items/{id}    details, sources (drops, vendors, quest rewards, crafted by),
//	               uses (reagent in, quest objective), what a recipe item teaches
//	/npcs/{id}     details, zones and spawns, what it sells and drops, quests
//	/quests/{id}   level, givers, enders, objectives, rewards
//	/zones/{id}    an area: parent, sub-zones, notable NPCs, quests
//	/recipes/{id}  a Battle.net crafting recipe: reagents, crafted item, the recipe
//	               items teaching it and where they come from
//	/search?q=&kind=item|npc|quest|zone
//	/status        version, age, counts, the syncer's last state
//
// Every list is capped (?limit=, default DefaultLimit, at most MaxLimit;
// nested lists smaller) and says its total and whether it was truncated.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"homelab/wow-gamedata/internal/blob"
	"homelab/wow-gamedata/internal/syncer"
)

const (
	DefaultLimit = 50
	MaxLimit     = 500
	// MinQuery is the shortest search string.
	MinQuery = 2
)

// Loader keeps the Index current.
type Loader struct {
	Game    blob.Store // the wow-gamedata bucket
	Recipes blob.Store // the wow-ah bucket (recipes/)
	Log     *slog.Logger
	Metrics *Metrics

	idx    atomic.Pointer[Index]
	status atomic.Pointer[state]

	// Owned by Refresh (one caller at a time).
	game    *Game
	recipes *Recipes
}

// state is what /status shows of the loader and the syncer.
type state struct {
	Syncer       *syncer.Status
	GameError    string
	RecipesError string
	CheckedAt    time.Time
}

// Index returns the Index being served, or nil before the first load.
func (l *Loader) Index() *Index { return l.idx.Load() }

// Refresh loads whatever changed. Errors are kept for /status; the old data
// stays in use.
func (l *Loader) Refresh(ctx context.Context) error {
	st := &state{CheckedAt: time.Now().UTC()}
	var gameErr, recErr error
	changed := false

	var cur syncer.Current
	switch b, err := l.Game.Get(ctx, syncer.CurrentKey); {
	case errors.Is(err, blob.ErrNotFound):
		// No version yet: the syncer has not switched to one.
	case err != nil:
		gameErr = err
	default:
		if err := json.Unmarshal(b, &cur); err != nil {
			gameErr = err
		} else if l.game == nil || l.game.Version != cur.Version {
			start := time.Now()
			g, err := LoadGame(ctx, l.Game, &cur)
			if err != nil {
				gameErr = err
			} else {
				l.game, changed = g, true
				l.Metrics.loaded("game", time.Since(start))
				l.Log.Info("loaded game data", "version", g.Version, "items", len(g.Items), "npcs", len(g.NPCs),
					"quests", len(g.Quests), "seconds", time.Since(start).Seconds())
			}
		}
	}

	if keys, err := RecipeKeys(ctx, l.Recipes); err != nil {
		recErr = err
	} else if l.recipes == nil || !slices.Equal(keys, l.recipes.Keys) {
		start := time.Now()
		rs, err := LoadRecipes(ctx, l.Recipes, keys)
		if err != nil {
			recErr = err
		} else {
			l.recipes, changed = rs, true
			l.Metrics.loaded("recipes", time.Since(start))
			l.Log.Info("loaded recipes", "files", len(keys), "recipes", len(rs.List))
		}
	}

	if b, err := l.Game.Get(ctx, syncer.StatusKey); err == nil {
		var s syncer.Status
		if json.Unmarshal(b, &s) == nil {
			s.Tables = nil // current.json's counts are in /status already
			st.Syncer = &s
		}
	}
	if gameErr != nil {
		st.GameError = gameErr.Error()
		l.Metrics.failed("game")
		l.Log.Error("loading game data", "error", gameErr)
	}
	if recErr != nil {
		st.RecipesError = recErr.Error()
		l.Metrics.failed("recipes")
		l.Log.Error("loading recipes", "error", recErr)
	}
	if changed && l.game != nil {
		ix := NewIndex(l.game, l.recipes)
		l.idx.Store(ix)
		l.Metrics.serving(ix)
		// The load's garbage (decoded Parquet, the previous Index) is large
		// next to what is kept; hand it back now.
		debug.FreeOSMemory()
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		l.Log.Info("serving", "version", ix.Version, "recipes", len(ix.Recipes.List), "recipe_items", ix.join.items,
			"recipe_items_matched", ix.join.matched, "heap_inuse_mb", ms.HeapInuse>>20, "sys_mb", ms.Sys>>20)
	}
	l.status.Store(st)
	return errors.Join(gameErr, recErr)
}

// Run refreshes every interval until ctx ends.
func (l *Loader) Run(ctx context.Context, interval time.Duration) {
	for {
		_ = l.Refresh(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

// Metrics are the API's Prometheus metrics, prefixed wowgd_api_.
type Metrics struct {
	requests  *prometheus.CounterVec
	loads     *prometheus.CounterVec
	failures  *prometheus.CounterVec
	loadTime  *prometheus.GaugeVec
	published prometheus.Gauge
	recipes   prometheus.Gauge
	matched   *prometheus.GaugeVec
}

// NewMetrics registers on reg (nil: a private registry, for tests).
func NewMetrics(reg prometheus.Registerer) *Metrics {
	if reg == nil {
		reg = prometheus.NewRegistry()
	}
	m := &Metrics{
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "wowgd_api_requests_total",
			Help: "API requests by route and HTTP status."}, []string{"route", "code"}),
		loads: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "wowgd_api_loads_total",
			Help: "Successful loads by what was loaded (game, recipes)."}, []string{"what"}),
		failures: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "wowgd_api_load_failures_total",
			Help: "Failed loads by what was loaded (game, recipes); the old data stays in use."}, []string{"what"}),
		loadTime: prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "wowgd_api_load_duration_seconds",
			Help: "How long the last successful load took."}, []string{"what"}),
		published: prometheus.NewGauge(prometheus.GaugeOpts{Name: "wowgd_api_version_published_seconds",
			Help: "published_at of the version the API serves, Unix seconds."}),
		recipes: prometheus.NewGauge(prometheus.GaugeOpts{Name: "wowgd_api_recipes",
			Help: "Recipes the API serves."}),
		matched: prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "wowgd_api_recipe_items",
			Help: "Profession recipe items in the version served, by whether the join found their Battle.net recipe."}, []string{"matched"}),
	}
	reg.MustRegister(m.requests, m.loads, m.failures, m.loadTime, m.published, m.recipes, m.matched)
	return m
}

func (m *Metrics) loaded(what string, d time.Duration) {
	if m != nil {
		m.loads.WithLabelValues(what).Inc()
		m.loadTime.WithLabelValues(what).Set(d.Seconds())
	}
}

func (m *Metrics) failed(what string) {
	if m != nil {
		m.failures.WithLabelValues(what).Inc()
	}
}

func (m *Metrics) serving(ix *Index) {
	if m == nil {
		return
	}
	m.published.Set(float64(ix.PublishedAt.Unix()))
	m.recipes.Set(float64(len(ix.Recipes.List)))
	m.matched.WithLabelValues("true").Set(float64(ix.join.matched))
	m.matched.WithLabelValues("false").Set(float64(ix.join.items - ix.join.matched))
}

// Register adds the endpoints to mux.
func (l *Loader) Register(mux *http.ServeMux) {
	route := func(pattern, name string, h func(*Index, *http.Request) (any, int, string)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			ix := l.Index()
			var (
				body any
				code int
				msg  string
			)
			if ix == nil {
				code, msg = http.StatusServiceUnavailable, "no version loaded yet"
			} else {
				body, code, msg = h(ix, r)
			}
			if msg != "" {
				body = map[string]string{"error": msg}
			}
			if l.Metrics != nil {
				l.Metrics.requests.WithLabelValues(name, strconv.Itoa(code)).Inc()
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(body)
		})
	}
	byID := func(name string, f func(*Index, int32, int) any) func(*Index, *http.Request) (any, int, string) {
		return func(ix *Index, r *http.Request) (any, int, string) {
			id, err := strconv.ParseInt(r.PathValue("id"), 10, 32)
			if err != nil {
				return nil, http.StatusBadRequest, "id: not a number"
			}
			limit, err := limitOf(r)
			if err != nil {
				return nil, http.StatusBadRequest, err.Error()
			}
			out := f(ix, int32(id), limit)
			if out == nil {
				return nil, http.StatusNotFound, name + " " + r.PathValue("id") + " not found"
			}
			return out, http.StatusOK, ""
		}
	}
	// Each returns a typed nil pointer as an untyped nil, for the 404.
	route("GET /items/{id}", "items", byID("item", func(ix *Index, id int32, n int) any {
		if o := ix.ItemOut(id, n); o != nil {
			return o
		}
		return nil
	}))
	route("GET /npcs/{id}", "npcs", byID("npc", func(ix *Index, id int32, n int) any {
		if o := ix.NPCOut(id, n); o != nil {
			return o
		}
		return nil
	}))
	route("GET /recipes/{id}", "recipes", byID("recipe", func(ix *Index, id int32, _ int) any {
		if o := ix.RecipeByID(id); o != nil {
			return o
		}
		return nil
	}))
	route("GET /quests/{id}", "quests", byID("quest", func(ix *Index, id int32, _ int) any {
		if o := ix.QuestOut(id); o != nil {
			return o
		}
		return nil
	}))
	route("GET /zones/{id}", "zones", byID("zone", func(ix *Index, id int32, n int) any {
		if o := ix.ZoneOut(id, n); o != nil {
			return o
		}
		return nil
	}))
	route("GET /search", "search", func(ix *Index, r *http.Request) (any, int, string) {
		q, kind := r.URL.Query().Get("q"), r.URL.Query().Get("kind")
		switch kind {
		case "", "item", "npc", "quest", "zone":
		default:
			return nil, http.StatusBadRequest, "kind: one of item, npc, quest, zone"
		}
		if len([]rune(q)) < MinQuery {
			return nil, http.StatusBadRequest, "q: at least " + strconv.Itoa(MinQuery) + " characters"
		}
		limit, err := limitOf(r)
		if err != nil {
			return nil, http.StatusBadRequest, err.Error()
		}
		return struct {
			Version string `json:"version"`
			List[SearchHit]
		}{ix.Version, ix.Search(q, kind, limit)}, http.StatusOK, ""
	})
	route("GET /status", "status", func(ix *Index, _ *http.Request) (any, int, string) {
		return l.statusOut(ix), http.StatusOK, ""
	})
}

func limitOf(r *http.Request) (int, error) {
	s := r.URL.Query().Get("limit")
	if s == "" {
		return DefaultLimit, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > MaxLimit {
		return 0, errors.New("limit: 1 to " + strconv.Itoa(MaxLimit))
	}
	return n, nil
}

type StatusOut struct {
	Version     string    `json:"version"`
	Build       string    `json:"build"`
	PublishedAt time.Time `json:"published_at"`
	AgeSeconds  int64     `json:"age_seconds"` // since published_at
	LoadedAt    time.Time `json:"loaded_at"`
	Counts      struct {
		Items              int `json:"items"`
		NPCs               int `json:"npcs"`
		Objects            int `json:"objects"`
		Quests             int `json:"quests"`
		Zones              int `json:"zones"` // areas, sub-zones included
		Drops              int `json:"drops"`
		Spawns             int `json:"spawns"`
		Recipes            int `json:"recipes"`
		RecipeItems        int `json:"recipe_items"`         // items teaching a profession spell
		RecipeItemsMatched int `json:"recipe_items_matched"` // of those, joined to a Battle.net recipe
	} `json:"counts"`
	Recipes struct {
		Files    int       `json:"files"`
		Newest   string    `json:"newest_file,omitempty"`
		LoadedAt time.Time `json:"loaded_at,omitzero"`
	} `json:"recipes"`
	Rows         map[string]int `json:"rows"` // read per table
	CheckedAt    time.Time      `json:"checked_at"`
	GameError    string         `json:"game_error,omitempty"`
	RecipesError string         `json:"recipes_error,omitempty"`
	Syncer       *syncer.Status `json:"syncer,omitempty"`
}

func (l *Loader) statusOut(ix *Index) *StatusOut {
	o := &StatusOut{Version: ix.Version, Build: ix.Build, PublishedAt: ix.PublishedAt,
		AgeSeconds: int64(time.Since(ix.PublishedAt).Seconds()), LoadedAt: ix.LoadedAt, Rows: ix.Rows}
	c := &o.Counts
	c.Items, c.NPCs, c.Objects, c.Quests, c.Zones = len(ix.Items), len(ix.NPCs), len(ix.Objects), len(ix.Quests), len(ix.Areas)
	for _, d := range ix.drops {
		c.Drops += len(d)
	}
	for _, s := range ix.spawns {
		c.Spawns += len(s)
	}
	c.Recipes, c.RecipeItems, c.RecipeItemsMatched = len(ix.Recipes.List), ix.join.items, ix.join.matched
	o.Recipes.Files, o.Recipes.LoadedAt = len(ix.Recipes.Keys), ix.Recipes.LoadedAt
	if n := len(ix.Recipes.Keys); n > 0 {
		o.Recipes.Newest = ix.Recipes.Keys[n-1]
	}
	if st := l.status.Load(); st != nil {
		o.CheckedAt, o.GameError, o.RecipesError, o.Syncer = st.CheckedAt, st.GameError, st.RecipesError, st.Syncer
	}
	return o
}
