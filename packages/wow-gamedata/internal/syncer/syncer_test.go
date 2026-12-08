package syncer

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"homelab/wow-gamedata/internal/blob"
	"homelab/wow-gamedata/internal/fdb"
	"homelab/wow-gamedata/internal/github"
)

// fakeGitHub serves one release at a time.
type fakeGitHub struct {
	path      string
	rel       github.Release
	etag      string
	files     map[string][]byte
	heads     int
	latests   int
	downloads int
	headErr   error
}

func (f *fakeGitHub) AssetPath(context.Context, string) (string, error) {
	f.heads++
	return f.path, f.headErr
}

func (f *fakeGitHub) Latest(_ context.Context, etag string) (*github.Release, string, error) {
	f.latests++
	if etag != "" && etag == f.etag {
		return nil, etag, github.ErrNotModified
	}
	r := f.rel
	return &r, f.etag, nil
}

func (f *fakeGitHub) Download(_ context.Context, a *github.Asset) ([]byte, string, error) {
	f.downloads++
	return f.files[a.Name], f.path, nil
}

// publish replaces the release with one published at t holding dump.
func (f *fakeGitHub) publish(t time.Time, dump []byte) {
	n := t.Unix()
	f.path = "release-assets.githubusercontent.com/github-production-release-asset/1/" + t.Format("150405")
	f.etag = `W/"` + t.Format(time.RFC3339) + `"`
	f.files = map[string][]byte{DumpAsset: dump, ReportAsset: []byte(`{"ok":true}`)}
	f.rel = github.Release{ID: n, TagName: "latest", PublishedAt: t, Assets: []github.Asset{
		{ID: n + 1, Name: DumpAsset, Size: int64(len(dump))},
		{ID: n + 2, Name: ReportAsset, Size: 11},
		{ID: n + 3, Name: "forever.zip", Size: 5},
	}}
}

