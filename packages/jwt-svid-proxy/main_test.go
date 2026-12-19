package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

type fakeSPIRE struct {
	calls int
	err   error
	ttl   time.Duration
	now   *time.Time
}

func (f *fakeSPIRE) fetch(_ context.Context, audience string) (string, time.Time, error) {
	f.calls++
	if f.err != nil {
		return "", time.Time{}, f.err
	}
	return fmt.Sprintf("%s-%d", audience, f.calls), f.now.Add(f.ttl), nil
}

func setup(t *testing.T, upstreamStatus int) (*fakeSPIRE, *time.Time, *[]string, http.Handler) {
	t.Helper()
	var seen []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		seen = append(seen, r.Header.Get("Authorization")+" "+r.URL.RequestURI()+" "+string(body))
		w.WriteHeader(upstreamStatus)
	}))
	t.Cleanup(upstream.Close)
	u, _ := url.Parse(upstream.URL)
	now := time.Unix(1_000_000, 0)
	api := &fakeSPIRE{ttl: time.Hour, now: &now}
	tokens := &tokenCache{fetch: api.fetch, audience: "logs", now: func() time.Time { return now }}
	return api, &now, &seen, newHandler(u, tokens)
}

func post(h http.Handler, auth string) int {
	r := httptest.NewRequest("POST", "/insert/jsonline?_msg_field=message", strings.NewReader("{}"))
	if auth != "" {
		r.Header.Set("Authorization", auth)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}

func TestAddsTokenAndCachesIt(t *testing.T) {
	api, now, seen, h := setup(t, http.StatusNoContent)
	if c := post(h, "Bearer forged"); c != http.StatusNoContent {
		t.Fatalf("status %d", c)
	}
	*now = now.Add(29 * time.Minute)
	post(h, "")
	if api.calls != 1 {
		t.Fatalf("fetched %d times within half the lifetime, want 1", api.calls)
	}
	*now = now.Add(2 * time.Minute)
	post(h, "")
	if api.calls != 2 {
		t.Fatalf("fetched %d times past half the lifetime, want 2", api.calls)
	}
	want := []string{
		"Bearer logs-1 /insert/jsonline?_msg_field=message {}",
		"Bearer logs-1 /insert/jsonline?_msg_field=message {}",
		"Bearer logs-2 /insert/jsonline?_msg_field=message {}",
	}
	if strings.Join(*seen, "\n") != strings.Join(want, "\n") {
		t.Fatalf("upstream saw\n%s\nwant\n%s", strings.Join(*seen, "\n"), strings.Join(want, "\n"))
	}
}

func TestNoTokenIs503(t *testing.T) {
	api, _, seen, h := setup(t, http.StatusNoContent)
	api.err = errors.New("agent down")
	if c := post(h, ""); c != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", c)
	}
	if len(*seen) != 0 {
		t.Fatalf("request went upstream without a token")
	}
}

func TestUnauthorizedDropsToken(t *testing.T) {
	api, _, _, h := setup(t, http.StatusUnauthorized)
	if c := post(h, ""); c != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401 passed through", c)
	}
	post(h, "")
	if api.calls != 2 {
		t.Fatalf("fetched %d times after a 401, want 2", api.calls)
	}
}
