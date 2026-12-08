// Package syncer keeps the bucket wow-gamedata up to date with forever-db's
// "latest" release. Every check:
//
//  1. HEADs the release download URL of forever.json.gz (no redirect
//     followed) and compares where it redirects with the last path seen;
//  2. when that changed, or every APIInterval, reads the release from the
//     GitHub API for its published_at, which names the version;
//  3. for a version that is neither current nor rejected, downloads
//     forever.json.gz and report.json, decodes them, runs the gate, writes
//     the tables and then flips current.json.
//
// A version the gate refuses stays refused, and the current one stays
// served, until someone approves it by name (Approve); the refusal lists
// every table whose entry count changed, for that decision.
//
// The bucket:
//
//	raw/<published_at>/forever.json.gz       the release asset, never overwritten
//	raw/<published_at>/report.json
//	tables/<table>/version=<published_at>/data.parquet
//	current.json                             the version being served (Current)
//	status.json                              the syncer's state (Status)
//
// Only current.json and status.json are ever overwritten.
package syncer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"homelab/wow-gamedata/internal/blob"
	"homelab/wow-gamedata/internal/fdb"
	"homelab/wow-gamedata/internal/github"
)

const (
	DumpAsset   = "forever.json.gz"
	ReportAsset = "report.json"
	CurrentKey  = "current.json"
	StatusKey   = "status.json"

	// MinShare is the gate's floor: every table keeps at least 90% of the
	// current version's entries.
	MinShare = 0.9
)

func RawKey(version, asset string) string { return "raw/" + version + "/" + asset }

func TableKey(table, version string) string {
	return "tables/" + table + "/version=" + version + "/data.parquet"
}

// Version names a release by its published_at.
func Version(published time.Time) string { return published.UTC().Format(time.RFC3339) }

// Current is current.json, the version being served.
type Current struct {
	Version     string               `json:"version"` // published_at, RFC 3339
	PublishedAt time.Time            `json:"published_at"`
	Build       string               `json:"build"` // meta.build
	Hash        string               `json:"hash"`  // meta.hash
	ReleaseID   int64                `json:"release_id"`
	AssetID     int64                `json:"asset_id"`
	SwitchedAt  time.Time            `json:"switched_at"`
	Tables      map[string]fdb.Table `json:"tables"`
}

// Rejection is a version the gate refused.
type Rejection struct {
	Version string        `json:"version"`
	Build   string        `json:"build,omitempty"`
	Reason  string        `json:"reason"`
	At      time.Time     `json:"at"`
	Against string        `json:"against,omitempty"` // the current version it was compared with
	Tables  []TableChange `json:"tables,omitempty"`  // every table whose entry count differs from Against's
}

// TableChange is one table's entry count in the current version (Was) and in
// a refused one (Now). A table only in the refused version has New set, one
// missing from it Gone.
type TableChange struct {
	Name string `json:"name"`
	Was  int    `json:"was"`
	Now  int    `json:"now"`
	New  bool   `json:"new,omitempty"`
	Gone bool   `json:"gone,omitempty"`
}

// Approval is the last refused version someone approved.
type Approval struct {
	Version string    `json:"version"`
	Reason  string    `json:"reason"` // the gate's, overridden
	At      time.Time `json:"at"`
}

// ReleaseInfo is the newest release the API showed.
type ReleaseInfo struct {
	Version   string         `json:"version"`
	ID        int64          `json:"id"`
	Published time.Time      `json:"published_at"`
	Assets    []github.Asset `json:"assets"`
}

func (r *ReleaseInfo) asset(name string) *github.Asset {
	for i := range r.Assets {
		if r.Assets[i].Name == name {
			return &r.Assets[i]
		}
	}
	return nil
}

