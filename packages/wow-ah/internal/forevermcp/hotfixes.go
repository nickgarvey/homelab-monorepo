package forevermcp

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// The hotfixes tool reads table hotfixes in corpus-pg: every change
// Blizzard's posts on the forum announce, one row per entity, as the
// wow-corpus hotfix stage extracted them (packages/wow-corpus/internal/hotfix,
// ait nix-vuUmz.12).

type HotfixesIn struct {
	Query string `json:"query" jsonschema:"what to look for: a spell, talent, item, recipe, encounter or system name, a class or profession, or a few words; every word must appear in the entity, its heading or the change"`
	Since string `json:"since,omitempty" jsonschema:"only changes live on or after this date (YYYY-MM-DD)"`
	Limit int    `json:"limit,omitempty" jsonschema:"how many changes to return, newest first (default 50, max 200)"`
}

type Hotfix struct {
	Date    string `json:"date" jsonschema:"when it went live (YYYY-MM-DD, UTC): the date the post gives, else the post's date"`
	Posted  string `json:"posted" jsonschema:"when the post was published (UTC)"`
	Heading string `json:"heading,omitempty" jsonschema:"where the post files it: class, spec, profession, raid"`
	Entity  string `json:"entity" jsonschema:"what changed, as the post names it"`
	Change  string `json:"change" jsonschema:"the post's line for the change, verbatim"`
	Old     string `json:"old,omitempty" jsonschema:"the old value, when the post gives it"`
	New     string `json:"new,omitempty" jsonschema:"the new value, when the post gives it"`
	Title   string `json:"title" jsonschema:"the post's topic"`
	URL     string `json:"url"`
}

type HotfixesOut struct {
	Query   string   `json:"query"`
	Changes []Hotfix `json:"changes"`
	Note    string   `json:"note,omitempty"`
}

// likeEscape makes s match literally in LIKE.
var likeEscape = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// Hotfixes answers hotfixes.
func (c *Corpus) Hotfixes(ctx context.Context, in HotfixesIn) (HotfixesOut, error) {
	out := HotfixesOut{Query: in.Query, Changes: []Hotfix{}}
	words := strings.Fields(in.Query)
	if len(words) == 0 {
		return out, fmt.Errorf("query: give a name or a few words")
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 200)
	var where []string
	var args []any
	for _, w := range words {
		args = append(args, "%"+likeEscape.Replace(w)+"%")
		where = append(where, fmt.Sprintf("(entity || ' ' || heading || ' ' || change) ILIKE $%d", len(args)))
	}
	if in.Since != "" {
		t, err := time.Parse("2006-01-02", in.Since)
		if err != nil {
			return out, fmt.Errorf("since: want YYYY-MM-DD: %w", err)
		}
		args = append(args, t)
		where = append(where, fmt.Sprintf("effective >= $%d", len(args)))
	}
	args = append(args, limit)
	rows, err := c.DB.Query(ctx, `SELECT effective, published, heading, entity, change, old, new, title, url FROM hotfixes
		WHERE `+strings.Join(where, " AND ")+fmt.Sprintf(` ORDER BY effective DESC NULLS LAST, doc_key, n LIMIT $%d`, len(args)), args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var h Hotfix
		var eff, pub *time.Time
		if err := rows.Scan(&eff, &pub, &h.Heading, &h.Entity, &h.Change, &h.Old, &h.New, &h.Title, &h.URL); err != nil {
			return out, err
		}
		if eff != nil {
			h.Date = eff.UTC().Format("2006-01-02")
		}
		if pub != nil {
			h.Posted = pub.UTC().Format(time.RFC3339)
		}
		out.Changes = append(out.Changes, h)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	if len(out.Changes) == 0 {
		out.Note = "No change matches. Only changes announced in Blizzard's posts in the US WoW Forever forum's " +
			"General Discussion and Bug Report categories are here; changes that came with a client build are in " +
			"the game data tools, and not finding one does not mean nothing changed."
	} else if len(out.Changes) == limit {
		out.Note = fmt.Sprintf("Cut at %d; narrow the query or raise limit.", limit)
	}
	return out, nil
}
