// Package hotfix is the hotfix stage: it reads Blizzard's own forum posts
// (role "staff"), except those about the test realm, whose changes are not
// live, and lists every change to the game each announces, one row
// per entity changed, so that a server-side hotfix, which no client build
// carries, is known by entity and date (ait nix-vuUmz.12).
//
// A language model does the reading: one chat call per post through litellm,
// with a JSON schema for the answer. Most staff posts announce nothing and
// give no rows. Rows go to hotfixes/part-<stamp>.parquet, never overwritten;
// an edited post is read again, and readers take each post's newest rows
// (by extracted_at); an edit that leaves no change keeps the earlier rows. Which revision of each post has been read is in
// state/hotfix.json.
//
// The tag stage marks claims about an entity hotfixed after the claim was
// written as stale; the search stage loads the rows into corpus-pg, where the
// WoW Forever MCP's hotfixes tool reads them.
package hotfix

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/parquet-go/parquet-go"

	"homelab/wow-corpus/internal/blob"
	"homelab/wow-corpus/internal/docs"
	"homelab/wow-corpus/internal/forums"
)

// Row is one entity one post changes.
type Row struct {
	DocKey      string    `parquet:"doc_key"`
	DocHash     string    `parquet:"doc_hash"`
	URL         string    `parquet:"url"`
	Title       string    `parquet:"title"`
	Published   time.Time `parquet:"published,timestamp(millisecond)"`
	Effective   time.Time `parquet:"effective,timestamp(millisecond)"` // when it goes live: the date the post gives, else published
	N           int32     `parquet:"n"`                                // the change's place in the post
	Heading     string    `parquet:"heading"`                          // "Hunter", "Paladin > Holy", "Alchemy"
	Entity      string    `parquet:"entity"`                           // as the post names it
	Change      string    `parquet:"change,zstd"`                      // the post's line, verbatim
	Old         string    `parquet:"old"`
	New         string    `parquet:"new"`
	Model       string    `parquet:"model"`
	ExtractedAt time.Time `parquet:"extracted_at,timestamp(millisecond)"`
}

// Config says which model reads the posts, through litellm.
type Config struct {
	URL   string // OpenAI-compatible base URL (litellm)
	Model string
	Key   string
	Max   int // most posts read per run
}

// DefaultConfig: Blizzard posts a few a week; the first run reads them all.
var DefaultConfig = Config{Model: "wow-corpus-hotfix", Max: 200}

// Result is what a run did.
type Result struct {
	Read    int    `json:"read"`
	Rows    int    `json:"rows"`
	Part    string `json:"part,omitempty"`
	Pending int    `json:"pending,omitempty"`
	Skipped string `json:"skipped,omitempty"`
}

// State is state/hotfix.json: for each post, the hash of the text that was
// read (textHash), or in older entries the document's hash. Titles are left
// out because Blizzard renames its running hotfix topic with every update,
// which would have all its posts read again.
type State struct {
	Done map[string]string `json:"done"`
}

const stateKey = "state/hotfix.json"

func textHash(d docs.Doc) string { return docs.HashOf("", d.Text) }

func (s *State) read(d docs.Doc) bool {
	h, ok := s.Done[d.Key]
	return ok && (h == d.Hash || h == textHash(d))
}

// Run reads the staff posts not read yet.
func Run(ctx context.Context, st blob.Store, cfg Config, now time.Time) (Result, error) {
	var res Result
	if cfg.URL == "" {
		res.Skipped = "no model configured"
		return res, nil
	}
	s := &State{Done: map[string]string{}}
	if b, err := st.Get(ctx, stateKey); err == nil {
		if err := json.Unmarshal(b, s); err != nil {
			return res, err
		}
		if s.Done == nil {
			s.Done = map[string]string{}
		}
	} else if !errors.Is(err, blob.ErrNotFound) {
		return res, err
	}
	todo, err := pending(ctx, st, s)
	if err != nil {
		return res, err
	}
	m := &model{cfg: cfg, client: &http.Client{Timeout: 10 * time.Minute}}
	var rows []Row
	var runErr error
	for i, d := range todo {
		if i >= cfg.Max {
			res.Pending = len(todo) - i
			break
		}
		got, err := m.read(ctx, d)
		if err != nil {
			runErr = fmt.Errorf("%s: %w", d.URL, err)
			res.Pending = len(todo) - i
			break
		}
		for j := range got {
			got[j].ExtractedAt = now.UTC()
		}
		rows = append(rows, got...)
		s.Done[d.Key] = textHash(d)
		res.Read++
	}
	// Keep what was read before an error: the part first, then the state, so
	// a crash between the two reads a post again rather than losing it.
	if res.Read > 0 {
		if len(rows) > 0 {
			part, err := writePart(ctx, st, rows, now)
			if err != nil {
				return res, err
			}
			res.Part, res.Rows = part, len(rows)
		}
		b, err := json.Marshal(s)
		if err != nil {
			return res, err
		}
		if err := st.Put(ctx, stateKey, b, "application/json"); err != nil {
			return res, err
		}
	}
	slog.Info("hotfix: read", "posts", res.Read, "rows", res.Rows, "pending", res.Pending)
	return res, runErr
}

