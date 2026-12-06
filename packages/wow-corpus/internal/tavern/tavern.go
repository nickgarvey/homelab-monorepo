// Package tavern fetches Warcraft Tavern's WoW Forever guides and news. Its
// RSS feed (/forever/feed/, ten items a page, ?paged=N for older ones) lists
// the articles; each article's page gives the text, in the page builder's
// post-content block. robots.txt allows both. An article is fetched once,
// when it first appears; the feed has no modified date to notice edits by.
package tavern

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/html"

	"homelab/wow-corpus/internal/blob"
	"homelab/wow-corpus/internal/docs"
	"homelab/wow-corpus/internal/fetch"
)

// Name is the source name.
const Name = "tavern"

// FeedURL is the feed's first page.
const FeedURL = "https://www.warcrafttavern.com/forever/feed/"

// Cursor is kept in the source's state.
type Cursor struct {
	Backfill int  `json:"backfill"` // next older feed page
	Done     bool `json:"done"`
}

type rss struct {
	Channel struct {
		Items []item `xml:"item"`
	} `xml:"channel"`
}

type item struct {
	Title   string `xml:"title"`
	Link    string `xml:"link"`
	PubDate string `xml:"pubDate"`
	Creator string `xml:"http://purl.org/dc/elements/1.1/ creator"`
}

// Result is what a run did.
type Result struct {
	Articles int    `json:"articles"`
	Stopped  string `json:"stopped,omitempty"`
	Parts    []string
}

// Key is an article's document key: its path.
func Key(link string) string {
	if u, err := url.Parse(link); err == nil {
		return Name + ":" + u.Path
	}
	return Name + ":" + link
}

// Fetch runs the source once.
func Fetch(ctx context.Context, st blob.Store, c *fetch.Client, now func() time.Time) (Result, error) {
	state, err := docs.LoadState(ctx, st, Name)
	if err != nil {
		return Result{}, err
	}
	cur := Cursor{Backfill: 2}
	if len(state.Cursor) > 0 {
		if err := json.Unmarshal(state.Cursor, &cur); err != nil {
			return Result{}, err
		}
	}
	batch := &docs.Batch{Source: Name, State: state}
	var res Result
	err = run(ctx, c, batch, &cur, now, &res)
	if errors.Is(err, fetch.ErrStop) {
		res.Stopped, err = err.Error(), nil
	}
	part, ferr := batch.Flush(ctx, st, cur, now())
	if part != "" {
		res.Parts = append(res.Parts, part)
	}
	if err == nil {
		err = ferr
	}
	return res, err
}

func run(ctx context.Context, c *fetch.Client, batch *docs.Batch, cur *Cursor, now func() time.Time, res *Result) error {
	// New articles: from the first page until one already fetched.
	for page := 1; ; page++ {
		items, err := feed(ctx, c, page)
		if err != nil {
			return err
		}
		known := false
		for _, it := range items {
			if _, ok := batch.State.Hashes[Key(it.Link)]; ok {
				known = true
				continue
			}
			if err := article(ctx, c, batch, it, now, res); err != nil {
				return err
			}
		}
		if len(items) == 0 || known || page >= cur.Backfill {
			break
		}
	}
	// Older pages, once.
	for !cur.Done {
		items, err := feed(ctx, c, cur.Backfill)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			cur.Done = true
			break
		}
		for _, it := range items {
			if _, ok := batch.State.Hashes[Key(it.Link)]; ok {
				continue
			}
			if err := article(ctx, c, batch, it, now, res); err != nil {
				return err
			}
		}
		cur.Backfill++
	}
	return nil
}

func feed(ctx context.Context, c *fetch.Client, page int) ([]item, error) {
	u := FeedURL
	if page > 1 {
		u = fmt.Sprintf("%s?paged=%d", FeedURL, page)
	}
	body, err := c.Get(ctx, u)
	if errors.Is(err, fetch.ErrNotFound) {
		return nil, nil // past the last page
	}
	if err != nil {
		return nil, err
	}
	var f rss
	if err := xml.Unmarshal(body, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", u, err)
	}
	return f.Channel.Items, nil
}

func article(ctx context.Context, c *fetch.Client, batch *docs.Batch, it item, now func() time.Time, res *Result) error {
	if !strings.Contains(it.Link, "/forever/") {
		return nil
	}
	body, err := c.Get(ctx, it.Link)
	if errors.Is(err, fetch.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	text, err := ArticleText(string(body))
	if err != nil {
		return fmt.Errorf("%s: %w", it.Link, err)
	}
	pub, _ := time.Parse(time.RFC1123Z, strings.TrimSpace(it.PubDate))
	if batch.Add(docs.Doc{
		Key:       Key(it.Link),
		URL:       it.Link,
		Title:     strings.TrimSpace(it.Title),
		Author:    strings.TrimSpace(it.Creator),
		Role:      "editorial",
		Published: pub.UTC(),
		Updated:   pub.UTC(),
		FetchedAt: now().UTC(),
		Text:      text,
	}) {
		res.Articles++
	}
	return nil
}

// ArticleText is the text of an article page's post-content block.
func ArticleText(page string) (string, error) {
	n, err := html.Parse(strings.NewReader(page))
	if err != nil {
		return "", err
	}
	for _, class := range []string{"fl-post-content", "entry-content"} {
		if b := docs.Find(n, func(e *html.Node) bool { return docs.HasClass(e, class) }); b != nil {
			return docs.NodeText(b), nil
		}
	}
	return "", errors.New("no post-content block")
}
