package api

import (
	"context"
	"io"
	"log/slog"
	"os"
	"runtime"
	"runtime/debug"
	"slices"
	"testing"

	"homelab/wow-gamedata/internal/blob"
)

// TestLive loads a real bucket copy when WGD_BLOB_DIR names a wow-gamedata
// directory (as the syncer writes with BLOB_DIR) and WOWAH_DIR a copy of the
// wow-ah bucket with recipes/, and checks the acceptance IDs of ait
// nix-QXYA4.5 against it.
func TestLive(t *testing.T) {
	gd, ah := os.Getenv("WGD_BLOB_DIR"), os.Getenv("WOWAH_DIR")
	if gd == "" || ah == "" {
		t.Skip("WGD_BLOB_DIR and WOWAH_DIR not set")
	}
	l := &Loader{Game: blob.Dir(gd), Recipes: blob.Dir(ah), Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := l.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	ix := l.Index()
	debug.FreeOSMemory()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	t.Logf("version %s: %d items, %d recipes; recipe items %d, matched %d (%.1f%%); heap in use %d MB",
		ix.Version, len(ix.Items), len(ix.Recipes.List), ix.join.items, ix.join.matched,
		100*float64(ix.join.matched)/float64(ix.join.items), ms.HeapInuse>>20)

	stew := ix.ItemOut(250068, DefaultLimit)
	var found bool
	for _, r := range stew.Sources.CraftedBy.Items {
		for _, tb := range r.TaughtBy {
			for _, d := range tb.Drops.Items {
				found = found || (d.Source.Kind == "npc" && d.Source.ID == 249224)
			}
		}
	}
	if !found {
		t.Errorf("250068: no recipe drop from 249224: %+v", stew.Sources.CraftedBy)
	}

	dust := ix.ItemOut(8924, MaxLimit)
	if !slices.ContainsFunc(dust.Sources.Vendors.Items, func(v VendorOut) bool { return v.NPC.ID == 2622 }) {
		t.Errorf("8924: no vendor 2622")
	}

	q := ix.QuestOut(92)
	ids := func(rs []ItemRef) []int32 { return mapSlice(rs, func(r ItemRef) int32 { return r.ID }) }
	if !slices.ContainsFunc(q.Givers, func(s SourceRef) bool { return s.ID == 343 }) ||
		!slices.Equal(ids(q.Objectives.Items), []int32{1080, 1081, 2296}) || !slices.Equal(ids(q.Rewards.Items), []int32{1082, 2699}) {
		t.Errorf("quest 92: %+v", q)
	}

	meat := ix.ItemOut(3712, DefaultLimit)
	if !slices.ContainsFunc(meat.Uses.Reagent.Items, func(u ReagentUse) bool { return u.Recipe.Name == "Savory Turtle Stew" }) {
		t.Errorf("3712: not a reagent of Savory Turtle Stew: %+v", meat.Uses.Reagent)
	}
}
