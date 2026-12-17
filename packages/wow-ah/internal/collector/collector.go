// Package collector saves every WoW Forever auction house snapshot of a
// region, the details of every item listed, and every crafting recipe, into
// a blob store (ait nix-kgIKT.2, nix-QXYA4.3).
//
// Polling. Blizzard publishes each house about hourly (Last-Modified moves
// by an hour, at the same second each time) and serves only the latest
// snapshot, so a missed one is gone. Every cycle (5 minutes by default) asks
// for every house and kind with If-Modified-Since; an unchanged one is an
// empty 304, so a round of all US houses is ~30 cheap requests. A house
// whose Last-Modified has not moved for StaleAfter is reported stale.
//
// Items. Item details are republished in bulk with each client build, and
// the static namespace names the build (static-1.60.1_70399-forever-us).
// Once an hour one item is fetched to read the namespace; when it changes,
// every known item is rechecked with If-Modified-Since. If no full recheck
// has happened for 30 days, one runs anyway. New items are looked up as they
// first appear in a snapshot.
//
// Recipes. When the static namespace differs from the last complete recipe
// crawl's, or no crawl has finished yet, every recipe is fetched again: the
// profession index, each profession, each skill tier, then each recipe the
// tiers list (about 2,490 requests). The requests are unconditional, so each
// crawl stores the whole set under its namespace. The crawl is a queue kept
// in the state, so a restart resumes it from the last saved cycle.
//
// Item lookups and the recipe crawl are the slow lane: together at most
// ItemsPerCycle requests a cycle, items first, paced at ItemRate per second,
// after the snapshot polls.
//
// Every request goes through the shared rate limiter (bnet.Client). A 429
// ends the cycle; the shared backoff holds every caller off.
//
// Nothing stored is ever overwritten or deleted, except the collector's own
// state.json and status.json.
package collector

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"time"

	"homelab/wow-ah/internal/blob"
	"homelab/wow-ah/internal/bnet"
	"homelab/wow-ah/internal/items"
	"homelab/wow-ah/internal/snapshot"
)

const (
	StateKey  = "state/collector.json"
	StatusKey = "status.json"
)

// State is what the collector remembers between cycles and restarts.
type State struct {
	Houses             []bnet.House `json:"houses"`
	HousesLastModified time.Time    `json:"houses_last_modified"`
	HousesCheckedAt    time.Time    `json:"houses_checked_at"`
	// Last Last-Modified stored, per "<house>/<kind>".
	Snapshots map[string]time.Time `json:"snapshots"`

	Items            map[int32]*ItemState `json:"items"`
	ItemsVersion     string               `json:"items_version"` // static namespace of the last full recheck
	LastFullRefresh  time.Time            `json:"last_full_refresh"`
	RefreshStarted   time.Time            `json:"refresh_started"` // non-zero while a full recheck runs
	RefreshVersion   string               `json:"refresh_version"`
	VersionCheckedAt time.Time            `json:"version_checked_at"`
	// The static namespace the last version probe saw.
	StaticNamespace string `json:"static_namespace"`

	Recipes RecipeState `json:"recipes"`

	// The bucket's total size, measured once a day (SizeInterval).
	BucketBytes      int64     `json:"bucket_bytes"`
	BucketMeasuredAt time.Time `json:"bucket_measured_at"`
}

type ItemState struct {
	LastModified time.Time `json:"lm"`
	Namespace    string    `json:"ns"`
	CheckedAt    time.Time `json:"checked"`
	Missing      bool      `json:"missing,omitempty"`
}

func newState() *State {
	return &State{Snapshots: map[string]time.Time{}, Items: map[int32]*ItemState{}}
}

type Collector struct {
	API  *bnet.Client
	Blob blob.Store
	Log  *slog.Logger
	// Usage reports the shared limiter's last-hour count (status only).
	Usage func(ctx context.Context) (int64, error)
	Now   func() time.Time

	StaleAfter      time.Duration // default 2 h
	ItemRate        float64       // item lookups per second, default 3
	ItemsPerCycle   int           // item lookups plus recipe crawl requests, default 600
	ProbeItem       int32         // item read for the static namespace, default 6948 (Hearthstone)
	VersionInterval time.Duration // default 1 h
	Backstop        time.Duration // full recheck if none for this long, default 30 days
	HousesInterval  time.Duration // house index recheck, default 1 h
	SizeInterval    time.Duration // bucket size measurement, default 24 h

	Metrics *Metrics

	st   *State
	slow *pacer // this cycle's item lookups and recipe crawl
}

