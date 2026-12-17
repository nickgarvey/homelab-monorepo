// Package fetch is the one HTTP client every stage uses against outside
// sites: one request at a time per client, at least Interval apart, a
// generic User-Agent, a cap on requests per run, and a hard stop on 403, 429
// and 5xx, so a site that pushes back is left alone until the next run.
package fetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

// UserAgent names the client without naming its owner.
const UserAgent = "homelab-corpus/0.1"

// ErrStop is wrapped by every error that means "stop fetching from this site
// for this run": a refusal, a server error, or the request cap.
var ErrStop = errors.New("fetch: stop")

// ErrNotFound is returned for a 404.
var ErrNotFound = errors.New("fetch: not found")

// Client fetches politely from one site.
type Client struct {
	HTTP     *http.Client
	Interval time.Duration // minimum time between request starts
	Max      int           // requests allowed per run; 0 means no cap

	mu    sync.Mutex
	last  time.Time
	count int
	sleep func(context.Context, time.Duration) error // tests replace it
}

// New returns a client with a 60 s timeout.
func New(interval time.Duration, max int) *Client {
	return &Client{HTTP: &http.Client{Timeout: 60 * time.Second}, Interval: interval, Max: max}
}

// Count is the number of requests made so far.
func (c *Client) Count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.count
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Get returns the body of url. A 404 is ErrNotFound; 403, 429, any 5xx and
// the request cap wrap ErrStop.
func (c *Client) Get(ctx context.Context, url string) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.Max > 0 && c.count >= c.Max {
		return nil, fmt.Errorf("%w: request cap %d reached", ErrStop, c.Max)
	}
	sleep := c.sleep
	if sleep == nil {
		sleep = sleepCtx
	}
	if !c.last.IsZero() {
		if err := sleep(ctx, c.Interval-time.Since(c.last)); err != nil {
			return nil, err
		}
	}
	c.last = time.Now()
	c.count++
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", UserAgent)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("get %s: %w", url, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK:
		return io.ReadAll(resp.Body)
	case resp.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("get %s: %w", url, ErrNotFound)
	case resp.StatusCode == http.StatusForbidden, resp.StatusCode == http.StatusTooManyRequests, resp.StatusCode >= 500:
		return nil, fmt.Errorf("%w: get %s: HTTP %d", ErrStop, url, resp.StatusCode)
	default:
		return nil, fmt.Errorf("get %s: HTTP %d", url, resp.StatusCode)
	}
}
