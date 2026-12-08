// Package github finds and downloads forever-db's "latest" release.
//
// Two checks, both unauthenticated:
//   - AssetPath: HEAD on the release download URL of forever.json.gz,
//     without following its 302. The redirect goes to
//     release-assets.githubusercontent.com/github-production-release-asset/<repo id>/<upload UUID>?<signature>,
//     and the path changes with every upload. This is not an API call and
//     has no rate limit to speak of.
//   - Latest: GET api.github.com/repos/<repo>/releases/latest, for
//     published_at and the asset IDs and sizes. The API allows 60 requests an
//     hour per IP (shared with everything else behind the NAT64), and a 304
//     still counts against it.
package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const userAgent = "wow-gamedata"

// Client talks to GitHub. Its zero value is not usable; see New.
type Client struct {
	HTTP    *http.Client // follows no redirects (New sets CheckRedirect)
	Web     string       // https://github.com
	API     string       // https://api.github.com
	Repo    string       // foreverfraddons/forever-db
	Tag     string       // latest
	MaxSize int64        // largest asset Download accepts

	// OnResponse, if set, sees every response: call is head, release or
	// download; code the HTTP status (0 for a transport error).
	OnResponse func(call string, code int)
	// OnRateLimit, if set, sees the API's X-RateLimit-Remaining.
	OnRateLimit func(remaining int)
}

func New(repo string) *Client {
	return &Client{
		HTTP: &http.Client{
			Timeout:       5 * time.Minute,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		Web: "https://github.com", API: "https://api.github.com", Repo: repo, Tag: "latest",
		MaxSize: 512 << 20,
	}
}

func (c *Client) do(call string, req *http.Request) (*http.Response, error) {
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.HTTP.Do(req)
	if c.OnResponse != nil {
		code := 0
		if resp != nil {
			code = resp.StatusCode
		}
		c.OnResponse(call, code)
	}
	return resp, err
}

// DownloadURL is the release download URL of an asset.
func (c *Client) DownloadURL(asset string) string {
	return fmt.Sprintf("%s/%s/releases/download/%s/%s", c.Web, c.Repo, c.Tag, asset)
}

// AssetPath returns where the asset's download URL redirects to, as host and
// path with the (per-request) query string stripped.
func (c *Client) AssetPath(ctx context.Context, asset string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, c.DownloadURL(asset), nil)
	if err != nil {
		return "", err
	}
	resp, err := c.do("head", req)
	if err != nil {
		return "", fmt.Errorf("HEAD %s: %w", asset, err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		return "", fmt.Errorf("HEAD %s: %s, want 302", asset, resp.Status)
	}
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || loc.Host == "" || loc.Path == "" {
		return "", fmt.Errorf("HEAD %s: bad Location %q", asset, resp.Header.Get("Location"))
	}
	return loc.Host + loc.Path, nil
}

// Asset is a release asset.
type Asset struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Release is the part of the release document the syncer uses.
type Release struct {
	ID          int64     `json:"id"`
	TagName     string    `json:"tag_name"`
	PublishedAt time.Time `json:"published_at"`
	Assets      []Asset   `json:"assets"`
}

// Asset returns the named asset, or nil.
func (r *Release) Asset(name string) *Asset {
	for i := range r.Assets {
		if r.Assets[i].Name == name {
			return &r.Assets[i]
		}
	}
	return nil
}

// ErrNotModified is Latest's answer to a matching If-None-Match.
var ErrNotModified = errors.New("github: release not modified")

// Latest fetches the release by tag (releases/latest when Tag is latest).
// With etag set it sends If-None-Match, and returns ErrNotModified on a 304.
func (c *Client) Latest(ctx context.Context, etag string) (*Release, string, error) {
	u := fmt.Sprintf("%s/repos/%s/releases/latest", c.API, c.Repo)
	if c.Tag != "latest" {
		u = fmt.Sprintf("%s/repos/%s/releases/tags/%s", c.API, c.Repo, url.PathEscape(c.Tag))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := c.do("release", req)
	if err != nil {
		return nil, "", fmt.Errorf("GET release: %w", err)
	}
	defer resp.Body.Close()
	if n, err := strconv.Atoi(resp.Header.Get("X-RateLimit-Remaining")); err == nil && c.OnRateLimit != nil {
		c.OnRateLimit(n)
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotModified:
		return nil, etag, ErrNotModified
	default:
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, "", fmt.Errorf("GET release: %s: %s", resp.Status, b)
	}
	var r Release
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&r); err != nil {
		return nil, "", fmt.Errorf("GET release: %w", err)
	}
	if r.PublishedAt.IsZero() {
		return nil, "", errors.New("GET release: no published_at")
	}
	return &r, resp.Header.Get("ETag"), nil
}

// Download fetches an asset of the release, following the one redirect to
// release-assets, and checks its size against a.Size (from Latest). It
// returns the body and the redirect's host and path (as AssetPath gives it).
func (c *Client) Download(ctx context.Context, a *Asset) ([]byte, string, error) {
	if a.Size > c.MaxSize {
		return nil, "", fmt.Errorf("%s: %d bytes, over the %d byte limit", a.Name, a.Size, c.MaxSize)
	}
	u := c.DownloadURL(a.Name)
	var path string
	for hop := 0; ; hop++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, "", err
		}
		resp, err := c.do("download", req)
		if err != nil {
			return nil, "", fmt.Errorf("GET %s: %w", a.Name, err)
		}
		if resp.StatusCode == http.StatusFound || resp.StatusCode == http.StatusMovedPermanently ||
			resp.StatusCode == http.StatusTemporaryRedirect || resp.StatusCode == http.StatusPermanentRedirect {
			resp.Body.Close()
			next, err := resp.Request.URL.Parse(resp.Header.Get("Location"))
			if err != nil || hop >= 3 {
				return nil, "", fmt.Errorf("GET %s: bad redirect %q", a.Name, resp.Header.Get("Location"))
			}
			if path == "" {
				path = next.Host + next.Path
			}
			u = next.String()
			continue
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, "", fmt.Errorf("GET %s: %s", a.Name, resp.Status)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, c.MaxSize+1))
		if err != nil {
			return nil, "", fmt.Errorf("GET %s: %w", a.Name, err)
		}
		if int64(len(body)) != a.Size {
			return nil, "", fmt.Errorf("GET %s: %d bytes, the release says %d (replaced while downloading?)", a.Name, len(body), a.Size)
		}
		return body, path, nil
	}
}
