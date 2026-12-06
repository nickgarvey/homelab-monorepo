// Package fake serves canned HTTP responses to the stages' tests, by URL,
// through a RoundTripper, so the stages keep their real site URLs.
package fake

import (
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"homelab/wow-corpus/internal/fetch"
)

// Web maps full URLs to bodies; a URL it lacks is a 404. Status overrides
// the code for a URL.
type Web struct {
	mu     sync.Mutex
	Pages  map[string]string
	Status map[string]int
	Hits   []string
}

func New() *Web { return &Web{Pages: map[string]string{}, Status: map[string]int{}} }

func (w *Web) Set(url, body string) { w.mu.Lock(); w.Pages[url] = body; w.mu.Unlock() }

func (w *Web) RoundTrip(r *http.Request) (*http.Response, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	u := r.URL.String()
	w.Hits = append(w.Hits, u)
	code := http.StatusOK
	body, ok := w.Pages[u]
	if !ok {
		code = http.StatusNotFound
	}
	if s, ok := w.Status[u]; ok {
		code = s
	}
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}, Request: r}, nil
}

// Client is a fetch client on w with no delay and the given cap.
func (w *Web) Client(max int) *fetch.Client {
	c := fetch.New(0, max)
	c.HTTP = &http.Client{Transport: w, Timeout: time.Minute}
	return c
}
