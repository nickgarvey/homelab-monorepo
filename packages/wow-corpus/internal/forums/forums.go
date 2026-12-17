// Package forums fetches the official WoW Forever forum (Blizzard's
// Discourse) through its JSON pages, which robots.txt allows (it disallows
// only the RSS feeds, search and account pages). Every post is a document;
// staff posts (Discourse's staff, admin or moderator flags: community
// managers and the developers' blue posts) are role "staff".
//
// A run first walks the category newest-bumped first down to the newest
// bump the last finished run saw (the high-water mark), then continues the
// backfill of older pages where it left off. Per topic it remembers the
// highest post id it has, and fetches only newer posts, plus the first
// chunk Discourse sends with the topic, so edits to those are picked up.
// A topic pushed up past the backfill's page while it walks can be missed by
// the backfill; its next reply brings it back through the high-water walk.
package forums

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"homelab/wow-corpus/internal/blob"
	"homelab/wow-corpus/internal/docs"
	"homelab/wow-corpus/internal/fetch"
)

// Source is the forum's source name.
type Source struct {
	Name       string // e.g. forums-us
	Base       string // https://us.forums.blizzard.com/en/wow
	Categories []string
	FlushEvery int            // topics between flushes
	Skip       map[int64]bool // ids of posts not kept
}

// The categories are separate sources, so every document, claim and passage
// says which one it came from.

// US is the US forum's WoW: Forever General Discussion (347), where the
// community managers post announcements.
var US = Source{
	Name:       "forums-us",
	Base:       "https://us.forums.blizzard.com/en/wow",
	Categories: []string{"c/wow-forever/world-of-warcraft-forever-general-discussion/347"},
	FlushEvery: 50,
}

// USPTR is the public test realm's category: changes that are not live, and
// may never be. The hotfix stage does not read it.
var USPTR = Source{
	Name:       "forums-us-ptr",
	Base:       US.Base,
	Categories: []string{"c/in-development/wow-forever-patch-1602-ptr/355"},
	FlushEvery: 50,
}

// USBugs is the WoW Forever Bug Report category (352). Blizzard's running
// hotfix topic (2403040) is there, one post per day of hotfixes; the rest is
// players' unconfirmed bug reports. That topic's first post repeats all the
// later ones under the topic's own date, so it is skipped.
var USBugs = Source{
	Name:       "forums-us-bugs",
	Base:       US.Base,
	Categories: []string{"c/wow-forever/wow-forever-bug-report/352"},
	FlushEvery: 50,
	Skip:       map[int64]bool{30774771: true},
}

// Sources is every source, in the order a run fetches them: the long
// backfill last.
var Sources = []Source{US, USPTR, USBugs}

// Cursor is kept in the source's state.
type Cursor struct {
	HighWater time.Time       `json:"high_water"`
	Backfill  map[string]Fill `json:"backfill"` // per category
	Topics    map[int64]Topic `json:"topics"`
}

// Topic is what a topic had when last fetched.
type Topic struct {
	MaxPost int64     `json:"p"` // highest post id fetched
	Bumped  time.Time `json:"b"` // its bumped_at then
}

// Fill is a category's backfill position.
type Fill struct {
	Page int  `json:"page"`
	Done bool `json:"done"`
}

type topicRef struct {
	ID       int64     `json:"id"`
	Slug     string    `json:"slug"`
	Title    string    `json:"title"`
	BumpedAt time.Time `json:"bumped_at"`
	Pinned   bool      `json:"pinned"`
}

type categoryPage struct {
	TopicList struct {
		Topics []topicRef `json:"topics"`
	} `json:"topic_list"`
}

