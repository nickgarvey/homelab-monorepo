// Package builds is stage 1: it reads wago.tools' build list and keeps, in
// state/builds.json, every WoW Forever and Classic Era client build seen,
// with when wago.tools first listed it. Builds are never removed, so the
// file is the history the other stages pin documents and diffs to.
package builds

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"homelab/wow-corpus/internal/blob"
	"homelab/wow-corpus/internal/fetch"
)

// Key is the state object.
const Key = "state/builds.json"

// Products tracked, as wago.tools names them. Forever's beta ran as 1.60.x
// builds of wow_classic_beta; those are kept as product ForeverBeta, for
// pinning documents written before launch, and are never snapshotted.
const (
	Forever     = "wowf"
	ClassicEra  = "wow_classic_era"
	ForeverBeta = "wowf_beta"
)

// Build is one client build.
type Build struct {
	Version   string    `json:"version"`    // e.g. 1.60.1.71309
	CreatedAt time.Time `json:"created_at"` // when wago.tools listed it (UTC)
	FirstSeen time.Time `json:"first_seen"` // when stage 1 first recorded it
}

// Number is the build number, the version's last part.
func (b Build) Number() int {
	n, _ := strconv.Atoi(b.Version[strings.LastIndexByte(b.Version, '.')+1:])
	return n
}

// State is state/builds.json: builds per product, oldest first.
type State struct {
	Products map[string][]Build `json:"products"`
}

// Latest returns the product's newest build.
func (s *State) Latest(product string) (Build, bool) {
	bs := s.Products[product]
	if len(bs) == 0 {
		return Build{}, false
	}
	return bs[len(bs)-1], true
}

// At returns the newest Forever (or, before the first, Forever beta) build
// listed at or before t: the client a document written at t was about.
func (s *State) At(t time.Time) (Build, string, bool) {
	for _, p := range []string{Forever, ForeverBeta} {
		bs := s.Products[p]
		for i := len(bs) - 1; i >= 0; i-- {
			if !bs[i].CreatedAt.After(t) {
				return bs[i], p, true
			}
		}
	}
	return Build{}, "", false
}

// Load reads the state; a missing file is an empty state.
func Load(ctx context.Context, st blob.Store) (*State, error) {
	s := &State{Products: map[string][]Build{}}
	b, err := st.Get(ctx, Key)
	if errors.Is(err, blob.ErrNotFound) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, s); err != nil {
		return nil, fmt.Errorf("%s: %w", Key, err)
	}
	if s.Products == nil {
		s.Products = map[string][]Build{}
	}
	return s, nil
}

// wagoBuild is an entry of https://wago.tools/api/builds, an object keyed by
// product, each a list of builds, newest first.
type wagoBuild struct {
	Version   string `json:"version"`
	CreatedAt string `json:"created_at"` // "2026-12-05 00:57:08", UTC
}

// Parse turns wago.tools' build list into builds per tracked product.
func Parse(body []byte) (map[string][]Build, error) {
	var raw map[string][]wagoBuild
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("wago builds: %w", err)
	}
	out := map[string][]Build{}
	add := func(product string, w wagoBuild) error {
		t, err := time.Parse(time.DateTime, w.CreatedAt)
		if err != nil {
			return fmt.Errorf("wago builds: %s %s: %w", product, w.Version, err)
		}
		out[product] = append(out[product], Build{Version: w.Version, CreatedAt: t.UTC()})
		return nil
	}
	for _, w := range raw[Forever] {
		if err := add(Forever, w); err != nil {
			return nil, err
		}
	}
	for _, w := range raw[ClassicEra] {
		if err := add(ClassicEra, w); err != nil {
			return nil, err
		}
	}
	for _, w := range raw["wow_classic_beta"] {
		if strings.HasPrefix(w.Version, "1.60.") {
			if err := add(ForeverBeta, w); err != nil {
				return nil, err
			}
		}
	}
	if len(out[Forever]) == 0 || len(out[ClassicEra]) == 0 {
		return nil, fmt.Errorf("wago builds: no %s or %s builds listed", Forever, ClassicEra)
	}
	return out, nil
}

// Merge adds the builds in listed that s does not have, stamped now, and
// returns them per product. Builds are kept oldest first by build number.
func (s *State) Merge(listed map[string][]Build, now time.Time) map[string][]Build {
	added := map[string][]Build{}
	for p, bs := range listed {
		have := map[string]bool{}
		for _, b := range s.Products[p] {
			have[b.Version] = true
		}
		for _, b := range bs {
			if have[b.Version] {
				continue
			}
			have[b.Version] = true
			b.FirstSeen = now.UTC()
			s.Products[p] = append(s.Products[p], b)
			added[p] = append(added[p], b)
		}
		sort.SliceStable(s.Products[p], func(i, j int) bool { return s.Products[p][i].Number() < s.Products[p][j].Number() })
	}
	return added
}

// URL is wago.tools' build list.
const URL = "https://wago.tools/api/builds"

// Result is what Detect found.
type Result struct {
	New     map[string][]string // versions added, per product
	Forever string              // newest Forever build
	Era     string              // newest Classic Era build
}

// Detect reads the build list and records new builds; it writes the state
// only when something was added.
func Detect(ctx context.Context, st blob.Store, c *fetch.Client, now time.Time) (Result, error) {
	s, err := Load(ctx, st)
	if err != nil {
		return Result{}, err
	}
	body, err := c.Get(ctx, URL)
	if err != nil {
		return Result{}, err
	}
	listed, err := Parse(body)
	if err != nil {
		return Result{}, err
	}
	added := s.Merge(listed, now)
	res := Result{New: map[string][]string{}}
	for p, bs := range added {
		for _, b := range bs {
			res.New[p] = append(res.New[p], b.Version)
		}
	}
	if len(added) > 0 {
		b, err := json.MarshalIndent(s, "", " ")
		if err != nil {
			return Result{}, err
		}
		if err := st.Put(ctx, Key, b, "application/json"); err != nil {
			return Result{}, err
		}
	}
	f, _ := s.Latest(Forever)
	e, _ := s.Latest(ClassicEra)
	res.Forever, res.Era = f.Version, e.Version
	return res, nil
}