func (c *Collector) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

func (c *Collector) defaults() {
	if c.StaleAfter == 0 {
		c.StaleAfter = 2 * time.Hour
	}
	if c.ItemRate == 0 {
		c.ItemRate = 3
	}
	if c.ItemsPerCycle == 0 {
		c.ItemsPerCycle = 600
	}
	if c.ProbeItem == 0 {
		c.ProbeItem = 6948
	}
	if c.VersionInterval == 0 {
		c.VersionInterval = time.Hour
	}
	if c.Backstop == 0 {
		c.Backstop = 30 * 24 * time.Hour
	}
	if c.HousesInterval == 0 {
		c.HousesInterval = time.Hour
	}
	if c.SizeInterval == 0 {
		c.SizeInterval = 24 * time.Hour
	}
	if c.Log == nil {
		c.Log = slog.Default()
	}
	if c.Metrics == nil {
		c.Metrics = NewMetrics(nil)
	}
}

func (c *Collector) load(ctx context.Context) error {
	if c.st != nil {
		return nil
	}
	b, err := c.Blob.Get(ctx, StateKey)
	if errors.Is(err, blob.ErrNotFound) {
		c.st = newState()
		return nil
	}
	if err != nil {
		return fmt.Errorf("load state: %w", err)
	}
	st := newState()
	if err := json.Unmarshal(b, st); err != nil {
		return fmt.Errorf("load state: %w", err)
	}
	if st.Snapshots == nil {
		st.Snapshots = map[string]time.Time{}
	}
	if st.Items == nil {
		st.Items = map[int32]*ItemState{}
	}
	if st.StaticNamespace == "" {
		// State from before the field existed: the items' version is the
		// newest namespace seen.
		st.StaticNamespace = cmp.Or(st.RefreshVersion, st.ItemsVersion)
	}
	c.st = st
	return nil
}

func (c *Collector) save(ctx context.Context) error {
	b, err := json.Marshal(c.st)
	if err != nil {
		return err
	}
	return c.Blob.Put(ctx, StateKey, b, "application/json")
}

// Cycle is one round: house index, every house and kind, item lookups,
// status. It returns the first error that stopped it (a 429, the blob
// store); per-house errors are logged and counted, and the round goes on.
func (c *Collector) Cycle(ctx context.Context) error {
	c.defaults()
	if err := c.load(ctx); err != nil {
		return err
	}
	err := c.cycle(ctx)
	if serr := c.save(ctx); serr != nil && err == nil {
		err = fmt.Errorf("save state: %w", serr)
	}
	if serr := c.writeStatus(ctx, err); serr != nil && err == nil {
		err = fmt.Errorf("write status: %w", serr)
	}
	c.Metrics.observe(c, err)
	return err
}

func (c *Collector) cycle(ctx context.Context) error {
	if err := c.refreshHouses(ctx); err != nil {
		return err
	}
	for _, h := range c.st.Houses {
		for _, kind := range snapshot.Kinds {
			if err := c.poll(ctx, h.ID, kind); err != nil {
				if fatal(err) {
					return err
				}
				c.Metrics.pollErrors.WithLabelValues(strconv.Itoa(h.ID), kind).Inc()
				c.Log.Error("poll failed", "house", h.ID, "kind", kind, "error", err)
			}
		}
	}
	c.slow = &pacer{every: time.Duration(float64(time.Second) / c.ItemRate)}
	used, err := c.refreshItems(ctx)
	if err != nil {
		return err
	}
	if err := c.refreshRecipes(ctx, c.ItemsPerCycle-used); err != nil {
		return err
	}
	c.measure(ctx)
	return nil
}

// measure sums the bucket once per SizeInterval; a failure is logged and
// retried next cycle, and never fails the cycle.
func (c *Collector) measure(ctx context.Context) {
	if !c.st.BucketMeasuredAt.IsZero() && c.now().Sub(c.st.BucketMeasuredAt) < c.SizeInterval {
		return
	}
	n, err := c.Blob.Size(ctx)
	if err != nil {
		c.Log.Error("measuring the bucket failed", "error", err)
		return
	}
	c.st.BucketBytes, c.st.BucketMeasuredAt = n, c.now()
	c.Log.Info("bucket size", "bytes", n)
}

