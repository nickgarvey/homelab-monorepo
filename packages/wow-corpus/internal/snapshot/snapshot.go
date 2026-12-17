// Package snapshot is stage 2: it saves a client build's tables, as
// wago.tools exports them (CSV, gzipped), under
// client/product=<p>/build=<v>/<Table>.csv.gz. The build's _manifest.json is
// written last and marks the snapshot complete; a build with a manifest is
// never fetched again. A table that shrinks below MinShare of the previous
// snapshot's rows refuses the build (_rejected.json) instead.
package snapshot

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"time"

	"homelab/wow-corpus/internal/blob"
	"homelab/wow-corpus/internal/builds"
	"homelab/wow-corpus/internal/fetch"
)

// Spec is a table and the entity its rows belong to.
type Spec struct {
	Table string
	Kind  string // entity kind: item, spell, talent, trait, zone, itemset, quest
	// EntityCol holds the entity's id; "" means the row's own ID.
	EntityCol string
	// NameCol is the entity's display name, for tables that have one.
	NameCol string
}

// Tables are the tables snapshotted for every build. Rows are keyed by
// their ID column; child tables (SpellEffect, ...) point at their spell.
var Tables = []Spec{
	{Table: "ItemSparse", Kind: "item", NameCol: "Display_lang"},
	{Table: "Item", Kind: "item"},
	{Table: "ItemSet", Kind: "itemset", NameCol: "Name_lang"},
	{Table: "SpellName", Kind: "spell", NameCol: "Name_lang"},
	{Table: "Spell", Kind: "spell"},
	{Table: "SpellEffect", Kind: "spell", EntityCol: "SpellID"},
	{Table: "SpellMisc", Kind: "spell", EntityCol: "SpellID"},
	{Table: "SpellLevels", Kind: "spell", EntityCol: "SpellID"},
	{Table: "SpellCooldowns", Kind: "spell", EntityCol: "SpellID"},
	{Table: "SpellPower", Kind: "spell", EntityCol: "SpellID"},
	{Table: "SpellReagents", Kind: "spell", EntityCol: "SpellID"},
	{Table: "SkillLineAbility", Kind: "spell", EntityCol: "Spell"},
	{Table: "Talent", Kind: "talent"},
	{Table: "TraitDefinition", Kind: "trait", NameCol: "OverrideName_lang"},
	{Table: "AreaTable", Kind: "zone", NameCol: "AreaName_lang"},
	{Table: "QuestV2", Kind: "quest"},
}

// MinShare is the least share of the previous snapshot's rows a table may
// keep (as wow-gamedata's gate).
const MinShare = 0.9

// TableInfo describes a saved table.
type TableInfo struct {
	Rows    int      `json:"rows"`
	Bytes   int      `json:"bytes"`
	SHA256  string   `json:"sha256"` // of the CSV, before gzip
	Columns []string `json:"columns"`
}

// Manifest is _manifest.json.
type Manifest struct {
	Product   string               `json:"product"`
	Version   string               `json:"version"`
	FetchedAt time.Time            `json:"fetched_at"`
	Tables    map[string]TableInfo `json:"tables"`
	Missing   []string             `json:"missing,omitempty"` // tables wago.tools has no export of for this build
}

// Prefix is the build's directory.
func Prefix(product, version string) string {
	return fmt.Sprintf("client/product=%s/build=%s/", product, version)
}

// TableKey is a table's object.
func TableKey(product, version, table string) string {
	return Prefix(product, version) + table + ".csv.gz"
}