// pending lists the newest revision of every staff forum post not read yet,
// oldest first, leaving out the test realm's.
func pending(ctx context.Context, st blob.Store, s *State) ([]docs.Doc, error) {
	parts, err := docs.Parts(ctx, st)
	if err != nil {
		return nil, err
	}
	latest := map[string]map[string]string{}
	var out []docs.Doc
	for _, p := range parts {
		if !strings.HasPrefix(p, "docs/source=forums") || strings.HasPrefix(p, "docs/source="+forums.USPTR.Name+"/") {
			continue
		}
		ds, err := docs.ReadPart(ctx, st, p)
		if err != nil {
			return nil, err
		}
		for _, d := range ds {
			if d.Role != "staff" || s.read(d) {
				continue
			}
			if latest[d.Source] == nil {
				dst, err := docs.LoadState(ctx, st, d.Source)
				if err != nil {
					return nil, err
				}
				latest[d.Source] = dst.Hashes
			}
			if latest[d.Source][d.Key] != d.Hash {
				continue // an older revision
			}
			out = append(out, d)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Published.Before(out[j].Published) })
	return out, nil
}

func writePart(ctx context.Context, st blob.Store, rows []Row, now time.Time) (string, error) {
	var buf bytes.Buffer
	w := parquet.NewGenericWriter[Row](&buf, parquet.Compression(&parquet.Zstd))
	if _, err := w.Write(rows); err != nil {
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	sum := sha256.Sum256(buf.Bytes())
	part := fmt.Sprintf("hotfixes/part-%s-%s.parquet", now.UTC().Format("20060102T150405Z"), hex.EncodeToString(sum[:4]))
	return part, st.Put(ctx, part, buf.Bytes(), "application/vnd.apache.parquet")
}

// Parts lists every hotfix part, oldest first.
func Parts(ctx context.Context, st blob.Store) ([]string, error) {
	keys, err := st.List(ctx, "hotfixes/")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, k := range keys {
		if strings.HasSuffix(k, ".parquet") {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out, nil
}

// ReadPart reads a part.
func ReadPart(ctx context.Context, st blob.Store, key string) ([]Row, error) {
	b, err := st.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	return parquet.Read[Row](bytes.NewReader(b), int64(len(b)))
}

// Current reads every part and keeps each post's newest rows.
func Current(ctx context.Context, st blob.Store) ([]Row, error) {
	parts, err := Parts(ctx, st)
	if err != nil {
		return nil, err
	}
	var all []Row
	newest := map[string]time.Time{}
	for _, p := range parts {
		rs, err := ReadPart(ctx, st, p)
		if err != nil {
			return nil, err
		}
		for _, r := range rs {
			if r.ExtractedAt.After(newest[r.DocKey]) {
				newest[r.DocKey] = r.ExtractedAt
			}
		}
		all = append(all, rs...)
	}
	var out []Row
	for _, r := range all {
		if r.ExtractedAt.Equal(newest[r.DocKey]) {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Effective.Equal(out[j].Effective) {
			return out[i].Effective.Before(out[j].Effective)
		}
		if out[i].DocKey != out[j].DocKey {
			return out[i].DocKey < out[j].DocKey
		}
		return out[i].N < out[j].N
	})
	return out, nil
}

// --- the model ---------------------------------------------------------------

const instructions = `You read posts by Blizzard staff on the World of Warcraft: Forever forum and list every change to the game the post announces: class and talent tuning, items, recipes and reagents, dungeons, raids and encounters, quests, experience, battlegrounds and PvP rules, the auction house and economy.

For each change, one entry per entity it changes:
- heading: where the post files it, its headings joined with " > " (e.g. "Hunter", "Paladin > Holy", "Alchemy", "Molten Core"); empty if none.
- entity: the name of the spell, ability, talent, item, recipe, NPC, encounter, dungeon, zone or system changed, exactly as the post writes it. A line that changes several ("Damage from Seal of Fury, Judgement of Fury, and Holy Shield reduced by approximately 18%") is one entry per entity, each with the same change.
- change: the post's line for that change, verbatim.
- old and new: the old and new values when the post gives them ("20%" and "10%" for "increased to 20% (was 10%)"; "20 Gromsblood" and "30 Gromsblood"); empty strings otherwise.
- effective: the date the change goes live, YYYY-MM-DD, only when the post gives one that differs from its own date (e.g. "on Monday, December 7"); otherwise an empty string.

Leave out developers' notes, bug reports that change nothing, rules about player conduct and account actions (bans, holds on trading), announcements of content or events, and anything the post only says may change later. A post that announces no change has no entries.`

var schema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"changes": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"heading":   map[string]any{"type": "string"},
					"entity":    map[string]any{"type": "string"},
					"change":    map[string]any{"type": "string"},
					"old":       map[string]any{"type": "string"},
					"new":       map[string]any{"type": "string"},
					"effective": map[string]any{"type": "string"},
				},
				"required":             []string{"heading", "entity", "change", "old", "new", "effective"},
				"additionalProperties": false,
			},
		},
	},
	"required":             []string{"changes"},
	"additionalProperties": false,
}