// fatal errors end the cycle: a 429 (everyone is backing off) or a
// cancelled context.
func fatal(err error) bool {
	return errors.Is(err, bnet.ErrRateLimited) || errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded)
}

func (c *Collector) refreshHouses(ctx context.Context) error {
	if len(c.st.Houses) > 0 && c.now().Sub(c.st.HousesCheckedAt) < c.HousesInterval {
		return nil
	}
	resp, err := c.API.Get(ctx, "index", "/data/wow/ruleset/1/auctions/", c.API.DynamicNamespace(), c.st.HousesLastModified)
	if err != nil {
		if len(c.st.Houses) > 0 && !fatal(err) {
			c.Log.Error("house index failed; using the last one", "error", err)
			return nil
		}
		return fmt.Errorf("house index: %w", err)
	}
	c.st.HousesCheckedAt = c.now()
	switch resp.Status {
	case http.StatusNotModified:
		return nil
	case http.StatusNotFound:
		return errors.New("house index: 404")
	}
	houses, err := bnet.ParseHouses(resp.Body)
	if err != nil {
		return err
	}
	if len(houses) == 0 {
		return errors.New("house index: no houses")
	}
	if !slices.Equal(houses, c.st.Houses) {
		c.Log.Info("house index", "houses", len(houses))
	}
	c.st.Houses = houses
	c.st.HousesLastModified = resp.LastModified
	return nil
}

func snapKey(house int, kind string) string { return strconv.Itoa(house) + "/" + kind }

func (c *Collector) poll(ctx context.Context, house int, kind string) error {
	path := "/data/wow/ruleset/1/auctions/" + strconv.Itoa(house)
	if kind == snapshot.Commodities {
		path += "/commodities"
	}
	last := c.st.Snapshots[snapKey(house, kind)]
	resp, err := c.API.Get(ctx, kind, path, c.API.DynamicNamespace(), last)
	if err != nil {
		return err
	}
	switch resp.Status {
	case http.StatusNotModified:
		return nil
	case http.StatusNotFound:
		return errors.New("404")
	}
	lm := resp.LastModified
	if lm.IsZero() {
		return errors.New("no Last-Modified; cannot name the snapshot")
	}
	if !last.IsZero() && !lm.After(last) {
		return nil // the same snapshot again despite If-Modified-Since
	}
	if err := c.store(ctx, house, kind, lm, resp.Body); err != nil {
		return err
	}
	c.st.Snapshots[snapKey(house, kind)] = lm
	// Save after each snapshot, so a crash never refetches stored ones.
	if err := c.save(ctx); err != nil {
		return fmt.Errorf("save state: %w", err)
	}
	return nil
}

// store writes the raw response and its Parquet table, skipping either if it
// already exists (a restart that lost state, or a crash between the two).
func (c *Collector) store(ctx context.Context, house int, kind string, lm time.Time, body []byte) error {
	listings, err := snapshot.Parse(body, kind, lm)
	if err != nil {
		return err
	}
	rawKey := snapshot.RawKey(house, kind, lm)
	if ok, err := c.Blob.Exists(ctx, rawKey); err != nil {
		return err
	} else if !ok {
		if err := c.Blob.Put(ctx, rawKey, snapshot.Zstd(body), "application/zstd"); err != nil {
			return err
		}
	}
	lkey := snapshot.ListingsKey(house, kind, lm)
	if ok, err := c.Blob.Exists(ctx, lkey); err != nil {
		return err
	} else if !ok {
		pq, err := snapshot.Parquet(listings)
		if err != nil {
			return fmt.Errorf("parquet: %w", err)
		}
		if err := c.Blob.Put(ctx, lkey, pq, "application/vnd.apache.parquet"); err != nil {
			return err
		}
	}
	for id := range snapshot.ItemIDs(listings) {
		if _, ok := c.st.Items[id]; !ok {
			c.st.Items[id] = &ItemState{}
		}
	}
	c.Metrics.snapshots.WithLabelValues(strconv.Itoa(house), kind).Inc()
	c.Log.Info("snapshot", "house", house, "kind", kind, "last_modified", lm, "listings", len(listings), "bytes", len(body))
	return nil
}

