// Package index is stage 3: for a Forever build it compares every
// snapshotted table with the Classic Era build and with the previous Forever
// build, and writes entities/build=<f>/era=<e>/:
//
//	entities.parquet  one row per entity (item, spell, talent, ...): in which
//	                  game it exists, its status against Classic Era (new,
//	                  changed, same, classic_only) and against the previous
//	                  Forever build (new, changed, same, removed), and the
//	                  first Forever build it appeared in
//	changes.parquet   one row per changed column of a changed row
//	_done.json        written last; an index with it is never redone
//
// Only columns both builds have are compared. A row the other build lacks is
// a change of column "(row)", "added" or "removed".
package index

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/parquet-go/parquet-go"

	"homelab/wow-corpus/internal/blob"
	"homelab/wow-corpus/internal/builds"
	"homelab/wow-corpus/internal/snapshot"
)

// Statuses.
const (
	New         = "new"
	Changed     = "changed"
	Same        = "same"
	ClassicOnly = "classic_only"
	Removed     = "removed"
)

// Entity is a row of entities.parquet.
type Entity struct {
	Kind      string `parquet:"kind"`
	ID        int64  `parquet:"id"`
	Name      string `parquet:"name"`     // Forever's name, else Classic Era's
	EraName   string `parquet:"era_name"` // Classic Era's name, if it differs
	InForever bool   `parquet:"in_forever"`
	InEra     bool   `parquet:"in_era"`
	VsEra     string `parquet:"vs_era"`
	VsPrev    string `parquet:"vs_prev"` // "" for the first build
	FirstSeen string `parquet:"first_seen"`
}

// Change is a row of changes.parquet.
type Change struct {
	Compare string `parquet:"compare"` // "era" or "prev"
	Kind    string `parquet:"kind"`
	ID      int64  `parquet:"id"`
	Table   string `parquet:"table"`
	RowID   int64  `parquet:"row_id"`
	Column  string `parquet:"column"`
	Old     string `parquet:"old"`
	New     string `parquet:"new"`
	// Minor: a column that differs for reasons of client layout, not game
	// rules (see Minor); kept, but it does not make an entity changed.
	Minor bool `parquet:"minor"`
}

// minorRE matches the columns that differ between the clients in bulk without
// a change a player would notice: attribute and flag bit sets, the float copy
// of base points, expansion and content tuning ids, art, sound and editor
// fields. Found by counting changes between Classic Era and Forever.
var minorRE = regexp.MustCompile(`^(Attributes_\d+|Flags(_\d+)?|MountFlags|ExpansionID|ContentTuningID|EffectBasePointsF|Variance|BaseLevel|StatPercentEditor_\d+|TradeSkillCategoryID|Material|SheatheType|.*(Visual|Icon|Sound|FileData|Anim|Model|Music|Ambience).*)$`)

// Minor reports whether a column's changes are minor.
func Minor(column string) bool { return minorRE.MatchString(column) }

// Done is _done.json.
type Done struct {
	Forever  string         `json:"forever"`
	Era      string         `json:"era"`
	Prev     string         `json:"prev,omitempty"`
	At       time.Time      `json:"at"`
	Entities int            `json:"entities"`
	Changes  int            `json:"changes"`
	Counts   map[string]int `json:"counts"` // "vs_era:new" -> n, ...
}

// Prefix is the index's directory.
func Prefix(forever, era string) string {
	return fmt.Sprintf("entities/build=%s/era=%s/", forever, era)
}

type key struct {
	kind string
	id   int64
}

type ent struct {
	name, eraName   string
	inF, inE, inP   bool
	chgEra, chgPrev bool
}

type table struct {
	cols map[string]int
	rows map[int64][]string
	ent  map[int64]int64 // row id -> entity id
	has  map[int64]bool  // entity ids present
}

