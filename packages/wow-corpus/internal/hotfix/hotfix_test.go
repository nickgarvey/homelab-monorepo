package hotfix_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"homelab/wow-corpus/internal/blob"
	"homelab/wow-corpus/internal/docs"
	"homelab/wow-corpus/internal/hotfix"
)

func addDocs(t *testing.T, st blob.Store, source string, now time.Time, ds ...docs.Doc) {
	t.Helper()
	ctx := context.Background()
	state, err := docs.LoadState(ctx, st, source)
	if err != nil {
		t.Fatal(err)
	}
	b := &docs.Batch{Source: source, State: state}
	for _, d := range ds {
		b.Add(d)
	}
	if _, err := b.Flush(ctx, st, map[string]int{"n": len(state.Hashes)}, now); err != nil {
		t.Fatal(err)
	}
}

// fakeModel answers each post with the changes in answers, by title.
func fakeModel(t *testing.T, answers map[string]string, calls *atomic.Int32) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" || r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("request %s %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		var req struct {
			Model    string                     `json:"model"`
			Messages []struct{ Content string } `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		calls.Add(1)
		post := req.Messages[1].Content
		title := strings.TrimPrefix(strings.SplitN(post, "\n", 2)[0], "Title: ")
		ans, ok := answers[title]
		if !ok {
			ans = `{"changes":[]}`
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{
			{"message": map[string]string{"content": ans}, "finish_reason": "stop"}}})
	}))
}

func TestRun(t *testing.T) {
	ctx := context.Background()
	st := blob.NewMemory()
	now := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	pub := time.Date(2026, 12, 4, 17, 0, 0, 0, time.UTC)
	addDocs(t, st, "forums-us", now,
		docs.Doc{Key: "p1", Title: "Class Tuning", Role: "staff", URL: "https://f/t/class-tuning/1/1", Published: pub,
			Text: "Hunter\nArcane Shot damage reduced by approximately 30%.\nLone Wolf now increases damage by 15% (was 20%)."},
		docs.Doc{Key: "p2", Title: "Welcome", Role: "staff", URL: "https://f/t/welcome/2/1", Published: pub, Text: "Please read the rules."},
		docs.Doc{Key: "p3", Title: "Class Tuning", Role: "player", URL: "https://f/t/class-tuning/1/2", Published: pub, Text: "Hunters ruined."},
	)
	addDocs(t, st, "tavern", now,
		docs.Doc{Key: "a1", Title: "Class Tuning", Role: "staff", URL: "https://t/a1", Published: pub, Text: "Not a forum post."})
	var calls atomic.Int32
	answers := map[string]string{"Class Tuning": `{"changes":[
		{"heading":"Hunter","entity":"Arcane Shot","change":"Arcane Shot damage reduced by approximately 30%.","old":"","new":"","effective":""},
		{"heading":"Hunter","entity":"Lone Wolf","change":"Lone Wolf now increases damage by 15% (was 20%).","old":"20%","new":"15%","effective":"2026-12-07"},
		{"heading":"Hunter","entity":"","change":"Nothing named.","old":"","new":"","effective":""}]}`}
	srv := fakeModel(t, answers, &calls)
	defer srv.Close()
	cfg := hotfix.Config{URL: srv.URL, Model: "m", Key: "k", Max: 10}

	res, err := hotfix.Run(ctx, st, cfg, now)
	if err != nil {
		t.Fatal(err)
	}
	if res.Read != 2 || res.Rows != 2 || calls.Load() != 2 {
		t.Fatalf("%+v, %d calls", res, calls.Load())
	}
	rows, err := hotfix.Current(ctx, st)
	if err != nil || len(rows) != 2 {
		t.Fatalf("%v %+v", err, rows)
	}
	if r := rows[0]; r.Entity != "Arcane Shot" || !r.Effective.Equal(pub) || r.DocKey != "p1" || r.Model != "m" {
		t.Errorf("row 0: %+v", r)
	}
	if r := rows[1]; r.Entity != "Lone Wolf" || r.Old != "20%" || r.New != "15%" || r.Effective.Format("2006-01-02") != "2026-12-07" {
		t.Errorf("row 1: %+v", r)
	}

	// Nothing new: no calls, nothing written.
	n := len(st.Keys())
	res, err = hotfix.Run(ctx, st, cfg, now.Add(time.Hour))
	if err != nil || res.Read != 0 || calls.Load() != 2 || len(st.Keys()) != n {
		t.Fatalf("second run: %+v %v, %d calls", res, err, calls.Load())
	}

	// An edit is read again, and its rows replace the earlier ones.
	later := now.Add(2 * time.Hour)
	addDocs(t, st, "forums-us", later,
		docs.Doc{Key: "p1", Title: "Class Tuning", Role: "staff", URL: "https://f/t/class-tuning/1/1", Published: pub,
			Text: "Hunter\nArcane Shot damage reduced by approximately 30%."})
	answers["Class Tuning"] = `{"changes":[
		{"heading":"Hunter","entity":"Arcane Shot","change":"Arcane Shot damage reduced by approximately 30%.","old":"","new":"","effective":""}]}`
	res, err = hotfix.Run(ctx, st, cfg, later)
	if err != nil || res.Read != 1 || res.Rows != 1 {
		t.Fatalf("after the edit: %+v %v", res, err)
	}
	rows, _ = hotfix.Current(ctx, st)
	if len(rows) != 1 || rows[0].Entity != "Arcane Shot" {
		t.Fatalf("after the edit: %+v", rows)
	}
}

func TestRunCapAndError(t *testing.T) {
	ctx := context.Background()
	st := blob.NewMemory()
	now := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	addDocs(t, st, "forums-us", now,
		docs.Doc{Key: "p1", Title: "One", Role: "staff", URL: "u1", Published: now.Add(-3 * time.Hour), Text: "a"},
		docs.Doc{Key: "p2", Title: "Two", Role: "staff", URL: "u2", Published: now.Add(-2 * time.Hour), Text: "b"},
		docs.Doc{Key: "p3", Title: "Three", Role: "staff", URL: "u3", Published: now.Add(-time.Hour), Text: "c"},
	)
	var calls atomic.Int32
	srv := fakeModel(t, nil, &calls)
	defer srv.Close()

	res, err := hotfix.Run(ctx, st, hotfix.Config{URL: srv.URL, Model: "m", Key: "k", Max: 2}, now)
	if err != nil || res.Read != 2 || res.Pending != 1 {
		t.Fatalf("capped: %+v %v", res, err)
	}

	// A model error stops the run; what was read before stays read.
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusBadRequest)
	}))
	defer bad.Close()
	res, err = hotfix.Run(ctx, st, hotfix.Config{URL: bad.URL, Model: "m", Key: "k", Max: 10}, now)
	if err == nil || res.Read != 0 || res.Pending != 1 {
		t.Fatalf("error: %+v %v", res, err)
	}
	res, err = hotfix.Run(ctx, st, hotfix.Config{URL: srv.URL, Model: "m", Key: "k", Max: 10}, now)
	if err != nil || res.Read != 1 {
		t.Fatalf("after the error: %+v %v", res, err)
	}
}

// The test realm's posts are not read, and a renamed topic is not read again.
func TestRunSkips(t *testing.T) {
	ctx := context.Background()
	st := blob.NewMemory()
	now := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	post := docs.Doc{Key: "b1", Title: "Hotfixes - December 5", Role: "staff", URL: "u1", Published: now, Text: "Writs give 175 reputation."}
	addDocs(t, st, "forums-us-bugs", now, post)
	addDocs(t, st, "forums-us-ptr", now,
		docs.Doc{Key: "t1", Title: "PTR Notes", Role: "staff", URL: "u2", Published: now, Text: "Fireball does more."})
	var calls atomic.Int32
	srv := fakeModel(t, nil, &calls)
	defer srv.Close()
	cfg := hotfix.Config{URL: srv.URL, Model: "m", Key: "k", Max: 10}
	if res, err := hotfix.Run(ctx, st, cfg, now); err != nil || res.Read != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	post.Title = "Hotfixes - December 6"
	addDocs(t, st, "forums-us-bugs", now.Add(time.Hour), post)
	if res, err := hotfix.Run(ctx, st, cfg, now.Add(time.Hour)); err != nil || res.Read != 0 || calls.Load() != 1 {
		t.Fatalf("renamed: %+v %v, %d calls", res, err, calls.Load())
	}
}
