// Package chunk cuts the corpus documents into the passages that are
// embedded for search. A forum topic becomes runs of consecutive posts, cut
// only between posts unless one post is too long by itself; an article
// becomes runs of consecutive lines. Every chunk starts with its title.
//
// Packing is greedy from the start of a topic, so a reply added to a topic
// changes only its last chunk: the chunks before it, and their ids, stay the
// same.
package chunk

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// MaxTokens is the default size of a chunk.
const MaxTokens = 400

// Tokens estimates s's token count: about four characters a token for
// English text.
func Tokens(s string) int { return (utf8.RuneCountInString(s) + 3) / 4 }

// Post is one forum post of a topic, in topic order.
type Post struct {
	Key       string
	Number    int
	Role      string // staff, player
	Published time.Time
	URL       string
	Text      string
}

// Chunk is one passage to embed.
type Chunk struct {
	ID        string // hash of the text and the doc keys
	Source    string // forums-us, forums-us-bugs, forums-us-ptr, tavern
	TopicKey  string // forums-us:topic:<id>, or the article's doc key
	URL       string // the first post's URL, or the article's
	Title     string
	Published time.Time // the first post's
	Roles     []string  // the distinct roles of its posts
	DocKeys   []string
	Text      string
	Tokens    int
}

func newChunk(source, topicKey, url, title string, published time.Time, roles, keys []string, text string) Chunk {
	h := sha256.Sum256([]byte(text + "\x00" + strings.Join(keys, "\x00")))
	return Chunk{
		ID: hex.EncodeToString(h[:])[:24], Source: source, TopicKey: topicKey, URL: url,
		Title: title, Published: published, Roles: roles, DocKeys: keys, Text: text, Tokens: Tokens(text),
	}
}

// postLabel heads a post in a chunk: its number, and who wrote it when that
// is Blizzard.
func postLabel(p Post) string {
	if p.Role == "staff" {
		return fmt.Sprintf("#%d (Blizzard):", p.Number)
	}
	return fmt.Sprintf("#%d:", p.Number)
}

// Topic chunks one forum topic. posts must be in topic order.
func Topic(source, topicKey, title string, posts []Post, maxTokens int) []Chunk {
	head := title + "\n\n"
	budget := maxTokens - Tokens(head)
	if budget < maxTokens/2 {
		budget = maxTokens / 2
	}
	var out []Chunk
	var cur []string
	var keys, roles []string
	var first *Post
	used := 0
	flush := func() {
		if len(cur) == 0 {
			return
		}
		out = append(out, newChunk(source, topicKey, first.URL, title, first.Published, roles, keys, head+strings.Join(cur, "\n\n")))
		cur, keys, roles, first, used = nil, nil, nil, nil, 0
	}
	addRole := func(r string) {
		for _, x := range roles {
			if x == r {
				return
			}
		}
		roles = append(roles, r)
	}
	for i := range posts {
		p := &posts[i]
		body := strings.TrimSpace(p.Text)
		if body == "" {
			continue
		}
		piece := postLabel(*p) + " " + body
		n := Tokens(piece)
		if n > budget {
			// A post too long for one chunk gets chunks of its own.
			flush()
			for _, part := range split(body, budget-Tokens(postLabel(*p))-1) {
				first = p
				keys = []string{p.Key}
				roles = []string{p.Role}
				cur = []string{postLabel(*p) + " " + part}
				flush()
			}
			continue
		}
		if used+n > budget {
			flush()
		}
		if first == nil {
			first = p
		}
		cur = append(cur, piece)
		keys = append(keys, p.Key)
		addRole(p.Role)
		used += n
	}
	flush()
	return out
}

// Article chunks one article by its lines.
func Article(source, key, url, title, role string, published time.Time, text string, maxTokens int) []Chunk {
	head := title + "\n\n"
	budget := maxTokens - Tokens(head)
	var out []Chunk
	for _, part := range split(strings.TrimSpace(text), budget) {
		out = append(out, newChunk(source, key, url, title, published, []string{role}, []string{key}, head+part))
	}
	return out
}

// split cuts text into pieces of at most budget tokens, between lines where
// it can, then between sentences, then anywhere.
func split(text string, budget int) []string {
	if budget < 16 {
		budget = 16
	}
	var units []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if Tokens(line) <= budget {
			units = append(units, line)
			continue
		}
		for _, s := range sentences(line) {
			if Tokens(s) <= budget {
				units = append(units, s)
				continue
			}
			units = append(units, hardSplit(s, budget)...)
		}
	}
	var out []string
	var cur []string
	used := 0
	for _, u := range units {
		n := Tokens(u) + 1
		if used+n > budget && len(cur) > 0 {
			out = append(out, strings.Join(cur, "\n"))
			cur, used = nil, 0
		}
		cur = append(cur, u)
		used += n
	}
	if len(cur) > 0 {
		out = append(out, strings.Join(cur, "\n"))
	}
	return out
}

// sentences splits a line after ". ", "! " and "? ".
func sentences(line string) []string {
	var out []string
	start := 0
	for i := 0; i+1 < len(line); i++ {
		if (line[i] == '.' || line[i] == '!' || line[i] == '?') && line[i+1] == ' ' {
			out = append(out, strings.TrimSpace(line[start:i+1]))
			start = i + 2
		}
	}
	if rest := strings.TrimSpace(line[start:]); rest != "" {
		out = append(out, rest)
	}
	return out
}

// hardSplit cuts s into pieces of budget tokens, at spaces where it can.
func hardSplit(s string, budget int) []string {
	maxRunes := budget * 4
	var out []string
	r := []rune(s)
	for len(r) > maxRunes {
		cut := maxRunes
		for j := maxRunes; j > maxRunes/2; j-- {
			if r[j] == ' ' {
				cut = j
				break
			}
		}
		out = append(out, strings.TrimSpace(string(r[:cut])))
		r = r[cut:]
	}
	if t := strings.TrimSpace(string(r)); t != "" {
		out = append(out, t)
	}
	return out
}