func load(ctx context.Context, st blob.Store, product, version string, spec snapshot.Spec) (*table, error) {
	header, rows, err := snapshot.ReadTable(ctx, st, product, version, spec.Table)
	if errors.Is(err, blob.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	t := &table{cols: map[string]int{}, rows: map[int64][]string{}, ent: map[int64]int64{}, has: map[int64]bool{}}
	for i, h := range header {
		t.cols[h] = i
	}
	idc, ok := t.cols["ID"]
	if !ok {
		return nil, fmt.Errorf("%s %s: no ID column", version, spec.Table)
	}
	ec := idc
	if spec.EntityCol != "" {
		if ec, ok = t.cols[spec.EntityCol]; !ok {
			return nil, fmt.Errorf("%s %s: no %s column", version, spec.Table, spec.EntityCol)
		}
	}
	for _, r := range rows {
		if idc >= len(r) || ec >= len(r) {
			continue
		}
		id, err1 := strconv.ParseInt(r[idc], 10, 64)
		eid, err2 := strconv.ParseInt(r[ec], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		t.rows[id] = r
		t.ent[id] = eid
		t.has[eid] = true
	}
	return t, nil
}

func (t *table) get(r []string, col string) string {
	if i, ok := t.cols[col]; ok && i < len(r) {
		return r[i]
	}
	return ""
}

// compare records the differences of a against b (a is the newer side) as
// changes labelled cmp, and marks the entities it touches with mark.
func compare(cmp string, spec snapshot.Spec, a, b *table, ents map[key]*ent, mark func(*ent), out *[]Change) {
	var common []string
	for c := range a.cols {
		if _, ok := b.cols[c]; ok && c != "ID" {
			common = append(common, c)
		}
	}
	sort.Strings(common)
	for id, ra := range a.rows {
		k := key{spec.Kind, a.ent[id]}
		rb, ok := b.rows[id]
		if !ok {
			// A new row of an entity the other side has is a change; a new
			// entity is reported by its status alone.
			if e := ents[k]; e != nil && hasEntity(b, a.ent[id]) {
				mark(e)
				*out = append(*out, Change{Compare: cmp, Kind: spec.Kind, ID: k.id, Table: spec.Table, RowID: id, Column: "(row)", New: "added"})
			}
			continue
		}
		for _, c := range common {
			va, vb := a.get(ra, c), b.get(rb, c)
			if va != vb {
				minor := Minor(c)
				if !minor {
					mark(ents[k])
				}
				*out = append(*out, Change{Compare: cmp, Kind: spec.Kind, ID: k.id, Table: spec.Table, RowID: id, Column: c, Old: vb, New: va, Minor: minor})
			}
		}
	}
	for id := range b.rows {
		if _, ok := a.rows[id]; ok {
			continue
		}
		k := key{spec.Kind, b.ent[id]}
		if e := ents[k]; e != nil && hasEntity(a, b.ent[id]) {
			mark(e)
			*out = append(*out, Change{Compare: cmp, Kind: spec.Kind, ID: k.id, Table: spec.Table, RowID: id, Column: "(row)", Old: "removed"})
		}
	}
}

func hasEntity(t *table, eid int64) bool { return t.has[eid] }

// Build indexes Forever build f against Classic Era build e and the previous
// Forever build prev ("" for none). It does nothing if the index exists.
func Build(ctx context.Context, st blob.Store, f, e, prev string, now time.Time) (*Done, error) {
	pre := Prefix(f, e)
	if ok, err := st.Exists(ctx, pre+"_done.json"); err != nil || ok {
		return nil, err
	}
	ents := map[key]*ent{}
	get := func(k key) *ent {
		if ents[k] == nil {
			ents[k] = &ent{}
		}
		return ents[k]
	}
	var changes []Change
	for _, spec := range snapshot.Tables {
		ft, err := load(ctx, st, builds.Forever, f, spec)
		if err != nil {
			return nil, err
		}
		et, err := load(ctx, st, builds.ClassicEra, e, spec)
		if err != nil {
			return nil, err
		}
		var pt *table
		if prev != "" {
			if pt, err = load(ctx, st, builds.Forever, prev, spec); err != nil {
				return nil, err
			}
		}
		if ft != nil {
			for id, r := range ft.rows {
				x := get(key{spec.Kind, ft.ent[id]})
				x.inF = true
				if spec.NameCol != "" && x.name == "" {
					x.name = ft.get(r, spec.NameCol)
				}
			}
		}
		if et != nil {
			for id, r := range et.rows {
				x := get(key{spec.Kind, et.ent[id]})
				x.inE = true
				if spec.NameCol != "" && x.eraName == "" {
					x.eraName = et.get(r, spec.NameCol)
				}
			}
		}
		if pt != nil {
			for id := range pt.rows {
				get(key{spec.Kind, pt.ent[id]}).inP = true
			}
		}
		if ft != nil && et != nil {
			compare("era", spec, ft, et, ents, func(x *ent) { x.chgEra = true }, &changes)
		}
		if ft != nil && pt != nil {
			compare("prev", spec, ft, pt, ents, func(x *ent) { x.chgPrev = true }, &changes)
		}
	}

	firstSeen := map[key]string{}
	if prev != "" {
		pe, err := LoadLatestEntities(ctx, st, prev)
		if err != nil && !errors.Is(err, blob.ErrNotFound) {
			return nil, err
		}
		for _, x := range pe {
			if x.FirstSeen != "" {
				firstSeen[key{x.Kind, x.ID}] = x.FirstSeen
			}
		}
	}

	done := &Done{Forever: f, Era: e, Prev: prev, At: now.UTC(), Counts: map[string]int{}}
	out := make([]Entity, 0, len(ents))
	for k, x := range ents {
		if !x.inF && !x.inE {
			continue // only in the previous build: reported by VsPrev below
		}
		row := Entity{Kind: k.kind, ID: k.id, Name: x.name, InForever: x.inF, InEra: x.inE}
		if row.Name == "" {
			row.Name = x.eraName
		}
		if x.eraName != row.Name {
			row.EraName = x.eraName
		}
		switch {
		case x.inF && !x.inE:
			row.VsEra = New
		case !x.inF:
			row.VsEra = ClassicOnly
		case x.chgEra:
			row.VsEra = Changed
		default:
			row.VsEra = Same
		}
		if prev != "" {
			switch {
			case x.inF && !x.inP:
				row.VsPrev = New
			case !x.inF && x.inP:
				row.VsPrev = Removed
			case x.chgPrev:
				row.VsPrev = Changed
			case x.inF:
				row.VsPrev = Same
			}
		}
		if x.inF {
			row.FirstSeen = firstSeen[k]
			if row.FirstSeen == "" {
				row.FirstSeen = f
			}
		}
		done.Counts["vs_era:"+row.VsEra]++
		if row.VsPrev != "" {
			done.Counts["vs_prev:"+row.VsPrev]++
		}
		out = append(out, row)
	}
	// Entities only the previous build had.
	for k, x := range ents {
		if x.inP && !x.inF && !x.inE {
			out = append(out, Entity{Kind: k.kind, ID: k.id, VsPrev: Removed})
			done.Counts["vs_prev:"+Removed]++
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].ID < out[j].ID
	})
	sort.SliceStable(changes, func(i, j int) bool {
		a, b := changes[i], changes[j]
		if a.Compare != b.Compare {
			return a.Compare < b.Compare
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		if a.Table != b.Table {
			return a.Table < b.Table
		}
		if a.RowID != b.RowID {
			return a.RowID < b.RowID
		}
		return a.Column < b.Column
	})
	done.Entities, done.Changes = len(out), len(changes)
	for name, rows := range map[string]any{"entities.parquet": out, "changes.parquet": changes} {
		b, err := writeParquet(rows)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if err := st.Put(ctx, pre+name, b, "application/vnd.apache.parquet"); err != nil {
			return nil, err
		}
	}
	b, err := json.MarshalIndent(done, "", " ")
	if err != nil {
		return nil, err
	}
	if err := st.Put(ctx, pre+"_done.json", b, "application/json"); err != nil {
		return nil, err
	}
	return done, nil
}

func writeParquet(rows any) ([]byte, error) {
	var buf bytes.Buffer
	var err error
	switch r := rows.(type) {
	case []Entity:
		err = writeRows(&buf, r)
	case []Change:
		err = writeRows(&buf, r)
	default:
		return nil, fmt.Errorf("unknown rows %T", rows)
	}
	return buf.Bytes(), err
}

func writeRows[T any](buf *bytes.Buffer, rows []T) error {
	w := parquet.NewGenericWriter[T](buf, parquet.Compression(&parquet.Zstd))
	if _, err := w.Write(rows); err != nil {
		return err
	}
	return w.Close()
}

func readRows[T any](b []byte) ([]T, error) {
	return parquet.Read[T](bytes.NewReader(b), int64(len(b)))
}

// Latest returns the newest completed index of Forever build f (any Classic
// Era build), as its prefix, or blob.ErrNotFound.
func Latest(ctx context.Context, st blob.Store, f string) (string, error) {
	keys, err := st.List(ctx, fmt.Sprintf("entities/build=%s/", f))
	if err != nil {
		return "", err
	}
	best, bestN := "", -1
	for _, k := range keys {
		if !strings.HasSuffix(k, "/_done.json") {
			continue
		}
		pre := strings.TrimSuffix(k, "_done.json")
		era := strings.TrimSuffix(pre[strings.Index(pre, "era=")+4:], "/")
		if n := (builds.Build{Version: era}).Number(); n > bestN {
			best, bestN = pre, n
		}
	}
	if best == "" {
		return "", blob.ErrNotFound
	}
	return best, nil
}

// LoadLatestEntities reads the entities of f's newest index.
func LoadLatestEntities(ctx context.Context, st blob.Store, f string) ([]Entity, error) {
	pre, err := Latest(ctx, st, f)
	if err != nil {
		return nil, err
	}
	b, err := st.Get(ctx, pre+"entities.parquet")
	if err != nil {
		return nil, err
	}
	return readRows[Entity](b)
}

// LoadLatestChanges reads the changes of f's newest index.
func LoadLatestChanges(ctx context.Context, st blob.Store, f string) ([]Change, error) {
	pre, err := Latest(ctx, st, f)
	if err != nil {
		return nil, err
	}
	b, err := st.Get(ctx, pre+"changes.parquet")
	if err != nil {
		return nil, err
	}
	return readRows[Change](b)
}

// Job is an index to build.
type Job struct{ Forever, Era, Prev string }

// Pending lists the indexes to build, oldest first: each snapshotted Forever
// build without any index, and the newest Forever build against the newest
// snapshotted Classic Era build. A build's prev is the snapshotted Forever
// build before it.
func Pending(ctx context.Context, st blob.Store, s *builds.State) ([]Job, error) {
	era := ""
	eb := s.Products[builds.ClassicEra]
	for i := len(eb) - 1; i >= 0 && era == ""; i-- {
		if _, err := snapshot.LoadManifest(ctx, st, builds.ClassicEra, eb[i].Version); err == nil {
			era = eb[i].Version
		} else if !errors.Is(err, blob.ErrNotFound) {
			return nil, err
		}
	}
	if era == "" {
		return nil, nil
	}
	var done []string
	for _, b := range s.Products[builds.Forever] {
		if _, err := snapshot.LoadManifest(ctx, st, builds.Forever, b.Version); err == nil {
			done = append(done, b.Version)
		} else if !errors.Is(err, blob.ErrNotFound) {
			return nil, err
		}
	}
	var out []Job
	for i, f := range done {
		prev := ""
		if i > 0 {
			prev = done[i-1]
		}
		latest := i == len(done)-1
		if latest {
			if ok, err := st.Exists(ctx, Prefix(f, era)+"_done.json"); err != nil {
				return nil, err
			} else if !ok {
				out = append(out, Job{f, era, prev})
			}
			continue
		}
		if _, err := Latest(ctx, st, f); errors.Is(err, blob.ErrNotFound) {
			out = append(out, Job{f, era, prev})
		} else if err != nil {
			return nil, err
		}
	}
	return out, nil
}
