package github

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// server mimics github.com's release download (a 302 to a signed asset URL),
// the asset host, and the releases API with ETags.
func server(t *testing.T, body string) (*Client, *int) {
	t.Helper()
	calls := 0
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch {
		case r.URL.Path == "/o/r/releases/download/latest/forever.json.gz":
			w.Header().Set("Location", srv.URL+"/github-production-release-asset/1/abc-uuid?sig=per-request&se=1")
			w.WriteHeader(http.StatusFound)
		case r.URL.Path == "/github-production-release-asset/1/abc-uuid":
			_, _ = w.Write([]byte(body))
		case r.URL.Path == "/repos/o/r/releases/latest":
			if r.Header.Get("User-Agent") == "" || r.Header.Get("Accept") != "application/vnd.github+json" {
				t.Errorf("API headers: %v", r.Header)
			}
			w.Header().Set("X-RateLimit-Remaining", "57")
			if r.Header.Get("If-None-Match") == `W/"e1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `W/"e1"`)
			_, _ = w.Write([]byte(`{"id": 9, "tag_name": "latest", "published_at": "2026-11-29T08:23:44Z",
				"assets": [{"id": 807660287, "name": "forever.json.gz", "size": 5, "updated_at": "2026-11-29T08:23:43Z"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	c := New("o/r")
	c.Web, c.API = srv.URL, srv.URL
	return c, &calls
}

func TestAssetPath(t *testing.T) {
	c, _ := server(t, "")
	p, err := c.AssetPath(context.Background(), "forever.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(p, "/github-production-release-asset/1/abc-uuid") || strings.Contains(p, "?") {
		t.Errorf("path %q", p)
	}
	if _, err := c.AssetPath(context.Background(), "missing"); err == nil {
		t.Error("no error for a 404")
	}
}

func TestLatestETag(t *testing.T) {
	c, _ := server(t, "")
	remaining := 0
	c.OnRateLimit = func(n int) { remaining = n }
	r, etag, err := c.Latest(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if etag != `W/"e1"` || r.PublishedAt.Format("2006-01-02T15:04:05Z") != "2026-11-29T08:23:44Z" || r.Asset("forever.json.gz").ID != 807660287 {
		t.Errorf("release %+v etag %q", r, etag)
	}
	if remaining != 57 {
		t.Errorf("rate limit %d", remaining)
	}
	if _, _, err := c.Latest(context.Background(), etag); !errors.Is(err, ErrNotModified) {
		t.Errorf("If-None-Match: %v", err)
	}
}

func TestDownload(t *testing.T) {
	c, _ := server(t, "hello")
	var codes []int
	c.OnResponse = func(call string, code int) { codes = append(codes, code) }
	body, path, err := c.Download(context.Background(), &Asset{Name: "forever.json.gz", Size: 5})
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "hello" || !strings.HasSuffix(path, "/abc-uuid") || len(codes) != 2 || codes[0] != 302 {
		t.Errorf("body %q path %q codes %v", body, path, codes)
	}
	if _, _, err := c.Download(context.Background(), &Asset{Name: "forever.json.gz", Size: 6}); err == nil {
		t.Error("no error for a size mismatch")
	}
	c.MaxSize = 4
	if _, _, err := c.Download(context.Background(), &Asset{Name: "forever.json.gz", Size: 5}); err == nil {
		t.Error("no error over MaxSize")
	}
}