func (c *Collector) pending() []int32 {
	var out []int32
	for id, it := range c.st.Items {
		if it.CheckedAt.IsZero() || (!c.st.RefreshStarted.IsZero() && it.CheckedAt.Before(c.st.RefreshStarted)) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

func itemPath(id int32) string { return "/data/wow/item/" + strconv.Itoa(int(id)) }

// refreshItems runs the version probe and item lookups, and returns how many
// requests they made.
func (c *Collector) refreshItems(ctx context.Context) (int, error) {
	now := c.now()
	used := 0
	if now.Sub(c.st.VersionCheckedAt) >= c.VersionInterval {
		resp, err := c.API.Get(ctx, "item", itemPath(c.ProbeItem), c.API.StaticNamespace(), time.Time{})
		used++
		if err != nil {
			return used, fmt.Errorf("item version probe: %w", err)
		}
		c.st.VersionCheckedAt = now
		ns := resp.Namespace
		if ns != "" {
			c.st.StaticNamespace = ns
		}
		switch {
		case ns == "":
			c.Log.Warn("item version probe: no battlenet-namespace header", "item", c.ProbeItem, "status", resp.Status)
		case ns != c.st.ItemsVersion && ns != c.st.RefreshVersion:
			c.Log.Info("item data version changed; rechecking every item", "from", c.st.ItemsVersion, "to", ns)
			c.st.RefreshStarted, c.st.RefreshVersion = now, ns
		}
	}
	if c.st.RefreshStarted.IsZero() && !c.st.LastFullRefresh.IsZero() && now.Sub(c.st.LastFullRefresh) >= c.Backstop {
		c.Log.Info("no full item recheck for the backstop period; rechecking every item", "last", c.st.LastFullRefresh)
		c.st.RefreshStarted, c.st.RefreshVersion = now, c.st.ItemsVersion
	}

	pend := c.pending()
	if n := max(c.ItemsPerCycle-used, 0); len(pend) > n {
		pend = pend[:n]
	}
	var records []items.Record
	var err error
	for _, id := range pend {
		if err = c.slow.wait(ctx); err != nil {
			break
		}
		used++
		var rec *items.Record
		if rec, err = c.checkItem(ctx, id); err != nil {
			if fatal(err) {
				break
			}
			c.Log.Error("item lookup failed", "item", id, "error", err)
			err = nil
			continue
		}
		if rec != nil {
			records = append(records, *rec)
		}
	}
	if len(records) > 0 {
		pq, perr := snapshot.Parquet(records)
		if perr == nil {
			perr = c.Blob.Put(ctx, items.Key(c.now()), pq, "application/vnd.apache.parquet")
		}
		if perr != nil {
			// The records are lost, but their state says checked: forget
			// those so they are looked up again.
			for _, r := range records {
				if it := c.st.Items[r.ItemID]; it != nil {
					it.CheckedAt = time.Time{}
				}
			}
			return used, fmt.Errorf("item records: %w", perr)
		}
		c.Log.Info("item records", "count", len(records))
	}
	if err != nil {
		return used, err
	}
	if !c.st.RefreshStarted.IsZero() && len(c.pending()) == 0 {
		c.st.LastFullRefresh, c.st.ItemsVersion = c.st.RefreshStarted, c.st.RefreshVersion
		c.st.RefreshStarted, c.st.RefreshVersion = time.Time{}, ""
		c.Log.Info("full item recheck done", "version", c.st.ItemsVersion)
	}
	return used, nil
}

// checkItem looks one item up, conditionally if it was seen before. It
// returns a record when the item is new or changed.
func (c *Collector) checkItem(ctx context.Context, id int32) (*items.Record, error) {
	it := c.st.Items[id]
	resp, err := c.API.Get(ctx, "item", itemPath(id), c.API.StaticNamespace(), it.LastModified)
	if err != nil {
		return nil, err
	}
	now := c.now()
	switch resp.Status {
	case http.StatusNotModified:
		it.CheckedAt = now
		return nil, nil
	case http.StatusNotFound:
		it.CheckedAt, it.Missing = now, true
		return nil, nil
	}
	rec, err := items.Parse(resp.Body, resp.Namespace, resp.LastModified, now)
	if err != nil {
		return nil, err
	}
	if !it.LastModified.IsZero() && it.Namespace != "" && it.Namespace == resp.Namespace {
		// Changed within one build: the case the 30-day backstop exists
		// for. Logged so we learn whether it ever happens.
		c.Metrics.itemsChangedSameVersion.Inc()
		c.Log.Warn("item changed without a data version change", "item", id, "namespace", resp.Namespace,
			"was", it.LastModified, "now", resp.LastModified)
	}
	it.LastModified, it.Namespace, it.CheckedAt, it.Missing = resp.LastModified, resp.Namespace, now, false
	return &rec, nil
}

// Status is status.json: what an operator (or the MCP server) needs to see
// whether collection is healthy.
type Status struct {
	Updated          time.Time     `json:"updated"`
	OK               bool          `json:"ok"`
	Error            string        `json:"error,omitempty"`
	RequestsLastHour *int64        `json:"requests_last_hour,omitempty"` // every caller, from the shared limiter
	BucketBytes      int64         `json:"bucket_bytes"`
	BucketMeasuredAt time.Time     `json:"bucket_measured_at"`
	Houses           []HouseStatus `json:"houses"`
	Stale            []string      `json:"stale"` // "<house>/<kind>" not updated for StaleAfter
	Items            ItemsStatus   `json:"items"`
	Recipes          RecipesStatus `json:"recipes"`
}

type HouseStatus struct {
	ID          int        `json:"id"`
	Name        string     `json:"name"`
	Auctions    *time.Time `json:"auctions_last_modified"`
	Commodities *time.Time `json:"commodities_last_modified"`
}

type ItemsStatus struct {
	Known           int       `json:"known"`
	Pending         int       `json:"pending"`
	Version         string    `json:"version"`
	LastFullRefresh time.Time `json:"last_full_refresh"`
	RefreshRunning  bool      `json:"refresh_running"`
}

type RecipesStatus struct {
	Version      string    `json:"version"`    // static namespace of the last complete crawl
	Count        int       `json:"count"`      // recipes it stored
	LastCrawl    time.Time `json:"last_crawl"` // when it finished
	CrawlRunning bool      `json:"crawl_running"`
	CrawlVersion string    `json:"crawl_version,omitempty"`
	CrawlStored  int       `json:"crawl_stored,omitempty"` // recipes stored so far by the running crawl
	Pending      int       `json:"pending"`                // crawl requests left
}

func (c *Collector) stale() []string {
	out := []string{}
	now := c.now()
	for _, h := range c.st.Houses {
		for _, kind := range snapshot.Kinds {
			if t, ok := c.st.Snapshots[snapKey(h.ID, kind)]; !ok || now.Sub(t) > c.StaleAfter {
				out = append(out, snapKey(h.ID, kind))
			}
		}
	}
	return out
}

func (c *Collector) status(ctx context.Context, cycleErr error) Status {
	s := Status{Updated: c.now(), OK: cycleErr == nil, Stale: c.stale(), BucketBytes: c.st.BucketBytes, BucketMeasuredAt: c.st.BucketMeasuredAt}
	if cycleErr != nil {
		s.Error = cycleErr.Error()
	}
	if c.Usage != nil {
		if n, err := c.Usage(ctx); err == nil {
			s.RequestsLastHour = &n
		}
	}
	for _, h := range c.st.Houses {
		hs := HouseStatus{ID: h.ID, Name: h.Name}
		if t, ok := c.st.Snapshots[snapKey(h.ID, snapshot.Auctions)]; ok {
			hs.Auctions = &t
		}
		if t, ok := c.st.Snapshots[snapKey(h.ID, snapshot.Commodities)]; ok {
			hs.Commodities = &t
		}
		s.Houses = append(s.Houses, hs)
	}
	s.Items = ItemsStatus{Known: len(c.st.Items), Pending: len(c.pending()), Version: c.st.ItemsVersion,
		LastFullRefresh: c.st.LastFullRefresh, RefreshRunning: !c.st.RefreshStarted.IsZero()}
	r := c.st.Recipes
	s.Recipes = RecipesStatus{Version: r.Version, Count: r.Count, LastCrawl: r.LastCrawl, CrawlRunning: r.CrawlVersion != "",
		CrawlVersion: r.CrawlVersion, CrawlStored: r.CrawlStored, Pending: len(r.Queue)}
	return s
}

func (c *Collector) writeStatus(ctx context.Context, cycleErr error) error {
	b, err := json.MarshalIndent(c.status(ctx, cycleErr), "", "  ")
	if err != nil {
		return err
	}
	return c.Blob.Put(ctx, StatusKey, b, "application/json")
}

// Run cycles every interval until ctx ends, starting at once.
func (c *Collector) Run(ctx context.Context, interval time.Duration) {
	for {
		start := time.Now()
		if err := c.Cycle(ctx); err != nil && ctx.Err() == nil {
			c.Log.Error("cycle failed", "error", err)
		}
		wait := interval - time.Since(start)
		if wait < 0 {
			wait = 0
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}
