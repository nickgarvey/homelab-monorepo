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

	// GoneSuffix names the table in which forever-db lists the entries it
	// removed from another on purpose: slagone for sla.
	GoneSuffix = "gone"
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
	Version string    `json:"version"`
	Build   string    `json:"build,omitempty"`
	Reason  string    `json:"reason"`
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

// Status returns a copy of the state (tests, the API).
func (s *Syncer) Status() Status { return s.st }

// Current returns the version being served, or nil.
func (s *Syncer) Current() *Current { return s.cur }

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
	return s.sync(ctx, rel, now)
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

func (s *Syncer) sync(ctx context.Context, rel *ReleaseInfo, now time.Time) error {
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
		s.reject(rel, "", err.Error(), now)
		return nil
	}
	tables, err := d.Encode()
	if err != nil {
		s.reject(rel, d.Build, err.Error(), now)
		return nil
	}
	if err := Gate(s.cur, d, tables); err != nil {
		s.reject(rel, d.Build, err.Error(), now)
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

func (s *Syncer) reject(rel *ReleaseInfo, build, reason string, now time.Time) {
	s.st.Rejected = &Rejection{Version: rel.Version, Build: build, Reason: reason, At: now}
	s.st.GateFailures++
	s.st.LastError, s.st.LastErrorAt = "version "+rel.Version+" rejected: "+reason, now
	s.Metrics.gateFailed()
	s.Log.Error("version rejected", "version", rel.Version, "build", build, "reason", reason)
}

// Gate says whether d may replace cur: meta.build must not be older than
// cur's, and every table of cur with entries must keep at least MinShare of
// them. Any version passes when there is none yet.
//
// forever-db lists the entries it removed from a table t on purpose in a
// table named t+GoneSuffix (slagone for sla), so those count toward t's
// share: a deliberate prune passes, an unexplained shrink does not.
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
		gone := got[n+GoneSuffix]
		switch {
		case !ok:
			reasons = append(reasons, fmt.Sprintf("table %s is gone (had %d)", n, was))
		case float64(now+gone) < MinShare*float64(was):
			msg := fmt.Sprintf("table %s has %d entries, under %.0f%% of %d", n, now, MinShare*100, was)
			if gone > 0 {
				msg = fmt.Sprintf("table %s has %d entries and %s%s lists %d removed, under %.0f%% of %d", n, now, n, GoneSuffix, gone, MinShare*100, was)
			}
			reasons = append(reasons, msg)
		}
	}
	if reasons != nil {
		return errors.New(strings.Join(reasons, "; "))
	}
	return nil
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