type post struct {
	ID         int64     `json:"id"`
	PostNumber int       `json:"post_number"`
	PostType   int       `json:"post_type"`
	Username   string    `json:"username"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
	Cooked     string    `json:"cooked"`
	Staff      bool      `json:"staff"`
	Admin      bool      `json:"admin"`
	Moderator  bool      `json:"moderator"`
	Hidden     bool      `json:"hidden"`
	DeletedAt  *string   `json:"deleted_at"`
}

type topicPage struct {
	ID         int64  `json:"id"`
	Title      string `json:"title"`
	Slug       string `json:"slug"`
	PostStream struct {
		Posts  []post  `json:"posts"`
		Stream []int64 `json:"stream"`
	} `json:"post_stream"`
}

type postsPage struct {
	PostStream struct {
		Posts []post `json:"posts"`
	} `json:"post_stream"`
}

// Result is what a run did.
type Result struct {
	Topics  int    `json:"topics"`
	Docs    int    `json:"docs"`
	Stopped string `json:"stopped,omitempty"` // why it ended early (site pushback or cap)
	Parts   []string
}

type run struct {
	src   Source
	st    blob.Store
	c     *fetch.Client
	batch *docs.Batch
	cur   *Cursor
	now   func() time.Time
	res   Result
	since int
}

// FetchAll runs each source once. They share c, and so its request cap; once
// one stops early the rest wait for the next run.
func FetchAll(ctx context.Context, srcs []Source, st blob.Store, c *fetch.Client, now func() time.Time) (Result, error) {
	var all Result
	for _, src := range srcs {
		r, err := Fetch(ctx, src, st, c, now)
		all.Topics += r.Topics
		all.Docs += r.Docs
		all.Parts = append(all.Parts, r.Parts...)
		if r.Stopped != "" {
			all.Stopped = src.Name + ": " + r.Stopped
		}
		if err != nil || all.Stopped != "" {
			return all, err
		}
	}
	return all, nil
}

// Fetch runs the source once.
func Fetch(ctx context.Context, src Source, st blob.Store, c *fetch.Client, now func() time.Time) (Result, error) {
	state, err := docs.LoadState(ctx, st, src.Name)
	if err != nil {
		return Result{}, err
	}
	cur := &Cursor{Backfill: map[string]Fill{}, Topics: map[int64]Topic{}}
	if len(state.Cursor) > 0 {
		if err := json.Unmarshal(state.Cursor, cur); err != nil {
			return Result{}, fmt.Errorf("%s cursor: %w", src.Name, err)
		}
		if cur.Backfill == nil {
			cur.Backfill = map[string]Fill{}
		}
		if cur.Topics == nil {
			cur.Topics = map[int64]Topic{}
		}
	}
	r := &run{src: src, st: st, c: c, batch: &docs.Batch{Source: src.Name, State: state}, cur: cur, now: now}
	err = r.all(ctx)
	if errors.Is(err, fetch.ErrStop) {
		r.res.Stopped = err.Error()
		err = nil
	}
	if ferr := r.flush(ctx); ferr != nil && err == nil {
		err = ferr
	}
	return r.res, err
}

func (r *run) flush(ctx context.Context) error {
	n := len(r.batch.Docs)
	part, err := r.batch.Flush(ctx, r.st, r.cur, r.now())
	if part != "" {
		r.res.Parts = append(r.res.Parts, part)
	}
	r.res.Docs += n
	r.since = 0
	return err
}

func (r *run) all(ctx context.Context) error {
	start := r.cur.HighWater
	newest := start
	for _, cat := range r.src.Categories {
		// Newest bumps first, down to the high-water mark.
		for page := 0; ; page++ {
			topics, err := r.page(ctx, cat, page)
			if err != nil {
				return err
			}
			older := false
			for _, t := range topics {
				if t.BumpedAt.After(newest) {
					newest = t.BumpedAt
				}
				if !t.BumpedAt.After(start) {
					if !t.Pinned {
						older = true
					}
					continue
				}
				if r.cur.Topics[t.ID].Bumped.Equal(t.BumpedAt) {
					continue // done by an earlier, unfinished run
				}
				if err := r.topic(ctx, t); err != nil {
					return err
				}
			}
			if len(topics) == 0 || older || start.IsZero() {
				break // a first run takes one page here, the rest by backfill
			}
		}
	}
	r.cur.HighWater = newest
	if err := r.flush(ctx); err != nil {
		return err
	}
	// Backfill: older pages, topics not fetched yet.
	for _, cat := range r.src.Categories {
		f := r.cur.Backfill[cat]
		for !f.Done {
			topics, err := r.page(ctx, cat, f.Page)
			if err != nil {
				return err
			}
			if len(topics) == 0 {
				f.Done = true
			}
			for _, t := range topics {
				if !r.cur.Topics[t.ID].Bumped.IsZero() {
					continue
				}
				if err := r.topic(ctx, t); err != nil {
					return err
				}
			}
			if !f.Done {
				f.Page++
			}
			r.cur.Backfill[cat] = f
		}
	}
	return nil
}

func (r *run) page(ctx context.Context, cat string, page int) ([]topicRef, error) {
	u := fmt.Sprintf("%s/%s.json", r.src.Base, cat)
	if page > 0 {
		u += "?page=" + strconv.Itoa(page)
	}
	body, err := r.c.Get(ctx, u)
	if errors.Is(err, fetch.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p categoryPage
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, fmt.Errorf("%s: %w", u, err)
	}
	return p.TopicList.Topics, nil
}

func (r *run) topic(ctx context.Context, t topicRef) error {
	body, err := r.c.Get(ctx, fmt.Sprintf("%s/t/%d.json", r.src.Base, t.ID))
	if errors.Is(err, fetch.ErrNotFound) {
		r.cur.Topics[t.ID] = Topic{MaxPost: r.cur.Topics[t.ID].MaxPost, Bumped: t.BumpedAt} // deleted: do not retry
		return nil
	}
	if err != nil {
		return err
	}
	var tp topicPage
	if err := json.Unmarshal(body, &tp); err != nil {
		return fmt.Errorf("topic %d: %w", t.ID, err)
	}
	have := r.cur.Topics[t.ID].MaxPost
	maxID := have
	got := map[int64]bool{}
	for _, p := range tp.PostStream.Posts {
		got[p.ID] = true
		r.add(tp, p)
		if p.ID > maxID {
			maxID = p.ID
		}
	}
	var want []int64
	for _, id := range tp.PostStream.Stream {
		if id > have && !got[id] {
			want = append(want, id)
		}
	}
	sort.Slice(want, func(i, j int) bool { return want[i] < want[j] })
	for len(want) > 0 {
		n := min(20, len(want))
		q := url.Values{}
		for _, id := range want[:n] {
			q.Add("post_ids[]", strconv.FormatInt(id, 10))
		}
		body, err := r.c.Get(ctx, fmt.Sprintf("%s/t/%d/posts.json?%s", r.src.Base, t.ID, q.Encode()))
		if err != nil {
			if !errors.Is(err, fetch.ErrNotFound) {
				// Keep what this topic has so far, then stop.
				r.cur.Topics[t.ID] = Topic{MaxPost: maxID} // not Bumped: unfinished
				return err
			}
			break
		}
		var pp postsPage
		if err := json.Unmarshal(body, &pp); err != nil {
			return fmt.Errorf("topic %d posts: %w", t.ID, err)
		}
		for _, p := range pp.PostStream.Posts {
			r.add(tp, p)
			if p.ID > maxID {
				maxID = p.ID
			}
		}
		want = want[n:]
	}
	r.cur.Topics[t.ID] = Topic{MaxPost: maxID, Bumped: t.BumpedAt}
	r.res.Topics++
	r.since++
	if r.since >= r.src.FlushEvery {
		return r.flush(ctx)
	}
	return nil
}

func (r *run) add(tp topicPage, p post) {
	if r.src.Skip[p.ID] || p.PostType != 1 || p.Hidden || p.DeletedAt != nil {
		return
	}
	role := "player"
	if p.Staff || p.Admin || p.Moderator {
		role = "staff"
	}
	r.batch.Add(docs.Doc{
		Key:       fmt.Sprintf("%s:post:%d", r.src.Name, p.ID),
		URL:       fmt.Sprintf("%s/t/%s/%d/%d", r.src.Base, tp.Slug, tp.ID, p.PostNumber),
		Title:     strings.TrimSpace(tp.Title),
		Author:    p.Username,
		Role:      role,
		Published: p.CreatedAt.UTC(),
		Updated:   p.UpdatedAt.UTC(),
		FetchedAt: r.now().UTC(),
		Text:      docs.HTMLText(p.Cooked, true),
	})
}
