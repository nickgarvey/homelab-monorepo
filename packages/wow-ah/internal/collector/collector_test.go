package collector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"homelab/wow-ah/internal/blob"
	"homelab/wow-ah/internal/bnet"
	"homelab/wow-ah/internal/items"
	"homelab/wow-ah/internal/snapshot"
)

var t0 = time.Date(2026, 11, 29, 6, 0, 0, 0, time.UTC)

type item struct {
	lm   time.Time
	ns   string
	name string
}

// fakeAPI is a Battle.net that serves two houses, honours
// If-Modified-Since, and can be told to answer 429.
type fakeAPI struct {
	mu       sync.Mutex
	snaps    map[string]time.Time // "<house>/<kind>" -> Last-Modified
	items    map[int]*item
	tooMany  map[string]bool // path -> answer 429
	broken   map[string]bool // path -> answer 500
	requests []string        // "METHOD path ims=<bool>"
}

func newFakeAPI() *fakeAPI {
	f := &fakeAPI{snaps: map[string]time.Time{}, items: map[int]*item{}, tooMany: map[string]bool{}, broken: map[string]bool{}}
	for _, h := range []int{110, 116} {
		f.snaps[fmt.Sprintf("%d/auctions", h)] = t0.Add(-34 * time.Minute)
		f.snaps[fmt.Sprintf("%d/commodities", h)] = t0.Add(-34 * time.Minute)
	}
	ns := "static-1.60.1_70399-forever-us"
	for _, id := range []int{6948, 3240, 2605, 9851} {
		f.items[id] = &item{lm: t0.Add(-5 * 24 * time.Hour), ns: ns, name: fmt.Sprintf("Item %d", id)}
	}
	return f
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ims := r.Header.Get("If-Modified-Since")
	f.requests = append(f.requests, fmt.Sprintf("%s %s ims=%v", r.Method, r.URL.Path, ims != ""))
	if f.tooMany[r.URL.Path] {
		w.Header().Set("Retry-After", "90")
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	if f.broken[r.URL.Path] {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if r.URL.Path == "/token" {
		_, _ = w.Write([]byte(`{"access_token":"tok","expires_in":86400}`))
		return
	}
	if r.Header.Get("Authorization") != "Bearer tok" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	serve := func(lm time.Time, ns string, body string) {
		w.Header().Set("Last-Modified", lm.Format(http.TimeFormat))
		w.Header().Set("Battlenet-Namespace", ns)
		if t, err := http.ParseTime(ims); err == nil && !lm.After(t) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write([]byte(body))
	}
	p := r.URL.Path
	switch {
	case p == "/data/wow/ruleset/1/auctions/":
		serve(t0.Add(-24*time.Hour), "dynamic-forever-us",
			`{"auctions":[{"id":110,"name":"Alliance Auction House"},{"id":116,"name":"Blackwater Auction House"}]}`)
	case strings.HasPrefix(p, "/data/wow/item/"):
		id, _ := strconv.Atoi(strings.TrimPrefix(p, "/data/wow/item/"))
		it, ok := f.items[id]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		serve(it.lm, it.ns, fmt.Sprintf(`{"id":%d,"name":%q,"quality":{"type":"COMMON"},"level":15,"sell_price":10,`+
			`"item_class":{"name":"Trade Goods"},"is_stackable":true}`, id, it.name))
	case strings.HasPrefix(p, "/data/wow/profession/"), strings.HasPrefix(p, "/data/wow/recipe/"):
		// The fixtures of internal/recipes, named by path: profession/185/skill-tier/2939
		// is profession-185-skill-tier-2939.json.
		name := strings.ReplaceAll(strings.TrimPrefix(p, "/data/wow/"), "/", "-") + ".json"
		body, err := os.ReadFile(filepath.Join("..", "recipes", "testdata", name))
		if err != nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		serve(t0.Add(-5*24*time.Hour), f.items[6948].ns, string(body))
	case strings.HasPrefix(p, "/data/wow/ruleset/1/auctions/"):
		rest := strings.TrimPrefix(p, "/data/wow/ruleset/1/auctions/")
		house, kind, _ := strings.Cut(rest, "/")
		if kind == "" {
			kind = "auctions"
		}
		lm, ok := f.snaps[house+"/"+kind]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		body := `{"auctions":[{"id":1,"item":{"id":9851,"bonus_lists":[12720],"modifiers":[{"type":28,"value":4522}]},` +
			`"buyout":3900,"quantity":3,"time_left":"SHORT"},{"id":2,"item":{"id":3240},"buyout":500,"bid":400,"quantity":1,"time_left":"LONG"}]}`
		if kind == "commodities" {
			body = `{"auctions":[{"id":3,"item":{"id":2605},"quantity":20,"unit_price":120,"time_left":"LONG"}]}`
		}
		serve(lm, "dynamic-forever-us", body)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeAPI) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.requests
	f.requests = nil
	return r
}

// countingLimiter grants everything and counts it.
type countingLimiter struct {
	mu       sync.Mutex
	waits    int
	backoffs []time.Duration
}

func (l *countingLimiter) Wait(context.Context) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.waits++
	return nil
}

func (l *countingLimiter) Backoff(_ context.Context, d time.Duration) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.backoffs = append(l.backoffs, d)
	return nil
}

