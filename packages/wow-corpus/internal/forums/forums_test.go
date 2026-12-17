package forums

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"homelab/wow-corpus/internal/blob"
	"homelab/wow-corpus/internal/docs"
	"homelab/wow-corpus/internal/fake"
)

var src = Source{Name: "forums-test", Base: "https://forum.test/en/wow", Categories: []string{"c/forever/347"}, FlushEvery: 1}

func postJSON(id int64, n int, user, cooked string, staff bool) string {
	return fmt.Sprintf(`{"id":%d,"post_number":%d,"post_type":1,"username":%q,"created_at":"2026-11-20T10:00:00Z","updated_at":"2026-11-20T10:00:00Z","cooked":%q,"staff":%t,"admin":false,"moderator":false,"hidden":false,"deleted_at":null}`,
		id, n, user, cooked, staff)
}

func topicList(topics ...string) string {
	return `{"topic_list":{"topics":[` + strings.Join(topics, ",") + `]}}`
}

func topicRefJSON(id int64, bumped string, pinned bool) string {
	return fmt.Sprintf(`{"id":%d,"slug":"t%d","title":"Topic %d","bumped_at":%q,"pinned":%t}`, id, id, id, bumped, pinned)
}

func topicJSON(id int64, stream []int64, posts ...string) string {
	s := make([]string, len(stream))
	for i, x := range stream {
		s[i] = fmt.Sprint(x)
	}
	return fmt.Sprintf(`{"id":%d,"title":"Topic %d","slug":"t%d","post_stream":{"posts":[%s],"stream":[%s]}}`,
		id, id, id, strings.Join(posts, ","), strings.Join(s, ","))
}

func TestFetch(t *testing.T) {
	ctx := context.Background()
	st := blob.NewMemory()
	w := fake.New()
	cat := src.Base + "/c/forever/347.json"
	w.Set(cat, topicList(topicRefJSON(1, "2026-12-01T00:00:00Z", true), topicRefJSON(2, "2026-11-30T00:00:00Z", false)))
	w.Set(cat+"?page=1", topicList(topicRefJSON(3, "2026-11-01T00:00:00Z", false)))
	w.Set(cat+"?page=2", topicList())
	w.Set(src.Base+"/t/1.json", topicJSON(1, []int64{11}, postJSON(11, 1, "Kaivax", "<p>Hotfix: Thunderfury now does more.</p>", true)))
	// Topic 2: the first chunk has post 21; 22 and 23 come from posts.json.
	w.Set(src.Base+"/t/2.json", topicJSON(2, []int64{21, 22, 23}, postJSON(21, 1, "a", "<p>Question</p><aside class=\"quote\"><p>quoted</p></aside>", false)))
	w.Set(src.Base+"/t/2/posts.json?post_ids%5B%5D=22&post_ids%5B%5D=23", `{"post_stream":{"posts":[`+postJSON(22, 2, "b", "<p>Answer one</p>", false)+","+postJSON(23, 3, "c", "<p>Answer two</p>", false)+`]}}`)
	w.Set(src.Base+"/t/3.json", topicJSON(3, []int64{31}, postJSON(31, 1, "d", "<p>Old topic</p>", false)))
	now := func() time.Time { return time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC) }

	res, err := Fetch(ctx, src, st, w.Client(0), now)
	if err != nil {
		t.Fatal(err)
	}
	if res.Topics != 3 || res.Docs != 5 || res.Stopped != "" {
		t.Fatalf("first run: %+v", res)
	}
	var all []docs.Doc
	for _, p := range res.Parts {
		ds, err := docs.ReadPart(ctx, st, p)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, ds...)
	}
	byKey := map[string]docs.Doc{}
	for _, d := range all {
		byKey[d.Key] = d
	}
	if d := byKey["forums-test:post:11"]; d.Role != "staff" || d.Text != "Hotfix: Thunderfury now does more." || d.URL != src.Base+"/t/t1/1/1" {
		t.Fatalf("staff post: %+v", d)
	}
	if d := byKey["forums-test:post:21"]; d.Role != "player" || strings.Contains(d.Text, "quoted") {
		t.Fatalf("quote kept: %+v", d)
	}

	// Second run: topic 2 got a reply; only it is fetched, only the new post
	// (and the unchanged first chunk, which adds nothing) is kept.
	w.Hits = nil
	w.Set(cat, topicList(topicRefJSON(2, "2026-12-05T00:00:00Z", false), topicRefJSON(1, "2026-12-01T00:00:00Z", true), topicRefJSON(3, "2026-11-01T00:00:00Z", false)))
	w.Set(src.Base+"/t/2.json", topicJSON(2, []int64{21, 22, 23, 24}, postJSON(21, 1, "a", "<p>Question</p>", false)))
	w.Set(src.Base+"/t/2/posts.json?post_ids%5B%5D=24", `{"post_stream":{"posts":[`+postJSON(24, 4, "e", "<p>Late reply</p>", false)+`]}}`)
	res, err = Fetch(ctx, src, st, w.Client(0), now)
	if err != nil {
		t.Fatal(err)
	}
	if res.Topics != 1 || res.Docs != 1 {
		t.Fatalf("second run: %+v, hits %v", res, w.Hits)
	}
	for _, h := range w.Hits {
		if strings.Contains(h, "/t/1") || strings.Contains(h, "/t/3") || strings.Contains(h, "page=") {
			t.Fatalf("refetched %s", h)
		}
	}

	// Third run: nothing new.
	puts := st.Puts
	res, err = Fetch(ctx, src, st, w.Client(0), now)
	if err != nil || res.Topics != 0 || res.Docs != 0 || len(res.Parts) != 0 {
		t.Fatalf("third run: %+v %v", res, err)
	}
	if st.Puts != puts {
		t.Fatalf("third run wrote %d objects", st.Puts-puts)
	}
}

