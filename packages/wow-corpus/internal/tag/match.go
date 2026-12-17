package tag

import (
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"

	"homelab/wow-corpus/internal/index"
)

// Ref is an entity a name can mean.
type Ref struct {
	Kind string
	ID   int64
}

// Name is a dictionary entry: a display name and every entity it names.
type Name struct {
	Text      string
	Refs      []Ref
	InForever bool // some entity of this name is in Forever
	InEra     bool // some entity of this name is in Classic Era
	toks      []string
}

// Dict finds entity names in text.
type Dict struct {
	byFirst map[string][]*Name
	byName  map[string]*Name
}

var wordRE = regexp.MustCompile(`[\p{L}\p{N}]+(?:['’\-][\p{L}\p{N}]+)*`)

type tok struct {
	lower, orig string
}

func tokens(s string) []tok {
	ws := wordRE.FindAllString(strings.ReplaceAll(s, "’", "'"), -1)
	out := make([]tok, len(ws))
	for i, w := range ws {
		out[i] = tok{strings.ToLower(w), w}
	}
	return out
}

// usable rejects internal and generic names: test and placeholder entries,
// and one-word spell names, which are mostly ordinary words (Charge,
// Healing). One-word names of other kinds must be six letters or more.
func usable(name, kind string) bool {
	if len(name) < 4 {
		return false
	}
	for _, bad := range []string{"DNT", "[", "(", "TEST", "Test ", "zz", "Deprecated", "OLD", "Unused", "QA ", "<", "Placeholder"} {
		if strings.Contains(name, bad) {
			return false
		}
	}
	ts := tokens(name)
	if len(ts) == 0 {
		return false
	}
	if len(ts) == 1 {
		if kind == "spell" || len(ts[0].orig) < 6 {
			return false
		}
	}
	return unicode.IsUpper([]rune(ts[0].orig)[0])
}

// NewDict builds the dictionary from an index's entities: Forever and
// Classic Era names alike.
func NewDict(ents []index.Entity) *Dict {
	d := &Dict{byFirst: map[string][]*Name{}, byName: map[string]*Name{}}
	add := func(text string, e index.Entity) {
		if !usable(text, e.Kind) {
			return
		}
		n := d.byName[text]
		if n == nil {
			n = &Name{Text: text}
			for _, t := range tokens(text) {
				n.toks = append(n.toks, t.lower)
			}
			d.byName[text] = n
			d.byFirst[n.toks[0]] = append(d.byFirst[n.toks[0]], n)
		}
		n.Refs = append(n.Refs, Ref{e.Kind, e.ID})
		n.InForever = n.InForever || e.InForever
		n.InEra = n.InEra || e.InEra
	}
	for _, e := range ents {
		if e.Name != "" {
			add(e.Name, e)
		}
		if e.EraName != "" {
			add(e.EraName, e)
		}
	}
	for _, ns := range d.byFirst {
		sort.Slice(ns, func(i, j int) bool { return len(ns[i].toks) > len(ns[j].toks) })
	}
	return d
}

// Len is the number of names.
func (d *Dict) Len() int { return len(d.byName) }

// Exact returns the names that are all of s, in any case.
func (d *Dict) Exact(s string) []*Name {
	var want []string
	for _, t := range tokens(s) {
		want = append(want, t.lower)
	}
	if len(want) == 0 {
		return nil
	}
	var out []*Name
	for _, n := range d.byFirst[want[0]] {
		if slices.Equal(n.toks, want) {
			out = append(out, n)
		}
	}
	return out
}

// Find returns the names in s, longest match first at each word, each once.
// A one-word name must match its case exactly; longer names match any case.
func (d *Dict) Find(s string) []*Name {
	ts := tokens(s)
	seen := map[*Name]bool{}
	var out []*Name
	for i := 0; i < len(ts); {
		matched := 0
		for _, n := range d.byFirst[ts[i].lower] {
			if i+len(n.toks) > len(ts) {
				continue
			}
			ok := true
			for j, w := range n.toks {
				if ts[i+j].lower != w {
					ok = false
					break
				}
			}
			if ok && len(n.toks) == 1 && ts[i].orig != n.Text {
				ok = false
			}
			if ok {
				if !seen[n] {
					seen[n] = true
					out = append(out, n)
				}
				matched = len(n.toks)
				break
			}
		}
		if matched > 0 {
			i += matched
		} else {
			i++
		}
	}
	return out
}

// Contains reports whether s mentions any of names (a set of name texts).
func (d *Dict) Contains(s string, names map[string]bool) bool {
	for _, n := range d.Find(s) {
		if names[n.Text] {
			return true
		}
	}
	return false
}

var sentenceRE = regexp.MustCompile(`(?:[.!?]+["')\]]*\s+|\n+)`)

// Sentences splits text into sentences and lines.
func Sentences(text string) []string {
	var out []string
	last := 0
	for _, m := range sentenceRE.FindAllStringIndex(text, -1) {
		if s := strings.TrimSpace(text[last:m[1]]); s != "" {
			out = append(out, s)
		}
		last = m[1]
	}
	if s := strings.TrimSpace(text[last:]); s != "" {
		out = append(out, s)
	}
	return out
}

var numberRE = regexp.MustCompile(`\d+(?:\.\d+)?`)

// Numbers returns the numbers in s, normalised ("1.50" -> "1.5", "2.0" -> "2").
func Numbers(s string) []string {
	var out []string
	for _, n := range numberRE.FindAllString(s, -1) {
		out = append(out, normNum(n))
	}
	return out
}

func normNum(n string) string {
	if strings.Contains(n, ".") {
		n = strings.TrimRight(n, "0")
		n = strings.TrimSuffix(n, ".")
	}
	n = strings.TrimLeft(n, "0")
	if n == "" || n[0] == '.' {
		n = "0" + n
	}
	return n
}