// recordingStore counts puts per key.
type recordingStore struct {
	*blob.Memory
	mu   sync.Mutex
	puts map[string]int
}

func (s *recordingStore) Put(ctx context.Context, key string, body []byte, ct string) error {
	s.mu.Lock()
	s.puts[key]++
	s.mu.Unlock()
	return s.Memory.Put(ctx, key, body, ct)
}

type harness struct {
	api   *fakeAPI
	lim   *countingLimiter
	store *recordingStore
	c     *Collector
	now   time.Time
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{api: newFakeAPI(), lim: &countingLimiter{},
		store: &recordingStore{Memory: blob.NewMemory(), puts: map[string]int{}}, now: t0}
	srv := httptest.NewServer(h.api)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "id"), []byte("client\n"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "secret"), []byte("s3cret\n"), 0o600)
	h.c = &Collector{
		API: &bnet.Client{HTTP: srv.Client(), Limiter: h.lim, Region: "us",
			ClientIDFile: filepath.Join(dir, "id"), ClientSecretFile: filepath.Join(dir, "secret"),
			TokenURL: srv.URL + "/token", APIBase: srv.URL},
		Blob: h.store, Now: func() time.Time { return h.now }, ItemRate: 1000,
	}
	return h
}

func (h *harness) cycle(t *testing.T) error {
	t.Helper()
	return h.c.Cycle(context.Background())
}