type model struct {
	cfg    Config
	client *http.Client
}

var dateRE = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// read asks the model for one post's changes.
func (m *model) read(ctx context.Context, d docs.Doc) ([]Row, error) {
	post := fmt.Sprintf("Title: %s\nPosted: %s\nURL: %s\n\n%s", d.Title, d.Published.UTC().Format("2006-01-02"), d.URL, d.Text)
	body, _ := json.Marshal(map[string]any{
		"model": m.cfg.Model,
		"messages": []map[string]string{
			{"role": "system", "content": instructions},
			{"role": "user", "content": post},
		},
		"max_tokens":  40000, // a day of hotfixes can list over 200 changes
		"temperature": 0,
		"response_format": map[string]any{"type": "json_schema",
			"json_schema": map[string]any{"name": "changes", "strict": true, "schema": schema}},
	})
	content, err := m.chat(ctx, body)
	if err != nil {
		return nil, err
	}
	var out struct {
		Changes []struct {
			Heading, Entity, Change, Old, New, Effective string
		} `json:"changes"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(content)), &out); err != nil {
		return nil, fmt.Errorf("model answer is not the schema's JSON: %w: %.200s", err, content)
	}
	var rows []Row
	for i, c := range out.Changes {
		if strings.TrimSpace(c.Entity) == "" || strings.TrimSpace(c.Change) == "" {
			continue
		}
		eff := d.Published
		if dateRE.MatchString(c.Effective) {
			if t, err := time.Parse("2006-01-02", c.Effective); err == nil && t.After(d.Published.Add(-24*time.Hour)) {
				eff = t
			}
		}
		rows = append(rows, Row{DocKey: d.Key, DocHash: d.Hash, URL: d.URL, Title: d.Title, Published: d.Published,
			Effective: eff, N: int32(i), Heading: strings.TrimSpace(c.Heading), Entity: strings.TrimSpace(c.Entity),
			Change: strings.TrimSpace(c.Change), Old: strings.TrimSpace(c.Old), New: strings.TrimSpace(c.New), Model: m.cfg.Model})
	}
	return rows, nil
}

func (m *model) chat(ctx context.Context, body []byte) (string, error) {
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(time.Duration(5<<attempt) * time.Second):
			}
		}
		req, _ := http.NewRequestWithContext(ctx, "POST", strings.TrimSuffix(m.cfg.URL, "/")+"/chat/completions", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if m.cfg.Key != "" {
			req.Header.Set("Authorization", "Bearer "+m.cfg.Key)
		}
		resp, err := m.client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		rb, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			lastErr = fmt.Errorf("model: %s: %.300s", resp.Status, rb)
			if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != 429 {
				return "", lastErr
			}
			continue
		}
		var out struct {
			Choices []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
		}
		if err := json.Unmarshal(rb, &out); err != nil {
			return "", err
		}
		if len(out.Choices) == 0 {
			return "", fmt.Errorf("model: no choices: %.200s", rb)
		}
		if out.Choices[0].FinishReason == "length" {
			return "", fmt.Errorf("model: answer cut off at max_tokens")
		}
		return out.Choices[0].Message.Content, nil
	}
	return "", lastErr
}