// Status is status.json: what the syncer did last, and the state it needs
// between checks.
type Status struct {
	LastCheck      time.Time            `json:"last_check,omitzero"`
	LastCheckOK    time.Time            `json:"last_check_ok,omitzero"` // the last check without an error
	LastDownload   time.Time            `json:"last_download,omitzero"`
	CurrentVersion string               `json:"current_version,omitempty"`
	Tables         map[string]fdb.Table `json:"tables,omitempty"` // the current version's
	LastError      string               `json:"last_error,omitempty"`
	LastErrorAt    time.Time            `json:"last_error_at,omitzero"`
	Rejected       *Rejection           `json:"rejected,omitempty"` // the newest release, while the gate refuses it
	Approved       *Approval            `json:"approved,omitempty"`
	GateFailures   int                  `json:"gate_failures"`

	AssetPath    string       `json:"asset_path,omitempty"` // where forever.json.gz last redirected to
	ETag         string       `json:"etag,omitempty"`       // of the last API answer
	LastAPICheck time.Time    `json:"last_api_check,omitzero"`
	Release      *ReleaseInfo `json:"release,omitempty"`
}

// GitHub is what the syncer needs of github.Client.
type GitHub interface {
	AssetPath(ctx context.Context, asset string) (string, error)
	Latest(ctx context.Context, etag string) (*github.Release, string, error)
	Download(ctx context.Context, a *github.Asset) ([]byte, string, error)
}

type Syncer struct {
	GitHub      GitHub
	Blob        blob.Store
	Log         *slog.Logger
	Metrics     *Metrics
	APIInterval time.Duration // the API fallback; 6h if zero
	Now         func() time.Time

	mu  sync.Mutex // Check and Approve, one at a time
	st  Status
	cur *Current
}

func (s *Syncer) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// Load reads current.json and status.json; both may be missing.
func (s *Syncer) Load(ctx context.Context) error {
	s.st, s.cur = Status{}, nil
	if err := getJSON(ctx, s.Blob, StatusKey, &s.st); err != nil && !errors.Is(err, blob.ErrNotFound) {
		return err
	}
	var c Current
	switch err := getJSON(ctx, s.Blob, CurrentKey, &c); {
	case err == nil:
		s.cur = &c
	case !errors.Is(err, blob.ErrNotFound):
		return err
	}
	s.Metrics.observe(s)
	return nil
}

// Status returns a copy of the state (tests, -once).
func (s *Syncer) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st
}

// Current returns the version being served, or nil.
func (s *Syncer) Current() *Current {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cur
}

