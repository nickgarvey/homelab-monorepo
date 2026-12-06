package index_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"homelab/wow-corpus/internal/blob"
	"homelab/wow-corpus/internal/builds"
	"homelab/wow-corpus/internal/fake"
	"homelab/wow-corpus/internal/index"
	"homelab/wow-corpus/internal/snapshot"
)

func TestPipeline(t *testing.T) {
	ctx := context.Background()
	st := blob.NewMemory()
	w := fake.GameWeb()
	now := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	taken, built := fake.Pipeline(t, st, w, now)
	if strings.Join(taken, " ") != fake.Era+" "+fake.F1+" "+fake.F2 || strings.Join(built, " ") != fake.F1+" "+fake.F2 {
		t.Fatalf("taken %v built %v", taken, built)
	}

	s, _ := builds.Load(ctx, st)
	if b, p, ok := s.At(time.Date(2026, 9, 15, 0, 0, 0, 0, time.UTC)); !ok || p != builds.ForeverBeta || b.Version != "1.60.1.50" {
		t.Fatalf("At beta: %v %s %v", b, p, ok)
	}
	if b, _, _ := s.At(time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)); b.Version != fake.F1 {
		t.Fatalf("At: %v", b)
	}

	ents, err := index.LoadLatestEntities(ctx, st, fake.F2)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]index.Entity{}
	for _, e := range ents {
		got[e.Name] = e
	}
	want := map[string][3]string{ // vs_era, vs_prev, first_seen
		"Thunderfury":           {index.Changed, index.Same, fake.F1},
		"Old Sword":             {index.ClassicOnly, "", ""},
		"Same Ring":             {index.Same, index.Same, fake.F1},
		"Skyborne Blade, Sharp": {index.New, index.Changed, fake.F1},
		"Hidden Helm":           {index.New, index.New, fake.F2},
		"Fireball":              {index.Changed, index.Changed, fake.F1},
	}
	for name, w := range want {
		e, ok := got[name]
		if !ok {
			t.Fatalf("no entity %q in %v", name, got)
		}
		if e.VsEra != w[0] || e.VsPrev != w[1] || e.FirstSeen != w[2] {
			t.Errorf("%s: vs_era %q vs_prev %q first_seen %q, want %v", name, e.VsEra, e.VsPrev, e.FirstSeen, w)
		}
	}

	chg, err := index.LoadLatestChanges(ctx, st, fake.F2)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, c := range chg {
		lines = append(lines, strings.Join([]string{c.Compare, c.Table, c.Column, c.Old, c.New}, "|"))
	}
	all := strings.Join(lines, "\n")
	for _, w := range []string{
		"era|ItemSparse|Stat_0|12|15",            // Thunderfury
		"era|SpellEffect|EffectBasePoints|40|45", // Fireball
		"era|SpellEffect|(row)||added",
		"prev|ItemSparse|Stat_0|7|9",
		"prev|SpellEffect|EffectBasePoints|40|45",
	} {
		if !strings.Contains(all, w) {
			t.Errorf("changes lack %q:\n%s", w, all)
		}
	}
	if strings.Contains(all, "OnlyEra") {
		t.Errorf("compared a column only Classic Era has:\n%s", all)
	}

	// A second run with nothing new writes nothing.
	puts := st.Puts
	taken, built = fake.Pipeline(t, st, w, now.Add(time.Hour))
	if len(taken)+len(built) != 0 || st.Puts != puts {
		t.Fatalf("second run: taken %v built %v, %d new puts", taken, built, st.Puts-puts)
	}
}

func TestGateRejects(t *testing.T) {
	ctx := context.Background()
	st := blob.NewMemory()
	w := fake.GameWeb()
	now := time.Now()
	fake.Pipeline(t, st, w, now)
	// A new build whose ItemSparse lost most rows.
	f3 := "1.60.1.300"
	for tb, body := range fake.Tables(fake.F2) {
		w.Set(snapshot.CSVURL(tb, f3), body)
	}
	w.Set(snapshot.CSVURL("ItemSparse", f3), "ID,Display_lang,Stat_0\n1,Thunderfury,15\n")
	s, _ := builds.Load(ctx, st)
	s.Merge(map[string][]builds.Build{builds.Forever: {{Version: f3, CreatedAt: now}}}, now)
	prev, err := snapshot.Previous(ctx, st, s, builds.Forever, f3)
	if err != nil || prev == nil || prev.Version != fake.F2 {
		t.Fatalf("previous: %v %v", prev, err)
	}
	if _, err := snapshot.Take(ctx, st, w.Client(0), builds.Forever, f3, prev, now); !errors.Is(err, snapshot.ErrRejected) {
		t.Fatalf("take: %v, want rejected", err)
	}
	if m, err := snapshot.Take(ctx, st, w.Client(0), builds.Forever, f3, prev, now); m != nil || err != nil {
		t.Fatalf("a rejected build is not retried: %v %v", m, err)
	}
}
