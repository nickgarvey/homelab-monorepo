package tavern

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

func feedXML(links ...string) string {
	var items []string
	for i, l := range links {
		items = append(items, fmt.Sprintf(`<item><title>Article %d</title><link>%s</link><dc:creator><![CDATA[Writer]]></dc:creator><pubDate>Sat, 05 Dec 2026 10:22:18 +0000</pubDate><description>Short...</description></item>`, i, l))
	}
	return `<?xml version="1.0"?><rss version="2.0" xmlns:dc="http://purl.org/dc/elements/1.1/"><channel><title>WoW Forever</title>` +
		strings.Join(items, "") + `</channel></rss>`
}

func page(body string) string {
	return `<html><body><nav>Menu</nav><div class="fl-post-content clearfix"><h2>Heading</h2><p>` + body + `</p><script>x()</script></div><footer>Foot</footer></body></html>`
}

const site = "https://www.warcrafttavern.com/forever/guides/"

func TestFetch(t *testing.T) {
	ctx := context.Background()
	st := blob.NewMemory()
	w := fake.New()
	w.Set(FeedURL, feedXML(site+"a/", site+"b/"))
	w.Set(FeedURL+"?paged=2", feedXML(site+"c/", "https://www.warcrafttavern.com/wow/classic-thing/"))
	w.Set(site+"a/", page("Alpha text"))
	w.Set(site+"b/", page("Beta text"))
	w.Set(site+"c/", page("Gamma text"))
	now := func() time.Time { return time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC) }

	res, err := Fetch(ctx, st, w.Client(0), now)
	if err != nil || res.Articles != 3 || len(res.Parts) != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	ds, _ := docs.ReadPart(ctx, st, res.Parts[0])
	if ds[0].Text != "Heading\nAlpha text" || ds[0].Role != "editorial" || ds[0].Author != "Writer" || ds[0].Published.IsZero() {
		t.Fatalf("doc: %+v", ds[0])
	}
	for _, h := range w.Hits {
		if strings.Contains(h, "classic-thing") {
			t.Fatal("fetched a non-Forever article")
		}
	}

	// A new article on top: only it is fetched; the backfill is done.
	w.Set(FeedURL, feedXML(site+"d/", site+"a/", site+"b/"))
	w.Set(site+"d/", page("Delta text"))
	w.Hits = nil
	res, err = Fetch(ctx, st, w.Client(0), now)
	if err != nil || res.Articles != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if strings.Join(w.Hits, " ") != FeedURL+" "+site+"d/" {
		t.Fatalf("hits %v", w.Hits)
	}
}