func TestStopKeepsProgress(t *testing.T) {
	ctx := context.Background()
	st := blob.NewMemory()
	w := fake.New()
	cat := src.Base + "/c/forever/347.json"
	w.Set(cat, topicList(topicRefJSON(1, "2026-12-01T00:00:00Z", false), topicRefJSON(2, "2026-11-30T00:00:00Z", false)))
	w.Set(cat+"?page=1", topicList())
	w.Set(src.Base+"/t/1.json", topicJSON(1, []int64{11}, postJSON(11, 1, "a", "<p>One</p>", false)))
	w.Status[src.Base+"/t/2.json"] = 429
	now := func() time.Time { return time.Now() }
	res, err := Fetch(ctx, src, st, w.Client(0), now)
	if err != nil || res.Stopped == "" || res.Docs != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	delete(w.Status, src.Base+"/t/2.json")
	w.Set(src.Base+"/t/2.json", topicJSON(2, []int64{21}, postJSON(21, 1, "b", "<p>Two</p>", false)))
	w.Hits = nil
	res, err = Fetch(ctx, src, st, w.Client(0), now)
	if err != nil || res.Docs != 1 {
		t.Fatalf("resume: %+v %v hits %v", res, err, w.Hits)
	}
	for _, h := range w.Hits {
		if strings.Contains(h, "/t/1.json") {
			t.Fatalf("refetched topic 1")
		}
	}
}

func TestFetchAll(t *testing.T) {
	ctx := context.Background()
	st := blob.NewMemory()
	w := fake.New()
	a, b := src, src
	b.Name, b.Categories, b.Skip = "forums-test-bugs", []string{"c/forever/352"}, map[int64]bool{21: true}
	ca, cb := src.Base+"/c/forever/347.json", src.Base+"/c/forever/352.json"
	w.Set(ca, topicList(topicRefJSON(1, "2026-12-01T00:00:00Z", false)))
	w.Set(ca+"?page=1", topicList())
	w.Set(cb, topicList(topicRefJSON(2, "2026-12-01T00:00:00Z", true)))
	w.Set(cb+"?page=1", topicList())
	w.Set(src.Base+"/t/2.json", topicJSON(2, []int64{21, 22}, postJSON(21, 1, "Kaivax", "<p>Everything</p>", true), postJSON(22, 2, "Kaivax", "<p>One day</p>", true)))
	now := func() time.Time { return time.Now() }

	// A refusal in the first source leaves the second for the next run.
	w.Status[src.Base+"/t/1.json"] = 429
	res, err := FetchAll(ctx, []Source{a, b}, st, w.Client(0), now)
	if err != nil || !strings.HasPrefix(res.Stopped, "forums-test: ") || res.Docs != 0 {
		t.Fatalf("stopped: %+v %v", res, err)
	}
	delete(w.Status, src.Base+"/t/1.json")
	w.Set(src.Base+"/t/1.json", topicJSON(1, []int64{11}, postJSON(11, 1, "a", "<p>One</p>", false)))
	res, err = FetchAll(ctx, []Source{a, b}, st, w.Client(0), now)
	if err != nil || res.Stopped != "" || res.Topics != 2 || res.Docs != 2 || len(res.Parts) != 2 {
		t.Fatalf("both: %+v %v", res, err)
	}
	ds, err := docs.ReadPart(ctx, st, res.Parts[1])
	if err != nil || len(ds) != 1 || ds[0].Key != "forums-test-bugs:post:22" || ds[0].Source != "forums-test-bugs" {
		t.Fatalf("bugs: %+v %v", ds, err)
	}
}
