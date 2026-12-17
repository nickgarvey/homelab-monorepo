// Package tag is stage 5: it splits each document into sentences, finds the
// game entities each names (by the index's item, spell, zone, item set and
// talent names), and labels each sentence that names one:
//
//	classic_value  it gives a number that is the Classic Era value of a
//	               column Forever changed, and not the Forever value: likely
//	               Classic knowledge (a heuristic: check the evidence)
//	classic_only   it names something that exists only in Classic Era
//	stale          it names something a Forever build after the document's
//	               own build changed, or a Blizzard hotfix post (internal/
//	               hotfix) changed after it was written: true when written,
//	               maybe not now
//	forever        it names something that exists only in Forever
//	shared         it names only things both games have, unchanged since
//
// The first that applies wins, in that order. A document's own row (sentence
// -1) carries the strongest label of its sentences, or "none".
//
// Claims go to claims/build=<f>/part-<stamp>.parquet, f being the Forever
// build whose index labelled them. A run tags the documents of docs parts it
// has not seen. When the index changes (a new Forever or Classic Era build),
// it also tags again the documents that name an entity the new builds
// changed, added or removed, and on new hotfix rows the documents that name
// an entity they change; the others keep their claims. A new Classic Era
// build tags everything again. The newest claims of a document's newest
// revision are the current ones (packages/wow-ah/duckdb/wow-corpus.sql).
package tag

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/parquet-go/parquet-go"

	"homelab/wow-corpus/internal/blob"
	"homelab/wow-corpus/internal/builds"
	"homelab/wow-corpus/internal/docs"
	"homelab/wow-corpus/internal/hotfix"
	"homelab/wow-corpus/internal/index"
)

// Labels, strongest first.
var Labels = []string{"classic_value", "classic_only", "stale", "forever", "shared"}

func rank(l string) int {
	for i, x := range Labels {
		if x == l {
			return i
		}
	}
	return len(Labels)
}

// Claim is a row of a claims part.
type Claim struct {
	DocKey    string    `parquet:"doc_key"`
	DocHash   string    `parquet:"doc_hash"`
	Source    string    `parquet:"source"`
	Role      string    `parquet:"role"`
	Published time.Time `parquet:"published,timestamp(millisecond)"`
	Pinned    string    `parquet:"pinned"` // the Forever build live when it was written
	Index     string    `parquet:"index"`  // the Forever build that labelled it
	Era       string    `parquet:"era"`    // the Classic Era build it was compared with
	TaggedAt  time.Time `parquet:"tagged_at,timestamp(millisecond)"`
	N         int32     `parquet:"n"` // sentence number; -1 is the document's row
	Text      string    `parquet:"text,zstd"`
	Mentions  []string  `parquet:"mentions,list"` // "kind:id" of every entity named
	Names     []string  `parquet:"names,list"`
	Label     string    `parquet:"label"`
	Evidence  []string  `parquet:"evidence,list"`
}

// rules is the version of the labelling. A state of an older version has
// every document tagged again.
const rules = 1

// State is state/tag.json.
type State struct {
	Rules    int             `json:"rules"`
	Index    string          `json:"index"`    // "<forever>/<era>" last used
	Parts    map[string]bool `json:"parts"`    // docs parts tagged
	Hotfixes map[string]bool `json:"hotfixes"` // hotfix parts taken into account
}

const stateKey = "state/tag.json"

// partRows is about how many claims a claims part holds.
const partRows = 100_000

// Model is what labelling needs from the index.
type Model struct {
	Forever, Era string
	Dict         *Dict
	ents         map[Ref]index.Entity
	changedIn    map[Ref][]string        // Forever builds whose diff changed it
	eraChanges   map[Ref][][2]string     // numeric (era, forever) values of changed columns
	eraColumns   map[Ref][]string        // the same columns' names
	hotfixes     map[string][]hotfix.Row // by name
	builds       *builds.State
}