func fixtureJSON(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	gz, err := os.ReadFile("../fdb/testdata/forever.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// variant re-encodes the fixture with meta.build set and the first drop
// entries of table removed.
func variant(t *testing.T, build, table string, drop int) []byte {
	t.Helper()
	m := fixtureJSON(t)
	var meta map[string]any
	_ = json.Unmarshal(m["meta"], &meta)
	meta["build"] = build
	m["meta"], _ = json.Marshal(meta)
	if table != "" {
		var tb map[string]json.RawMessage
		_ = json.Unmarshal(m[table], &tb)
		for k := range tb {
			if drop == 0 {
				break
			}
			delete(tb, k)
			drop--
		}
		m[table], _ = json.Marshal(tb)
	}
	body, _ := json.Marshal(m)
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write(body)
	_ = zw.Close()
	return buf.Bytes()
}

type harness struct {
	s   *Syncer
	gh  *fakeGitHub
	mem *blob.Memory
	now time.Time
}

func newHarness(t *testing.T) *harness {
	h := &harness{gh: &fakeGitHub{}, mem: blob.NewMemory(), now: time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)}
	h.s = &Syncer{GitHub: h.gh, Blob: h.mem, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Metrics: NewMetrics(nil), Now: func() time.Time { return h.now }}
	if err := h.s.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	return h
}

func (h *harness) check(t *testing.T) {
	t.Helper()
	if err := h.s.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func (h *harness) current(t *testing.T) Current {
	t.Helper()
	var c Current
	if err := getJSON(context.Background(), h.mem, CurrentKey, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

var v1 = time.Date(2026, 11, 28, 20, 6, 0, 0, time.UTC)

func TestFirstSyncThenNoOp(t *testing.T) {
	h := newHarness(t)
	h.gh.publish(v1, variant(t, "2026-11-28", "", 0))
	h.check(t)

	ver := "2026-11-28T20:06:00Z"
	for _, k := range []string{RawKey(ver, DumpAsset), RawKey(ver, ReportAsset), TableKey("item", ver),
		TableKey("drop", ver), TableKey("meta", ver), CurrentKey, StatusKey} {
		if ok, _ := h.mem.Exists(context.Background(), k); !ok {
			t.Errorf("missing %s", k)
		}
	}
	if ok, _ := h.mem.Exists(context.Background(), RawKey(ver, "forever.zip")); ok {
		t.Error("stored an asset it does not use")
	}
	c := h.current(t)
	if c.Version != ver || c.Build != "2026-11-28" || c.Tables["item"].Entries == 0 || c.AssetID != v1.Unix()+1 {
		t.Errorf("current.json: %+v", c)
	}
	st := h.s.Status()
	if st.CurrentVersion != ver || st.LastDownload.IsZero() || st.LastCheckOK != h.now || st.AssetPath != h.gh.path {
		t.Errorf("status: %+v", st)
	}
	if h.gh.downloads != 2 || h.gh.latests != 1 {
		t.Fatalf("downloads %d, API calls %d", h.gh.downloads, h.gh.latests)
	}
	if got := testutil.ToFloat64(h.s.Metrics.published); got != float64(v1.Unix()) {
		t.Errorf("published metric %v", got)
	}

	// The next check sees the same asset path: no API call, no download,
	// only status.json rewritten.
	puts := h.mem.Puts
	h.now = h.now.Add(15 * time.Minute)
	h.check(t)
	if h.gh.downloads != 2 || h.gh.latests != 1 || h.mem.Puts != puts+1 {
		t.Errorf("second check: downloads %d, API calls %d, puts %d", h.gh.downloads, h.gh.latests, h.mem.Puts-puts)
	}

	// A fresh process (state from the bucket) is a no-op too.
	s2 := &Syncer{GitHub: h.gh, Blob: h.mem, Log: h.s.Log, Metrics: NewMetrics(nil), Now: h.s.Now}
	if err := s2.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s2.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.gh.downloads != 2 || h.gh.latests != 1 {
		t.Errorf("after reload: downloads %d, API calls %d", h.gh.downloads, h.gh.latests)
	}

	// After API_INTERVAL the API is asked with If-None-Match, and a 304
	// changes nothing.
	h.now = h.now.Add(6 * time.Hour)
	h.check(t)
	if h.gh.latests != 2 || h.gh.downloads != 2 {
		t.Errorf("fallback: downloads %d, API calls %d", h.gh.downloads, h.gh.latests)
	}
}

func TestGateRejectsShrunkTable(t *testing.T) {
	h := newHarness(t)
	h.gh.publish(v1, variant(t, "2026-11-28", "", 0))
	h.check(t)
	items := h.current(t).Tables["item"].Entries // 10 in the fixture: 8 is under 90%, 9 is not

	v2 := v1.Add(12 * time.Hour)
	h.gh.publish(v2, variant(t, "2026-11-29", "item", 2))
	h.now = h.now.Add(15 * time.Minute)
	h.check(t)

	st := h.s.Status()
	if st.Rejected == nil || st.Rejected.Version != Version(v2) || !strings.Contains(st.Rejected.Reason, "table item has") {
		t.Fatalf("rejected: %+v (item had %d)", st.Rejected, items)
	}
	t.Logf("rejected: %s", st.Rejected.Reason)
	if c := h.current(t); c.Version != Version(v1) || st.CurrentVersion != Version(v1) {
		t.Errorf("current moved to %s", c.Version)
	}
	if ok, _ := h.mem.Exists(context.Background(), TableKey("item", Version(v2))); ok {
		t.Error("wrote tables of a rejected version")
	}
	if ok, _ := h.mem.Exists(context.Background(), RawKey(Version(v2), DumpAsset)); !ok {
		t.Error("the rejected release is not archived")
	}
	if testutil.ToFloat64(h.s.Metrics.gateFailures) != 1 || testutil.ToFloat64(h.s.Metrics.rejected) != 1 {
		t.Error("gate metrics not raised")
	}
	if !strings.Contains(st.LastError, "rejected") || st.GateFailures != 1 {
		t.Errorf("status: %+v", st)
	}

	// It is not retried.
	downloads := h.gh.downloads
	h.now = h.now.Add(15 * time.Minute)
	h.check(t)
	if h.gh.downloads != downloads || h.s.Status().GateFailures != 1 {
		t.Error("retried a rejected version")
	}

	// A good release replaces it.
	v3 := v2.Add(12 * time.Hour)
	h.gh.publish(v3, variant(t, "2026-11-29", "item", 1))
	h.check(t)
	if c := h.current(t); c.Version != Version(v3) || h.s.Status().Rejected != nil {
		t.Errorf("current %s, rejected %+v", c.Version, h.s.Status().Rejected)
	}
	if testutil.ToFloat64(h.s.Metrics.rejected) != 0 {
		t.Error("rejected gauge still set")
	}
}

func TestGateRejectsOlderBuildAndBadDump(t *testing.T) {
	h := newHarness(t)
	h.gh.publish(v1, variant(t, "2026-11-28", "", 0))
	h.check(t)

	h.gh.publish(v1.Add(time.Hour), variant(t, "2026-11-27", "", 0))
	h.check(t)
	if r := h.s.Status().Rejected; r == nil || !strings.Contains(r.Reason, "meta.build 2026-11-27 is older") {
		t.Errorf("older build: %+v", r)
	}

	h.gh.publish(v1.Add(2*time.Hour), []byte("not gzip"))
	h.check(t)
	if r := h.s.Status().Rejected; r == nil || !strings.Contains(r.Reason, "gunzip") {
		t.Errorf("bad dump: %+v", r)
	}

	// Same build date, later release: passes (forever-db releases several
	// times a day).
	h.gh.publish(v1.Add(3*time.Hour), variant(t, "2026-11-28", "", 0))
	h.check(t)
	if c := h.current(t); c.Version != Version(v1.Add(3*time.Hour)) {
		t.Errorf("same-day release not taken: current %s", c.Version)
	}
}

// failingPuts fails Put for keys with a prefix.
type failingPuts struct {
	*blob.Memory
	prefix string
}

func (f failingPuts) Put(ctx context.Context, key string, body []byte, ct string) error {
	if f.prefix != "" && strings.HasPrefix(key, f.prefix) {
		return errors.New("injected")
	}
	return f.Memory.Put(ctx, key, body, ct)
}

func TestRetryUsesStoredRaw(t *testing.T) {
	h := newHarness(t)
	fp := failingPuts{Memory: h.mem, prefix: "tables/item/"}
	h.s.Blob = fp
	h.gh.publish(v1, variant(t, "2026-11-28", "", 0))
	if err := h.s.Check(context.Background()); err == nil {
		t.Fatal("no error from a failed Put")
	}
	if h.s.Current() != nil || h.s.Status().LastError == "" {
		t.Fatalf("current %+v after a failed write", h.s.Current())
	}
	if testutil.ToFloat64(h.s.Metrics.checks.WithLabelValues("error")) != 1 {
		t.Error("error check not counted")
	}
	h.s.Blob = h.mem
	h.check(t)
	if h.gh.downloads != 2 || h.s.Current() == nil {
		t.Errorf("downloads %d (want 2: the retry reads raw/), current %+v", h.gh.downloads, h.s.Current())
	}
}

func TestHeadFailureIsAnError(t *testing.T) {
	h := newHarness(t)
	h.gh.headErr = errors.New("HEAD forever.json.gz: 404 Not Found, want 302")
	if err := h.s.Check(context.Background()); err == nil {
		t.Fatal("no error")
	}
	if st := h.s.Status(); !st.LastCheckOK.IsZero() || st.LastError == "" || st.LastCheck.IsZero() {
		t.Errorf("status: %+v", st)
	}
	if h.gh.latests != 0 {
		t.Error("asked the API after a failed HEAD")
	}
}

func TestGate(t *testing.T) {
	cur := &Current{Build: "2026-11-28", Tables: map[string]fdb.Table{
		"item": {Entries: 100}, "npc": {Entries: 10}, "fish": {Entries: 0}, "gone": {Entries: 5},
	}}
	tables := []*fdb.Table{{Name: "item", Entries: 90}, {Name: "npc", Entries: 8}, {Name: "new", Entries: 1}}
	err := Gate(cur, &fdb.Dump{Build: "2026-11-27"}, tables)
	if err == nil {
		t.Fatal("passed")
	}
	want := "meta.build 2026-11-27 is older than the current 2026-11-28; table gone is gone (had 5); table npc has 8 entries, under 90% of 10"
	if err.Error() != want {
		t.Errorf("got  %s\nwant %s", err, want)
	}
	tables = append(tables[:1], &fdb.Table{Name: "npc", Entries: 9}, &fdb.Table{Name: "gone", Entries: 5})
	if err := Gate(cur, &fdb.Dump{Build: "2026-11-28"}, tables); err != nil {
		t.Errorf("rejected: %v", err)
	}
	if err := Gate(nil, &fdb.Dump{Build: "x"}, nil); err != nil {
		t.Errorf("first version rejected: %v", err)
	}
}

func TestApprove(t *testing.T) {
	h := newHarness(t)
	h.gh.publish(v1, variant(t, "2026-11-28", "", 0))
	h.check(t)
	ctx := context.Background()
	if err := h.s.Approve(ctx, Version(v1)); !errors.Is(err, ErrNotRejected) {
		t.Errorf("approved with nothing refused: %v", err)
	}

	v2 := v1.Add(12 * time.Hour)
	h.gh.publish(v2, variant(t, "2026-11-29", "item", 2))
	h.now = h.now.Add(15 * time.Minute)
	h.check(t)
	r := h.s.Rejected()
	if r == nil || r.Version != Version(v2) || r.Against != Version(v1) {
		t.Fatalf("rejected: %+v", r)
	}
	var item *TableChange
	for i := range r.Tables {
		if r.Tables[i].Name == "item" {
			item = &r.Tables[i]
		}
	}
	if item == nil || item.Now != item.Was-2 || item.New || item.Gone {
		t.Errorf("item change: %+v in %+v", item, r.Tables)
	}

	if err := h.s.Approve(ctx, Version(v1)); !errors.Is(err, ErrNotRejected) {
		t.Errorf("approved a version that is not the refused one: %v", err)
	}
	if err := h.s.Approve(ctx, Version(v2)); err != nil {
		t.Fatal(err)
	}
	st := h.s.Status()
	if c := h.current(t); c.Version != Version(v2) || st.Rejected != nil {
		t.Errorf("current %s, rejected %+v", c.Version, st.Rejected)
	}
	if st.Approved == nil || st.Approved.Version != Version(v2) || !strings.Contains(st.Approved.Reason, "table item has") {
		t.Errorf("approved: %+v", st.Approved)
	}
	if ok, _ := h.mem.Exists(ctx, TableKey("item", Version(v2))); !ok {
		t.Error("tables of the approved version not written")
	}
	if testutil.ToFloat64(h.s.Metrics.rejected) != 0 {
		t.Error("rejected gauge still set")
	}
	var stored Status
	if err := getJSON(ctx, h.mem, StatusKey, &stored); err != nil || stored.Rejected != nil || stored.Approved == nil {
		t.Errorf("status.json not written: %+v, %v", stored, err)
	}

	// The next release is gated against the approved one.
	h.gh.publish(v2.Add(time.Hour), variant(t, "2026-11-29", "item", 2))
	h.check(t)
	if c := h.current(t); c.Version != Version(v2.Add(time.Hour)) {
		t.Errorf("next release not taken: current %s, rejected %+v", c.Version, h.s.Rejected())
	}
}

func TestChanges(t *testing.T) {
	cur := &Current{Tables: map[string]fdb.Table{"a": {Entries: 5}, "b": {Entries: 3}, "c": {Entries: 1}}}
	got := Changes(cur, []*fdb.Table{{Name: "a", Entries: 5}, {Name: "b", Entries: 2}, {Name: "d", Entries: 7}})
	want := []TableChange{{Name: "b", Was: 3, Now: 2}, {Name: "c", Was: 1, Gone: true}, {Name: "d", Now: 7, New: true}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}