// LoadManifest returns the build's manifest, or blob.ErrNotFound.
func LoadManifest(ctx context.Context, st blob.Store, product, version string) (*Manifest, error) {
	b, err := st.Get(ctx, Prefix(product, version)+"_manifest.json")
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// ErrRejected marks a build the gate refused.
var ErrRejected = errors.New("snapshot rejected")

// CSVURL is wago.tools' export of a table at a build (allowed by its
// robots.txt: /db2/*/csv?).
func CSVURL(table, version string) string {
	return fmt.Sprintf("https://wago.tools/db2/%s/csv?build=%s", url.PathEscape(table), url.QueryEscape(version))
}

// Take snapshots one build. prev is the previous snapshot of the same
// product, or nil. It returns (nil, nil) if the build was already done or
// refused earlier.
func Take(ctx context.Context, st blob.Store, c *fetch.Client, product, version string, prev *Manifest, now time.Time) (*Manifest, error) {
	pre := Prefix(product, version)
	for _, done := range []string{"_manifest.json", "_rejected.json"} {
		ok, err := st.Exists(ctx, pre+done)
		if err != nil {
			return nil, err
		}
		if ok {
			return nil, nil
		}
	}
	m := &Manifest{Product: product, Version: version, FetchedAt: now.UTC(), Tables: map[string]TableInfo{}}
	var problems []string
	for _, spec := range Tables {
		body, err := c.Get(ctx, CSVURL(spec.Table, version))
		if errors.Is(err, fetch.ErrNotFound) {
			m.Missing = append(m.Missing, spec.Table)
			continue
		}
		if err != nil {
			return nil, err
		}
		info, err := inspect(body)
		if err != nil {
			return nil, fmt.Errorf("%s %s: %w", spec.Table, version, err)
		}
		if prev != nil {
			if p, ok := prev.Tables[spec.Table]; ok && float64(info.Rows) < MinShare*float64(p.Rows) {
				problems = append(problems, fmt.Sprintf("%s: %d rows, previous build %s had %d", spec.Table, info.Rows, prev.Version, p.Rows))
			}
		}
		gz, err := gzipBytes(body)
		if err != nil {
			return nil, err
		}
		if err := st.Put(ctx, TableKey(product, version, spec.Table), gz, "application/gzip"); err != nil {
			return nil, err
		}
		m.Tables[spec.Table] = info
	}
	if prev != nil {
		for t := range prev.Tables {
			if _, ok := m.Tables[t]; !ok {
				problems = append(problems, fmt.Sprintf("%s: missing, previous build %s had it", t, prev.Version))
			}
		}
	}
	if len(problems) > 0 {
		b, _ := json.MarshalIndent(map[string]any{"at": now.UTC(), "problems": problems}, "", " ")
		if err := st.Put(ctx, pre+"_rejected.json", b, "application/json"); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %s %s: %v", ErrRejected, product, version, problems)
	}
	b, err := json.MarshalIndent(m, "", " ")
	if err != nil {
		return nil, err
	}
	if err := st.Put(ctx, pre+"_manifest.json", b, "application/json"); err != nil {
		return nil, err
	}
	return m, nil
}

func inspect(body []byte) (TableInfo, error) {
	r := csv.NewReader(bytes.NewReader(body))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	r.ReuseRecord = true
	header, err := r.Read()
	if err != nil {
		return TableInfo{}, fmt.Errorf("header: %w", err)
	}
	info := TableInfo{Columns: append([]string(nil), header...), Bytes: len(body)}
	hasID := false
	for _, h := range header {
		if h == "ID" {
			hasID = true
		}
	}
	if !hasID {
		return TableInfo{}, fmt.Errorf("no ID column in %v", header)
	}
	for {
		_, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return TableInfo{}, err
		}
		info.Rows++
	}
	sum := sha256.Sum256(body)
	info.SHA256 = hex.EncodeToString(sum[:])
	return info, nil
}

func gzipBytes(b []byte) ([]byte, error) {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := w.Write(b); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ReadTable returns a saved table's header and rows.
func ReadTable(ctx context.Context, st blob.Store, product, version, table string) ([]string, [][]string, error) {
	gz, err := st.Get(ctx, TableKey(product, version, table))
	if err != nil {
		return nil, nil, err
	}
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return nil, nil, err
	}
	r := csv.NewReader(zr)
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	all, err := r.ReadAll()
	if err != nil {
		return nil, nil, fmt.Errorf("%s %s %s: %w", product, version, table, err)
	}
	if len(all) == 0 {
		return nil, nil, fmt.Errorf("%s %s %s: empty", product, version, table)
	}
	return all[0], all[1:], nil
}

// Job is a build to snapshot.
type Job struct{ Product, Version string }

// Pending lists the builds stage 2 should take: the newest Classic Era build
// (every index needs it), then every Forever build, oldest first, minus those with a manifest or a
// rejection.
func Pending(ctx context.Context, st blob.Store, s *builds.State) ([]Job, error) {
	var want []Job
	if e, ok := s.Latest(builds.ClassicEra); ok {
		want = append(want, Job{builds.ClassicEra, e.Version})
	}
	for _, b := range s.Products[builds.Forever] {
		want = append(want, Job{builds.Forever, b.Version})
	}
	var out []Job
	for _, w := range want {
		pre := Prefix(w.Product, w.Version)
		done := false
		for _, f := range []string{"_manifest.json", "_rejected.json"} {
			ok, err := st.Exists(ctx, pre+f)
			if err != nil {
				return nil, err
			}
			done = done || ok
		}
		if !done {
			out = append(out, w)
		}
	}
	return out, nil
}

// Previous returns the newest completed snapshot of product before version
// (by build number), or nil.
func Previous(ctx context.Context, st blob.Store, s *builds.State, product, version string) (*Manifest, error) {
	bs := s.Products[product]
	idx := -1
	for i, b := range bs {
		if b.Version == version {
			idx = i
		}
	}
	for i := idx - 1; i >= 0; i-- {
		m, err := LoadManifest(ctx, st, product, bs[i].Version)
		if errors.Is(err, blob.ErrNotFound) {
			continue
		}
		return m, err
	}
	return nil, nil
}
