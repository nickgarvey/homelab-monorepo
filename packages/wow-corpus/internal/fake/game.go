package fake

import (
	"context"
	"testing"
	"time"

	"homelab/wow-corpus/internal/blob"
	"homelab/wow-corpus/internal/builds"
	"homelab/wow-corpus/internal/index"
	"homelab/wow-corpus/internal/snapshot"
)

// A small game for the tests: two Forever builds and a Classic Era build.
const (
	F1  = "1.60.1.100"
	F2  = "1.60.1.200"
	Era = "1.15.9.50"
)

// Tables returns each snapshotted table's CSV for a build; only ItemSparse,
// SpellName and SpellEffect have rows, the rest just a header.
func Tables(build string) map[string]string {
	out := map[string]string{}
	for _, s := range snapshot.Tables {
		out[s.Table] = "ID,X\n"
		if s.EntityCol != "" {
			out[s.Table] = "ID," + s.EntityCol + "\n"
		}
	}
	switch build {
	case Era:
		out["ItemSparse"] = "ID,Display_lang,Stat_0,OnlyEra,ExpansionID\n1,Thunderfury,12,x,0\n2,Old Sword,5,x,0\n3,Same Ring,1,x,0\n"
		out["SpellName"] = "ID,Name_lang\n10,Fireball\n"
		out["SpellEffect"] = "ID,SpellID,EffectBasePoints\n100,10,40\n"
	case F1:
		out["ItemSparse"] = "ID,Display_lang,Stat_0,ExpansionID\n1,Thunderfury,15,0\n3,Same Ring,1,254\n4,\"Skyborne Blade, Sharp\",7,254\n"
		out["SpellName"] = "ID,Name_lang\n10,Fireball\n"
		out["SpellEffect"] = "ID,SpellID,EffectBasePoints\n100,10,40\n"
	case F2:
		out["ItemSparse"] = "ID,Display_lang,Stat_0\n1,Thunderfury,15\n3,Same Ring,1\n4,\"Skyborne Blade, Sharp\",9\n5,Hidden Helm,3\n"
		out["SpellName"] = "ID,Name_lang\n10,Fireball\n"
		out["SpellEffect"] = "ID,SpellID,EffectBasePoints\n100,10,45\n101,10,1\n"
	}
	return out
}

func GameWeb() *Web {
	w := New()
	for _, b := range []string{F1, F2, Era} {
		for t, body := range Tables(b) {
			w.Set(snapshot.CSVURL(t, b), body)
		}
	}
	w.Set(builds.URL, `{"wowf":[{"version":"`+F2+`","created_at":"2026-11-10 00:00:00"},{"version":"`+F1+`","created_at":"2026-11-01 00:00:00"}],
	 "wow_classic_era":[{"version":"`+Era+`","created_at":"2026-10-01 00:00:00"}],
	 "wow_classic_beta":[{"version":"1.60.1.50","created_at":"2026-09-01 00:00:00"},{"version":"5.5.0.1","created_at":"2026-09-01 00:00:00"}]}`)
	return w
}

// Pipeline runs stages 1 to 3 the way the worker does.
func Pipeline(t *testing.T, st blob.Store, w *Web, now time.Time) ([]string, []string) {
	t.Helper()
	ctx := context.Background()
	if _, err := builds.Detect(ctx, st, w.Client(0), now); err != nil {
		t.Fatal(err)
	}
	s, err := builds.Load(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := snapshot.Pending(ctx, st, s)
	if err != nil {
		t.Fatal(err)
	}
	var taken []string
	for _, j := range jobs {
		prev, err := snapshot.Previous(ctx, st, s, j.Product, j.Version)
		if err != nil {
			t.Fatal(err)
		}
		m, err := snapshot.Take(ctx, st, w.Client(0), j.Product, j.Version, prev, now)
		if err != nil {
			t.Fatal(err)
		}
		if m != nil {
			taken = append(taken, j.Version)
		}
	}
	ij, err := index.Pending(ctx, st, s)
	if err != nil {
		t.Fatal(err)
	}
	var built []string
	for _, j := range ij {
		d, err := index.Build(ctx, st, j.Forever, j.Era, j.Prev, now)
		if err != nil {
			t.Fatal(err)
		}
		if d != nil {
			built = append(built, j.Forever)
		}
	}
	return taken, built
}
