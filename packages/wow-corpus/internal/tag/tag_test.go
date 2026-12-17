package tag_test

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/parquet-go/parquet-go"

	"homelab/wow-corpus/internal/blob"
	"homelab/wow-corpus/internal/builds"
	"homelab/wow-corpus/internal/docs"
	"homelab/wow-corpus/internal/fake"
	"homelab/wow-corpus/internal/hotfix"
	"homelab/wow-corpus/internal/snapshot"
	"homelab/wow-corpus/internal/tag"
)

func addDocs(t *testing.T, st blob.Store, now time.Time, ds ...docs.Doc) {
	t.Helper()
	ctx := context.Background()
	state, err := docs.LoadState(ctx, st, "test")
	if err != nil {
		t.Fatal(err)
	}
	b := &docs.Batch{Source: "test", State: state}
	for _, d := range ds {
		b.Add(d)
	}
	if _, err := b.Flush(ctx, st, map[string]int{"n": len(state.Hashes)}, now); err != nil {
		t.Fatal(err)
	}
}

func readClaims(t *testing.T, st *blob.Memory, parts []string) map[string]tag.Claim {
	t.Helper()
	out := map[string]tag.Claim{}
	for _, p := range parts {
		b, _ := st.Get(context.Background(), p)
		cs, err := parquet.Read[tag.Claim](bytes.NewReader(b), int64(len(b)))
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range cs {
			if c.N >= 0 {
				out[c.Text] = c
			} else {
				out["doc:"+c.DocKey] = c
			}
		}
	}
	return out
}

func TestLabels(t *testing.T) {
	ctx := context.Background()
	st := blob.NewMemory()
	w := fake.GameWeb()
	now := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	fake.Pipeline(t, st, w, now)

	afterF2 := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	betweenBuilds := time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)
	addDocs(t, st, now,
		docs.Doc{Key: "a", Title: "Guide", Published: afterF2, Text: "The Old Sword is still the best. Hidden Helm drops in the new dungeon.\nThunderfury gives 12 stamina. Same Ring is fine. Fireball hits hard."},
		docs.Doc{Key: "b", Title: "Early", Published: betweenBuilds, Text: "Use the Skyborne Blade, Sharp for now."},
		docs.Doc{Key: "c", Title: "Chat", Published: afterF2, Text: "Nothing named here."},
	)
	res, err := tag.Run(ctx, st, now)
	if err != nil {
		t.Fatal(err)
	}
	if res.Docs != 3 || res.Index != fake.F2+"/"+fake.Era {
		t.Fatalf("%+v", res)
	}
	cs := readClaims(t, st, res.Parts)
	want := map[string]string{
		"The Old Sword is still the best.":       "classic_only",
		"Hidden Helm drops in the new dungeon.":  "forever",
		"Thunderfury gives 12 stamina.":          "classic_value",
		"Same Ring is fine.":                     "shared",
		"Use the Skyborne Blade, Sharp for now.": "stale",
		"doc:a":                                  "classic_value",
		"doc:b":                                  "stale",
		"doc:c":                                  "none",
	}
	for text, label := range want {
		c, ok := cs[text]
		if !ok {
			t.Errorf("no claim %q", text)
			continue
		}
		if c.Label != label {
			t.Errorf("%q: %s %v, want %s", text, c.Label, c.Evidence, label)
		}
	}
	if _, ok := cs["Fireball hits hard."]; ok {
		t.Errorf("a one-word spell name was matched")
	}
	if c := cs["Use the Skyborne Blade, Sharp for now."]; c.Pinned != fake.F1 {
		t.Errorf("pinned %q", c.Pinned)
	}

	// Nothing new: nothing tagged, nothing written but the state.
	res, err = tag.Run(ctx, st, now)
	if err != nil || res.Docs+res.Retag != 0 || len(res.Parts) != 0 {
		t.Fatalf("second run: %+v %v", res, err)
	}

	// Build 3 changes Same Ring only: only doc a is tagged again.
	f3 := "1.60.1.300"
	for tb, body := range fake.Tables(fake.F2) {
		w.Set(snapshot.CSVURL(tb, f3), body)
	}
	w.Set(snapshot.CSVURL("ItemSparse", f3), "ID,Display_lang,Stat_0\n1,Thunderfury,15\n3,Same Ring,2\n4,\"Skyborne Blade, Sharp\",9\n5,Hidden Helm,3\n")
	w.Set(builds.URL, strings.Replace(w.Pages[builds.URL], `"wowf":[`, `"wowf":[{"version":"`+f3+`","created_at":"2026-12-01 00:00:00"},`, 1))
	fake.Pipeline(t, st, w, now)
	res, err = tag.Run(ctx, st, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if res.Docs != 0 || res.Retag != 1 || res.Index != f3+"/"+fake.Era {
		t.Fatalf("after build 3: %+v", res)
	}
	cs = readClaims(t, st, res.Parts)
	if c := cs["Same Ring is fine."]; c.Label != "stale" || c.Index != f3 {
		t.Fatalf("Same Ring after build 3: %+v", c)
	}
}

func TestSentencesAndNumbers(t *testing.T) {
	got := tag.Sentences("One. Two!\nThree? \"Four.\" Five")
	if strings.Join(got, "|") != `One.|Two!|Three?|"Four."|Five` {
		t.Fatalf("%q", got)
	}
	if n := tag.Numbers("costs 1.50 gold, 2.0 or 007"); strings.Join(n, ",") != "1.5,2,7" {
		t.Fatalf("%q", n)
	}
}

func TestHotfixStale(t *testing.T) {
	ctx := context.Background()
	st := blob.NewMemory()
	w := fake.GameWeb()
	now := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	fake.Pipeline(t, st, w, now)
	addDocs(t, st, now,
		docs.Doc{Key: "before", Title: "Old", Published: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC), Text: "Same Ring is fine."},
		docs.Doc{Key: "after", Title: "New", Published: time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC), Text: "Same Ring is fine now."},
	)
	if _, err := tag.Run(ctx, st, now); err != nil {
		t.Fatal(err)
	}

	// Blizzard hotfixes Same Ring on December 1: both posts naming it are
	// tagged again, and only the one written before it is stale.
	var buf bytes.Buffer
	pw := parquet.NewGenericWriter[hotfix.Row](&buf)
	if _, err := pw.Write([]hotfix.Row{{DocKey: "blue", URL: "https://example/blue", Entity: "same ring",
		Change: "Same Ring now grants 3 stamina (was 2).", Effective: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		ExtractedAt: now}}); err != nil {
		t.Fatal(err)
	}
	pw.Close()
	if err := st.Put(ctx, "hotfixes/part-20261206T000000Z-0000.parquet", buf.Bytes(), ""); err != nil {
		t.Fatal(err)
	}
	res, err := tag.Run(ctx, st, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if res.Docs != 0 || res.Retag != 2 {
		t.Fatalf("%+v", res)
	}
	cs := readClaims(t, st, res.Parts)
	if c := cs["Same Ring is fine."]; c.Label != "stale" || len(c.Evidence) == 0 || !strings.Contains(c.Evidence[0], "hotfixed 2026-12-01") {
		t.Fatalf("before the hotfix: %+v", c)
	}
	if c := cs["Same Ring is fine now."]; c.Label != "shared" {
		t.Fatalf("after the hotfix: %+v", c)
	}

	// The same part again changes nothing.
	res, err = tag.Run(ctx, st, now.Add(2*time.Hour))
	if err != nil || res.Retag != 0 {
		t.Fatalf("again: %+v %v", res, err)
	}
}