// Run checks every interval until ctx ends.
func (s *Syncer) Run(ctx context.Context, interval time.Duration) {
	for {
		if err := s.Check(ctx); err != nil && ctx.Err() == nil {
			s.Log.Error("check", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

// Check runs one check and writes status.json. A version the gate refuses
// is not an error of the check: it is recorded in Status.Rejected.
func (s *Syncer) Check(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	err := s.check(ctx, now)
	s.st.LastCheck = now
	if err != nil {
		s.st.LastError, s.st.LastErrorAt = err.Error(), now
	} else {
		s.st.LastCheckOK = now
	}
	if perr := putJSON(ctx, s.Blob, StatusKey, s.st); perr != nil {
		err = errors.Join(err, perr)
	}
	s.Metrics.checked(err)
	s.Metrics.observe(s)
	return err
}

// ErrNotRejected is Approve's answer for a version that is not the one
// refused.
var ErrNotRejected = errors.New("not the refused version")

// Approve takes the refused version without the gate: writes its tables and
// flips current.json. version must name Status.Rejected, so an approval
// cannot land on a release nobody looked at. A dump that does not decode
// cannot be approved.
func (s *Syncer) Approve(ctx context.Context, version string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.st.Rejected
	if r == nil {
		return fmt.Errorf("%w: no version is refused", ErrNotRejected)
	}
	if r.Version != version || s.st.Release == nil || s.st.Release.Version != version {
		return fmt.Errorf("%w: %s is", ErrNotRejected, r.Version)
	}
	now := s.now()
	reason := r.Reason
	err := s.sync(ctx, s.st.Release, now, true)
	if err == nil && s.cur != nil && s.cur.Version == version {
		s.st.Approved = &Approval{Version: version, Reason: reason, At: now}
		s.Log.Warn("version approved", "version", version, "overridden", reason)
	} else if err == nil {
		err = errors.New(s.st.Rejected.Reason) // it does not decode
	}
	if perr := putJSON(ctx, s.Blob, StatusKey, s.st); perr != nil {
		err = errors.Join(err, perr)
	}
	s.Metrics.observe(s)
	return err
}

// Rejected returns the refused version, or nil.
func (s *Syncer) Rejected() *Rejection {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.Rejected
}

func (s *Syncer) check(ctx context.Context, now time.Time) error {
	path, err := s.GitHub.AssetPath(ctx, DumpAsset)
	if err != nil {
		return err
	}
	every := s.APIInterval
	if every <= 0 {
		every = 6 * time.Hour
	}
	moved := path != s.st.AssetPath
	if s.st.Release == nil || moved || now.Sub(s.st.LastAPICheck) >= every {
		etag := ""
		if !moved && s.st.Release != nil {
			etag = s.st.ETag
		}
		rel, tag, err := s.GitHub.Latest(ctx, etag)
		switch {
		case errors.Is(err, github.ErrNotModified):
			s.st.LastAPICheck = now
		case err != nil:
			return err
		default:
			info := &ReleaseInfo{Version: Version(rel.PublishedAt), ID: rel.ID, Published: rel.PublishedAt.UTC()}
			for _, a := range rel.Assets {
				if a.Name == DumpAsset || a.Name == ReportAsset {
					info.Assets = append(info.Assets, a)
				}
			}
			if moved && s.st.Release != nil && s.st.AssetPath != "" && info.Version == s.st.Release.Version {
				// The asset moved but the API still shows the same release:
				// keep the old path, so the next check asks again.
				s.Log.Warn("asset moved without a new release in the API", "path", path, "version", info.Version)
			} else {
				s.st.AssetPath = path
			}
			s.st.Release, s.st.ETag, s.st.LastAPICheck = info, tag, now
		}
	}
	rel := s.st.Release
	if s.cur != nil && rel.Version == s.cur.Version {
		return nil
	}
	if s.st.Rejected != nil && s.st.Rejected.Version == rel.Version {
		return nil
	}
	return s.sync(ctx, rel, now, false)
}

// fetch returns the stored raw asset, or downloads and stores it.
func (s *Syncer) fetch(ctx context.Context, rel *ReleaseInfo, name string, now time.Time) ([]byte, error) {
	a := rel.asset(name)
	if a == nil {
		return nil, fmt.Errorf("release %s has no %s", rel.Version, name)
	}
	key := RawKey(rel.Version, name)
	body, err := s.Blob.Get(ctx, key)
	if err == nil {
		return body, nil
	}
	if !errors.Is(err, blob.ErrNotFound) {
		return nil, err
	}
	body, path, err := s.GitHub.Download(ctx, a)
	if err != nil {
		return nil, err
	}
	ctype := "application/json"
	if strings.HasSuffix(name, ".gz") {
		ctype = "application/gzip"
	}
	if err := s.Blob.Put(ctx, key, body, ctype); err != nil {
		return nil, err
	}
	s.st.LastDownload = now
	s.Log.Info("downloaded", "asset", name, "version", rel.Version, "bytes", len(body), "path", path)
	return body, nil
}

// sync takes rel: past the gate, or without it when approved.
func (s *Syncer) sync(ctx context.Context, rel *ReleaseInfo, now time.Time, approved bool) error {
	gz, err := s.fetch(ctx, rel, DumpAsset, now)
	if err != nil {
		return err
	}
	if rel.asset(ReportAsset) != nil {
		if _, err := s.fetch(ctx, rel, ReportAsset, now); err != nil {
			return err
		}
	} else {
		s.Log.Warn("release has no report.json", "version", rel.Version)
	}
	d, err := fdb.Open(gz)
	if err != nil {
		s.reject(rel, "", err.Error(), nil, now)
		return nil
	}
	tables, err := d.Encode()
	if err != nil {
		s.reject(rel, d.Build, err.Error(), nil, now)
		return nil
	}
	if err := Gate(s.cur, d, tables); err != nil && !approved {
		s.reject(rel, d.Build, err.Error(), tables, now)
		return nil
	}
	counts := make(map[string]fdb.Table, len(tables))
	for _, t := range tables {
		key := TableKey(t.Name, rel.Version)
		ok, err := s.Blob.Exists(ctx, key)
		if err != nil {
			return err
		}
		if !ok {
			if err := s.Blob.Put(ctx, key, t.Parquet, "application/vnd.apache.parquet"); err != nil {
				return err
			}
		}
		counts[t.Name] = *t
	}
	c := &Current{
		Version: rel.Version, PublishedAt: rel.Published, Build: d.Build, Hash: d.Hash,
		ReleaseID: rel.ID, AssetID: rel.asset(DumpAsset).ID, SwitchedAt: now, Tables: counts,
	}
	if err := putJSON(ctx, s.Blob, CurrentKey, c); err != nil {
		return err
	}
	prev := ""
	if s.cur != nil {
		prev = s.cur.Version
	}
	s.cur = c
	s.st.CurrentVersion, s.st.Tables, s.st.Rejected = c.Version, counts, nil
	s.Log.Info("switched", "version", c.Version, "previous", prev, "build", c.Build, "tables", len(counts))
	return nil
}

func (s *Syncer) reject(rel *ReleaseInfo, build, reason string, tables []*fdb.Table, now time.Time) {
	s.st.Rejected = &Rejection{Version: rel.Version, Build: build, Reason: reason, At: now}
	if s.cur != nil && tables != nil {
		s.st.Rejected.Against, s.st.Rejected.Tables = s.cur.Version, Changes(s.cur, tables)
	}
	s.st.GateFailures++
	s.st.LastError, s.st.LastErrorAt = "version "+rel.Version+" rejected: "+reason, now
	s.Metrics.gateFailed()
	s.Log.Error("version rejected", "version", rel.Version, "build", build, "reason", reason)
}

// Gate says whether d may replace cur: meta.build must not be older than
// cur's, and every table of cur with entries must keep at least MinShare of
// them. Any version passes when there is none yet. A refused version is
// taken only when someone approves it (Approve).
//
// meta.build is a date and forever-db releases up to several times a day,
// so a release with the same build date as the current one passes.
func Gate(cur *Current, d *fdb.Dump, tables []*fdb.Table) error {
	if cur == nil {
		return nil
	}
	var reasons []string
	if d.Build < cur.Build {
		reasons = append(reasons, fmt.Sprintf("meta.build %s is older than the current %s", d.Build, cur.Build))
	}
	got := make(map[string]int, len(tables))
	for _, t := range tables {
		got[t.Name] = t.Entries
	}
	names := make([]string, 0, len(cur.Tables))
	for n := range cur.Tables {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		was := cur.Tables[n].Entries
		if was == 0 {
			continue
		}
		now, ok := got[n]
		switch {
		case !ok:
			reasons = append(reasons, fmt.Sprintf("table %s is gone (had %d)", n, was))
		case float64(now) < MinShare*float64(was):
			reasons = append(reasons, fmt.Sprintf("table %s has %d entries, under %.0f%% of %d", n, now, MinShare*100, was))
		}
	}
	if reasons != nil {
		return errors.New(strings.Join(reasons, "; "))
	}
	return nil
}

// Changes lists every table whose entry count differs between cur and
// tables, by name.
func Changes(cur *Current, tables []*fdb.Table) []TableChange {
	var out []TableChange
	seen := make(map[string]bool, len(tables))
	for _, t := range tables {
		seen[t.Name] = true
		was, ok := cur.Tables[t.Name]
		if !ok {
			out = append(out, TableChange{Name: t.Name, Now: t.Entries, New: true})
		} else if was.Entries != t.Entries {
			out = append(out, TableChange{Name: t.Name, Was: was.Entries, Now: t.Entries})
		}
	}
	for n, t := range cur.Tables {
		if !seen[n] {
			out = append(out, TableChange{Name: n, Was: t.Entries, Gone: true})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func getJSON(ctx context.Context, b blob.Store, key string, v any) error {
	body, err := b.Get(ctx, key)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	return nil
}

func putJSON(ctx context.Context, b blob.Store, key string, v any) error {
	body, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return b.Put(ctx, key, append(body, '\n'), "application/json")
}