// AddHotfixes records hotfix rows against the entities they name (the whole
// entity name, in any case).
func (m *Model) AddHotfixes(rows []hotfix.Row) {
	if m.hotfixes == nil {
		m.hotfixes = map[string][]hotfix.Row{}
	}
	for _, r := range rows {
		for _, n := range m.Dict.Exact(r.Entity) {
			m.hotfixes[n.Text] = append(m.hotfixes[n.Text], r)
		}
	}
}

// LoadModel reads the newest index of Forever build f and every earlier
// build's diff.
func LoadModel(ctx context.Context, st blob.Store, s *builds.State, f string) (*Model, error) {
	pre, err := index.Latest(ctx, st, f)
	if err != nil {
		return nil, err
	}
	era := strings.TrimSuffix(pre[strings.Index(pre, "era=")+4:], "/")
	ents, err := index.LoadLatestEntities(ctx, st, f)
	if err != nil {
		return nil, err
	}
	m := &Model{Forever: f, Era: era, Dict: NewDict(ents), ents: map[Ref]index.Entity{},
		changedIn: map[Ref][]string{}, eraChanges: map[Ref][][2]string{}, eraColumns: map[Ref][]string{}, builds: s}
	for _, e := range ents {
		m.ents[Ref{e.Kind, e.ID}] = e
	}
	for _, b := range s.Products[builds.Forever] {
		if b.Number() > (builds.Build{Version: f}).Number() {
			break
		}
		bents, err := index.LoadLatestEntities(ctx, st, b.Version)
		if errors.Is(err, blob.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, e := range bents {
			if e.VsPrev == index.Changed || e.VsPrev == index.New || e.VsPrev == index.Removed {
				r := Ref{e.Kind, e.ID}
				m.changedIn[r] = append(m.changedIn[r], b.Version)
			}
		}
	}
	chg, err := index.LoadLatestChanges(ctx, st, f)
	if err != nil {
		return nil, err
	}
	for _, c := range chg {
		if c.Compare != "era" || c.Column == "(row)" || c.Minor {
			continue
		}
		o, n := normNum(c.Old), normNum(c.New)
		if !isNum(c.Old) || !isNum(c.New) || o == n || len(o) < 2 {
			continue
		}
		r := Ref{c.Kind, c.ID}
		m.eraChanges[r] = append(m.eraChanges[r], [2]string{o, n})
		m.eraColumns[r] = append(m.eraColumns[r], c.Table+"."+c.Column)
	}
	return m, nil
}

func isNum(s string) bool { return s != "" && numberRE.FindString(s) == s }

// Affected returns the names of entities that Forever builds after old (a
// version, "" for none) up to m.Forever added, changed or removed.
func (m *Model) Affected(old string) map[string]bool {
	oldN := (builds.Build{Version: old}).Number()
	refs := map[Ref]bool{}
	for r, bs := range m.changedIn {
		for _, b := range bs {
			if (builds.Build{Version: b}).Number() > oldN {
				refs[r] = true
			}
		}
	}
	out := map[string]bool{}
	for _, n := range m.Dict.byName {
		for _, r := range n.Refs {
			if refs[r] {
				out[n.Text] = true
				break
			}
		}
	}
	return out
}

// Tag labels one document.
func (m *Model) Tag(d docs.Doc, now time.Time) []Claim {
	pinned := ""
	if b, _, ok := m.builds.At(d.Published); ok {
		pinned = b.Version
	}
	pinnedN := (builds.Build{Version: pinned}).Number()
	base := Claim{DocKey: d.Key, DocHash: d.Hash, Source: d.Source, Role: d.Role, Published: d.Published,
		Pinned: pinned, Index: m.Forever, Era: m.Era, TaggedAt: now.UTC()}
	docRow := base
	docRow.N, docRow.Text, docRow.Label = -1, d.Title, "none"
	out := []Claim{}
	text := d.Text
	if d.Title != "" {
		text = d.Title + "\n" + text
	}
	for i, s := range Sentences(text) {
		names := m.Dict.Find(s)
		if len(names) == 0 {
			continue
		}
		c := base
		c.N, c.Text, c.Label = int32(i), s, "shared"
		nums := map[string]bool{}
		for _, x := range Numbers(s) {
			nums[x] = true
		}
		set := func(label, ev string) {
			if rank(label) < rank(c.Label) {
				c.Label = label
			}
			c.Evidence = append(c.Evidence, ev)
		}
		for _, n := range names {
			c.Names = append(c.Names, n.Text)
			for _, r := range n.Refs {
				c.Mentions = append(c.Mentions, fmt.Sprintf("%s:%d", r.Kind, r.ID))
			}
			switch {
			case !n.InForever && n.InEra:
				set("classic_only", fmt.Sprintf("%q exists only in Classic Era", n.Text))
			case n.InForever && !n.InEra:
				set("forever", fmt.Sprintf("%q is new in Forever", n.Text))
			}
			// One line for the newest hotfix after the document, not one per
			// entity of the name (a spell has an id per rank).
			if !d.Published.IsZero() {
				var last *hotfix.Row
				for i, h := range m.hotfixes[n.Text] {
					if h.DocKey != d.Key && h.Effective.After(d.Published) && (last == nil || h.Effective.After(last.Effective)) {
						last = &m.hotfixes[n.Text][i]
					}
				}
				if last != nil {
					set("stale", fmt.Sprintf("%q hotfixed %s: %s (%s)", n.Text, last.Effective.UTC().Format("2006-01-02"), last.Change, last.URL))
				}
			}
			for _, r := range n.Refs {
				if pinned != "" {
					for _, b := range m.changedIn[r] {
						if bn := (builds.Build{Version: b}).Number(); bn > pinnedN {
							set("stale", fmt.Sprintf("%q (%s %d) changed in build %s, after %s", n.Text, r.Kind, r.ID, b, pinned))
							break
						}
					}
				}
				if len(nums) == 0 {
					continue
				}
				forever := map[string]bool{}
				for _, v := range m.eraChanges[r] {
					forever[v[1]] = true
				}
				for j, v := range m.eraChanges[r] {
					if nums[v[0]] && !forever[v[0]] {
						set("classic_value", fmt.Sprintf("%q (%s %d): %s is %s in Forever, %s in Classic Era; the text says %s",
							n.Text, r.Kind, r.ID, m.eraColumns[r][j], v[1], v[0], v[0]))
						break
					}
				}
			}
		}
		sort.Strings(c.Mentions)
		if rank(c.Label) < rank(docRow.Label) || docRow.Label == "none" {
			docRow.Label = c.Label
		}
		out = append(out, c)
	}
	return append([]Claim{docRow}, out...)
}

// Result is what a run did.
type Result struct {
	Index   string         `json:"index"`
	Docs    int            `json:"docs"`
	Retag   int            `json:"retagged"`
	Claims  int            `json:"claims"`
	Labels  map[string]int `json:"labels"`
	Parts   []string       `json:"parts,omitempty"`
	Skipped string         `json:"skipped,omitempty"`
}

// Run tags new documents, and documents the index's changes touch.
func Run(ctx context.Context, st blob.Store, now time.Time) (Result, error) {
	s, err := builds.Load(ctx, st)
	if err != nil {
		return Result{}, err
	}
	// The newest Forever build with an index (a backfill may not have reached
	// the newest build yet).
	var m *Model
	fb := s.Products[builds.Forever]
	for i := len(fb) - 1; i >= 0 && m == nil; i-- {
		m, err = LoadModel(ctx, st, s, fb[i].Version)
		if errors.Is(err, blob.ErrNotFound) {
			m, err = nil, nil
			continue
		}
		if err != nil {
			return Result{}, err
		}
	}
	if m == nil {
		return Result{Skipped: "no index yet"}, nil
	}
	ts := &State{Parts: map[string]bool{}}
	if b, err := st.Get(ctx, stateKey); err == nil {
		if err := json.Unmarshal(b, ts); err != nil {
			return Result{}, err
		}
		if ts.Parts == nil {
			ts.Parts = map[string]bool{}
		}
	} else if !errors.Is(err, blob.ErrNotFound) {
		return Result{}, err
	}
	if ts.Hotfixes == nil {
		ts.Hotfixes = map[string]bool{}
	}
	cur := m.Forever + "/" + m.Era
	res := Result{Index: cur, Labels: map[string]int{}}
	affected := map[string]bool{}
	all := false
	if ts.Rules != rules {
		all = true
	}
	if ts.Index != "" && ts.Index != cur {
		oldF, oldE, _ := strings.Cut(ts.Index, "/")
		if oldE != m.Era {
			all = true
		} else {
			affected = m.Affected(oldF)
		}
	}
	// Every post's current hotfix rows label the claims; the entities in
	// parts not seen before mark the documents naming them for tagging again.
	hrows, err := hotfix.Current(ctx, st)
	if err != nil {
		return Result{}, err
	}
	m.AddHotfixes(hrows)
	hparts, err := hotfix.Parts(ctx, st)
	if err != nil {
		return Result{}, err
	}
	for _, p := range hparts {
		if ts.Hotfixes[p] {
			continue
		}
		rows, err := hotfix.ReadPart(ctx, st, p)
		if err != nil {
			return Result{}, err
		}
		for _, r := range rows {
			for _, n := range m.Dict.Exact(r.Entity) {
				affected[n.Text] = true
			}
		}
		ts.Hotfixes[p] = true
	}
	// The newest revision of every document, per source.
	latest := map[string]map[string]string{}
	parts, err := docs.Parts(ctx, st)
	if err != nil {
		return Result{}, err
	}
	var claims []Claim
	flush := func() error {
		if len(claims) == 0 {
			return nil
		}
		var buf bytes.Buffer
		w := parquet.NewGenericWriter[Claim](&buf, parquet.Compression(&parquet.Zstd))
		if _, err := w.Write(claims); err != nil {
			return err
		}
		if err := w.Close(); err != nil {
			return err
		}
		part := fmt.Sprintf("claims/build=%s/part-%s-%03d.parquet", m.Forever, now.UTC().Format("20060102T150405Z"), len(res.Parts))
		if err := st.Put(ctx, part, buf.Bytes(), "application/vnd.apache.parquet"); err != nil {
			return err
		}
		res.Parts = append(res.Parts, part)
		claims = nil
		return nil
	}
	for _, p := range parts {
		isNew := !ts.Parts[p]
		if !isNew && !all && len(affected) == 0 {
			continue
		}
		ds, err := docs.ReadPart(ctx, st, p)
		if err != nil {
			return Result{}, err
		}
		for _, d := range ds {
			if latest[d.Source] == nil {
				dst, err := docs.LoadState(ctx, st, d.Source)
				if err != nil {
					return Result{}, err
				}
				latest[d.Source] = dst.Hashes
			}
			if latest[d.Source][d.Key] != d.Hash {
				continue // an older revision
			}
			switch {
			case isNew:
				res.Docs++
			case all || m.Dict.Contains(d.Title+"\n"+d.Text, affected):
				res.Retag++
			default:
				continue
			}
			for _, c := range m.Tag(d, now) {
				if c.N >= 0 {
					res.Claims++
					res.Labels[c.Label]++
				}
				claims = append(claims, c)
			}
		}
		ts.Parts[p] = true
		if len(claims) >= partRows {
			if err := flush(); err != nil {
				return Result{}, err
			}
		}
	}
	if err := flush(); err != nil {
		return Result{}, err
	}
	ts.Index = cur
	ts.Rules = rules
	b, err := json.Marshal(ts)
	if err != nil {
		return Result{}, err
	}
	return res, st.Put(ctx, stateKey, b, "application/json")
}
