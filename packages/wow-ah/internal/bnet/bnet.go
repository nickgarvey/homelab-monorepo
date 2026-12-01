// Package bnet is the Battle.net Game Data API client for WoW Forever. Every
// request, the OAuth token included, first waits on the shared rate limiter
// (internal/ratelimit), so all callers stay inside one budget.
package bnet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Limiter is what the client needs from internal/ratelimit.
type Limiter interface {
	Wait(ctx context.Context) error
	Backoff(ctx context.Context, d time.Duration) error
}

// ErrRateLimited is returned for an HTTP 429. The shared backoff has
// already been set.
var ErrRateLimited = errors.New("battle.net: rate limited (429)")

// Client talks to one region.
type Client struct {
	HTTP    *http.Client
	Limiter Limiter
	Region  string // "us"
	// Files holding the OAuth client credentials, reread for each new
	// token so a rotated secret needs no restart.
	ClientIDFile, ClientSecretFile string
	// Overridable for tests.
	TokenURL, APIBase string
	// OnResponse, if set, is called for every response (metrics).
	OnResponse func(endpoint string, status int)

	mu      sync.Mutex
	token   string
	expires time.Time
	// last429 is the previous backoff, doubled on repeated 429s.
	last429 time.Duration
}

func (c *Client) tokenURL() string {
	if c.TokenURL != "" {
		return c.TokenURL
	}
	return "https://oauth.battle.net/token"
}

func (c *Client) apiBase() string {
	if c.APIBase != "" {
		return c.APIBase
	}
	return "https://" + c.Region + ".api.blizzard.com"
}

func (c *Client) DynamicNamespace() string { return "dynamic-forever-" + c.Region }
func (c *Client) StaticNamespace() string  { return "static-forever-" + c.Region }

func readSecret(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

func (c *Client) do(ctx context.Context, endpoint string, req *http.Request) (*http.Response, error) {
	if err := c.Limiter.Wait(ctx); err != nil {
		return nil, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", endpoint, err)
	}
	if c.OnResponse != nil {
		c.OnResponse(endpoint, resp.StatusCode)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		resp.Body.Close()
		d := c.backoffFor(resp.Header.Get("Retry-After"))
		if err := c.Limiter.Backoff(ctx, d); err != nil {
			return nil, fmt.Errorf("%s: 429, and setting the shared backoff failed: %w", endpoint, err)
		}
		return nil, fmt.Errorf("%s: %w; everyone backs off %v", endpoint, ErrRateLimited, d)
	}
	c.mu.Lock()
	c.last429 = 0
	c.mu.Unlock()
	return resp, nil
}

// backoffFor is Retry-After when given, else 1 minute doubling to 1 hour
// on repeated 429s.
func (c *Client) backoffFor(retryAfter string) time.Duration {
	if s, err := strconv.Atoi(strings.TrimSpace(retryAfter)); err == nil && s > 0 {
		return time.Duration(s) * time.Second
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.last429 == 0 {
		c.last429 = time.Minute
	} else {
		c.last429 = min(2*c.last429, time.Hour)
	}
	return c.last429
}

func (c *Client) ensureToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	if c.token != "" && time.Now().Before(c.expires) {
		t := c.token
		c.mu.Unlock()
		return t, nil
	}
	c.mu.Unlock()
	id, err := readSecret(c.ClientIDFile)
	if err != nil {
		return "", fmt.Errorf("client id: %w", err)
	}
	secret, err := readSecret(c.ClientSecretFile)
	if err != nil {
		return "", fmt.Errorf("client secret: %w", err)
	}
	form := url.Values{"grant_type": {"client_credentials"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.tokenURL(), strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.SetBasicAuth(id, secret)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.do(ctx, "token", req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token: HTTP %d", resp.StatusCode)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tok); err != nil {
		return "", fmt.Errorf("token: %w", err)
	}
	if tok.AccessToken == "" {
		return "", errors.New("token: empty access_token")
	}
	c.mu.Lock()
	c.token = tok.AccessToken
	// Renew an hour early: tokens last a day, and a long item refresh
	// should never meet an expired one.
	c.expires = time.Now().Add(time.Duration(tok.ExpiresIn)*time.Second - time.Hour)
	c.mu.Unlock()
	return tok.AccessToken, nil
}

// Response is one API response. Body is nil for 304 and 404.
type Response struct {
	Status       int
	Body         []byte
	LastModified time.Time // zero if absent
	Namespace    string    // battlenet-namespace, e.g. static-1.60.1_70399-forever-us
}

// Get fetches path in namespace. With ifModifiedSince non-zero it is a
// conditional request, and an unchanged document comes back as 304 with no
// body. 200, 304 and 404 are returned as responses; anything else is an
// error.
func (c *Client) Get(ctx context.Context, endpoint, path, namespace string, ifModifiedSince time.Time) (*Response, error) {
	tok, err := c.ensureToken(ctx)
	if err != nil {
		return nil, err
	}
	u := c.apiBase() + path + "?namespace=" + url.QueryEscape(namespace) + "&locale=en_US"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	if !ifModifiedSince.IsZero() {
		req.Header.Set("If-Modified-Since", ifModifiedSince.UTC().Format(http.TimeFormat))
	}
	resp, err := c.do(ctx, endpoint, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	out := &Response{Status: resp.StatusCode, Namespace: resp.Header.Get("Battlenet-Namespace")}
	if lm := resp.Header.Get("Last-Modified"); lm != "" {
		if t, err := parseHTTPTime(lm); err == nil {
			out.LastModified = t.UTC()
		}
	}
	switch resp.StatusCode {
	case http.StatusOK:
		if out.Body, err = io.ReadAll(resp.Body); err != nil {
			return nil, fmt.Errorf("%s: %w", endpoint, err)
		}
		return out, nil
	case http.StatusNotModified, http.StatusNotFound:
		_, _ = io.Copy(io.Discard, resp.Body)
		return out, nil
	case http.StatusUnauthorized:
		c.mu.Lock()
		c.token = ""
		c.mu.Unlock()
	}
	return nil, fmt.Errorf("%s: HTTP %d", endpoint, resp.StatusCode)
}

// parseHTTPTime reads an HTTP date. Battle.net writes days before the 10th
// without the leading zero ("Tue, 1 Dec 2026 02:26:12 GMT"), which
// http.ParseTime rejects.
func parseHTTPTime(v string) (time.Time, error) {
	if t, err := http.ParseTime(v); err == nil {
		return t, nil
	}
	return time.Parse("Mon, 2 Jan 2006 15:04:05 GMT", v)
}

// House is one auction house of the region's index.
type House struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// ParseHouses reads the ruleset auction index.
func ParseHouses(body []byte) ([]House, error) {
	var idx struct {
		Auctions []struct {
			ID   int             `json:"id"`
			Name json.RawMessage `json:"name"`
		} `json:"auctions"`
	}
	if err := json.Unmarshal(body, &idx); err != nil {
		return nil, fmt.Errorf("house index: %w", err)
	}
	out := make([]House, 0, len(idx.Auctions))
	for _, a := range idx.Auctions {
		h := House{ID: a.ID}
		// A string with locale=en_US, else a map of locales.
		if err := json.Unmarshal(a.Name, &h.Name); err != nil {
			var names map[string]string
			if json.Unmarshal(a.Name, &names) == nil {
				h.Name = names["en_US"]
			}
		}
		out = append(out, h)
	}
	return out, nil
}