func (h *harness) status(t *testing.T) Status {
	t.Helper()
	b, err := h.store.Get(context.Background(), StatusKey)
	if err != nil {
		t.Fatal(err)
	}
	var s Status
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func keysWith(m *blob.Memory, prefix string) []string {
	var out []string
	for _, k := range m.Keys() {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

func TestFirstCycle(t *testing.T) {
	h := newHarness(t)
	if err := h.cycle(t); err != nil {
		t.Fatal(err)
	}
	lm := t0.Add(-34 * time.Minute)
	for _, house := range []int{110, 116} {
		for _, kind := range snapshot.Kinds {
			for _, k := range []string{snapshot.RawKey(house, kind, lm), snapshot.ListingsKey(house, kind, lm)} {
				if ok, _ := h.store.Exists(context.Background(), k); !ok {
					t.Errorf("missing %s", k)
				}
			}
		}
	}
	if got := snapshot.ListingsKey(116, "commodities", lm); got != "listings/house=116/date=2026-11-29/commodities-20261129T052600Z.parquet" {
		t.Errorf("key %s", got)
	}

	// The auctions table: unit price derived from the stack buyout.
	b, _ := h.store.Get(context.Background(), snapshot.ListingsKey(110, "auctions", lm))
	rows, err := snapshot.ReadParquet[snapshot.Listing](b)
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows %d %v", len(rows), err)
	}
	r := rows[0]
	if r.ItemID != 9851 || *r.Buyout != 3900 || *r.UnitPrice != 1300 || r.Quantity != 3 || r.Bid != nil ||
		!slices.Equal(r.BonusLists, []int32{12720}) || len(r.Modifiers) != 1 || r.Modifiers[0].Value != 4522 ||
		!r.SnapshotTime.Equal(lm) {
		t.Errorf("row %+v", r)
	}
	// The raw response round-trips.
	z, _ := h.store.Get(context.Background(), snapshot.RawKey(116, "commodities", lm))
	raw, err := snapshot.Unzstd(z)
	if err != nil || !strings.Contains(string(raw), `"unit_price":120`) {
		t.Errorf("raw %q %v", raw, err)
	}

	// Items: the three seen in listings, looked up once, as one file.
	files := keysWith(h.store.Memory, "items/")
	if len(files) != 1 {
		t.Fatalf("item files %v", files)
	}
	b, _ = h.store.Get(context.Background(), files[0])
	recs, err := snapshot.ReadParquet[items.Record](b)
	if err != nil || len(recs) != 3 {
		t.Fatalf("records %d %v", len(recs), err)
	}
	if recs[0].Name == "" || recs[0].Namespace != "static-1.60.1_70399-forever-us" || recs[0].SellPrice != 10 {
		t.Errorf("record %+v", recs[0])
	}

	s := h.status(t)
	if !s.OK || len(s.Houses) != 2 || len(s.Stale) != 0 || s.Items.Known != 3 || s.Items.Pending != 0 ||
		s.Items.Version != "static-1.60.1_70399-forever-us" || s.Items.RefreshRunning {
		t.Errorf("status %+v", s)
	}
	// Every request went through the limiter.
	if n := len(h.api.take()); h.lim.waits != n {
		t.Errorf("%d limiter waits for %d requests", h.lim.waits, n)
	}
}

func TestUnchangedIs304(t *testing.T) {
	h := newHarness(t)
	_ = h.cycle(t)
	h.api.take()
	before := len(h.store.Keys())
	h.now = t0.Add(5 * time.Minute)
	if err := h.cycle(t); err != nil {
		t.Fatal(err)
	}
	reqs := h.api.take()
	// 2 houses x 2 kinds, all conditional; no index, version probe or items.
	if len(reqs) != 4 {
		t.Fatalf("requests %v", reqs)
	}
	for _, r := range reqs {
		if !strings.HasSuffix(r, "ims=true") {
			t.Errorf("not conditional: %s", r)
		}
	}
	if len(h.store.Keys()) != before {
		t.Errorf("stored something new")
	}
}

func TestNewSnapshot(t *testing.T) {
	h := newHarness(t)
	_ = h.cycle(t)
	next := t0.Add(26 * time.Minute)
	h.api.snaps["116/auctions"] = next
	h.now = t0.Add(30 * time.Minute)
	if err := h.cycle(t); err != nil {
		t.Fatal(err)
	}
	if ok, _ := h.store.Exists(context.Background(), snapshot.ListingsKey(116, "auctions", next)); !ok {
		t.Error("new snapshot not stored")
	}
	if n := len(keysWith(h.store.Memory, "listings/")); n != 5 {
		t.Errorf("%d listing files, want 5", n)
	}
}

// With its state gone, the collector refetches without If-Modified-Since
// but does not rewrite what is already stored.
func TestNoOverwriteAfterStateLoss(t *testing.T) {
	h := newHarness(t)
	_ = h.cycle(t)
	delete(h.store.Objs, StateKey)
	h.c.st = nil
	h.now = t0.Add(5 * time.Minute)
	if err := h.cycle(t); err != nil {
		t.Fatal(err)
	}
	for k, n := range h.store.puts {
		if (strings.HasPrefix(k, "raw/") || strings.HasPrefix(k, "listings/")) && n != 1 {
			t.Errorf("%s written %d times", k, n)
		}
	}
}

func TestStale(t *testing.T) {
	h := newHarness(t)
	_ = h.cycle(t)
	h.api.snaps["110/auctions"] = t0.Add(2 * time.Hour)
	h.now = t0.Add(2*time.Hour + 5*time.Minute)
	_ = h.cycle(t)
	s := h.status(t)
	want := []string{"110/commodities", "116/auctions", "116/commodities"}
	if !slices.Equal(s.Stale, want) {
		t.Errorf("stale %v, want %v", s.Stale, want)
	}
	if v := testutil.ToFloat64(h.c.Metrics.stale); v != 3 {
		t.Errorf("stale metric %v", v)
	}
}

func TestVersionChangeRechecksItems(t *testing.T) {
	h := newHarness(t)
	_ = h.cycle(t)
	newNS := "static-1.60.2_70500-forever-us"
	for _, it := range h.api.items {
		it.ns = newNS
		it.lm = t0.Add(10 * time.Minute) // republished with the build
	}
	h.api.items[3240].name = "Coarse Weightstone"
	h.api.take()
	h.now = t0.Add(61 * time.Minute)
	if err := h.cycle(t); err != nil {
		t.Fatal(err)
	}
	var itemReqs []string
	for _, r := range h.api.take() {
		if strings.Contains(r, "/data/wow/item/") {
			itemReqs = append(itemReqs, r)
		}
	}
	// The probe plus the three known items, conditionally.
	if len(itemReqs) != 4 {
		t.Fatalf("item requests %v", itemReqs)
	}
	s := h.status(t)
	if s.Items.Version != newNS || s.Items.RefreshRunning || !s.Items.LastFullRefresh.Equal(h.now) {
		t.Errorf("items status %+v", s.Items)
	}
	if n := len(keysWith(h.store.Memory, "items/")); n != 2 {
		t.Errorf("%d item files, want 2 (every version kept)", n)
	}
	if v := testutil.ToFloat64(h.c.Metrics.itemsChangedSameVersion); v != 0 {
		t.Errorf("changed-same-version %v", v)
	}
}

func TestBackstopOnlyAfter30Days(t *testing.T) {
	h := newHarness(t)
	_ = h.cycle(t)
	h.api.items[2605].lm = t0.Add(time.Hour) // changes, same version
	h.api.take()

	h.now = t0.Add(29 * 24 * time.Hour)
	_ = h.cycle(t)
	for _, r := range h.api.take() {
		if strings.Contains(r, "/data/wow/item/") && !strings.Contains(r, "/6948 ") {
			t.Fatalf("item recheck before 30 days: %s", r)
		}
	}

	h.now = t0.Add(30*24*time.Hour + time.Minute)
	if err := h.cycle(t); err != nil {
		t.Fatal(err)
	}
	if v := testutil.ToFloat64(h.c.Metrics.itemsChangedSameVersion); v != 1 {
		t.Errorf("changed-same-version %v, want 1", v)
	}
	if s := h.status(t); !s.Items.LastFullRefresh.Equal(h.now) {
		t.Errorf("last full refresh %v", s.Items.LastFullRefresh)
	}
}

func Test429StopsTheCycle(t *testing.T) {
	h := newHarness(t)
	h.api.tooMany["/data/wow/ruleset/1/auctions/116"] = true
	err := h.cycle(t)
	if !errors.Is(err, bnet.ErrRateLimited) {
		t.Fatalf("err %v", err)
	}
	if !slices.Equal(h.lim.backoffs, []time.Duration{90 * time.Second}) {
		t.Errorf("backoffs %v", h.lim.backoffs)
	}
	// 110 was stored before the 429 and is remembered; status says why.
	if _, ok := h.c.st.Snapshots["110/commodities"]; !ok {
		t.Error("110 not saved")
	}
	if s := h.status(t); s.OK || !strings.Contains(s.Error, "429") {
		t.Errorf("status %+v", s)
	}
}

func TestMissingItemIsNotRetried(t *testing.T) {
	h := newHarness(t)
	delete(h.api.items, 9851)
	_ = h.cycle(t)
	if it := h.c.st.Items[9851]; it == nil || !it.Missing || it.CheckedAt.IsZero() {
		t.Fatalf("item 9851 %+v", it)
	}
	h.api.take()
	h.now = t0.Add(5 * time.Minute)
	_ = h.cycle(t)
	for _, r := range h.api.take() {
		if strings.Contains(r, "/data/wow/item/9851") {
			t.Error("looked up a missing item again")
		}
	}
}

func TestBucketSizeDaily(t *testing.T) {
	h := newHarness(t)
	_ = h.cycle(t)
	s := h.status(t)
	if s.BucketBytes <= 0 || !s.BucketMeasuredAt.Equal(t0) {
		t.Fatalf("first measurement %d at %v", s.BucketBytes, s.BucketMeasuredAt)
	}
	if v := testutil.ToFloat64(h.c.Metrics.bucketBytes); v != float64(s.BucketBytes) {
		t.Errorf("metric %v, status %d", v, s.BucketBytes)
	}
	first := s.BucketBytes
	h.api.snaps["110/auctions"] = t0.Add(time.Hour)
	h.now = t0.Add(time.Hour + time.Minute)
	_ = h.cycle(t)
	if s := h.status(t); s.BucketBytes != first {
		t.Errorf("remeasured within a day: %d -> %d", first, s.BucketBytes)
	}
	h.now = t0.Add(24*time.Hour + time.Minute)
	_ = h.cycle(t)
	if s := h.status(t); s.BucketBytes <= first || !s.BucketMeasuredAt.Equal(h.now) {
		t.Errorf("after a day: %d at %v", s.BucketBytes, s.BucketMeasuredAt)
	}
}
