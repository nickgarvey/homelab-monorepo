package chunk

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func posts(n int, text string) []Post {
	var ps []Post
	for i := 1; i <= n; i++ {
		ps = append(ps, Post{Key: fmt.Sprintf("f:post:%d", i), Number: i, Role: "player", Published: time.Unix(int64(i), 0), URL: fmt.Sprintf("u/%d", i), Text: text})
	}
	return ps
}

func TestTopicCutsBetweenPosts(t *testing.T) {
	cs := Topic("f", "f:topic:1", "Title", posts(30, strings.Repeat("word ", 40)), 200)
	if len(cs) < 2 {
		t.Fatalf("got %d chunks, want several", len(cs))
	}
	seen := 0
	for _, c := range cs {
		if c.Tokens > 200 {
			t.Errorf("chunk of %d tokens, over 200", c.Tokens)
		}
		if !strings.HasPrefix(c.Text, "Title\n\n#") {
			t.Errorf("chunk does not start with the title and a post: %q", c.Text[:20])
		}
		seen += len(c.DocKeys)
		if c.URL != fmt.Sprintf("u/%d", seen-len(c.DocKeys)+1) {
			t.Errorf("URL %s is not the first post's", c.URL)
		}
	}
	if seen != 30 {
		t.Errorf("chunks hold %d posts, want 30", seen)
	}
}

func TestTopicAppendKeepsEarlierChunks(t *testing.T) {
	a := Topic("f", "k", "T", posts(20, "some text here"), 100)
	b := Topic("f", "k", "T", posts(21, "some text here"), 100)
	for i := 0; i < len(a)-1; i++ {
		if a[i].ID != b[i].ID {
			t.Errorf("chunk %d changed after an append", i)
		}
	}
}

func TestTopicLongPost(t *testing.T) {
	long := strings.Repeat("A sentence of some length goes here. ", 200)
	ps := append(posts(2, "short"), Post{Key: "f:post:3", Number: 3, Role: "staff", Text: long})
	cs := Topic("f", "k", "T", ps, 200)
	staff := 0
	for _, c := range cs {
		if c.Tokens > 200 {
			t.Errorf("chunk of %d tokens", c.Tokens)
		}
		if strings.Contains(c.Text, "#3 (Blizzard):") {
			staff++
			if len(c.DocKeys) != 1 || c.Roles[0] != "staff" {
				t.Errorf("long post chunk has keys %v roles %v", c.DocKeys, c.Roles)
			}
		}
	}
	if staff < 2 {
		t.Errorf("long post in %d chunks, want several", staff)
	}
}

func TestArticle(t *testing.T) {
	text := strings.Repeat("A line of an article.\n", 300)
	cs := Article("tavern", "tavern:/x/", "u", "Guide", "editorial", time.Time{}, text, 300)
	if len(cs) < 2 {
		t.Fatalf("got %d chunks", len(cs))
	}
	for _, c := range cs {
		if c.Tokens > 300 || !strings.HasPrefix(c.Text, "Guide\n\n") {
			t.Errorf("bad chunk: %d tokens, %q", c.Tokens, c.Text[:10])
		}
	}
}

func TestIDStable(t *testing.T) {
	a := Topic("f", "k", "T", posts(3, "x"), 400)
	b := Topic("f", "k", "T", posts(3, "x"), 400)
	if a[0].ID != b[0].ID {
		t.Error("same input, different id")
	}
}
