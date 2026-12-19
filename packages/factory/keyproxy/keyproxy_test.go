package keyproxy

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type staticKey struct {
	key string
	err error
}

func (s staticKey) Token(context.Context) (string, error) { return s.key, s.err }

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// upstream records what litellm would see.
func upstream(t *testing.T) (*url.URL, func() *http.Request) {
	t.Helper()
	var got *http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		io.WriteString(w, `{"ok":true}`)
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	return u, func() *http.Request { return got }
}

func TestInjectsKey(t *testing.T) {
	u, got := upstream(t)
	p := New(u, staticKey{key: "sk-role"}, nil, quiet())
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer from-the-vm")
	req.Header.Set("X-Api-Key", "also-from-the-vm")
	w := httptest.NewRecorder()
	p.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	r := got()
	if a := r.Header.Get("Authorization"); a != "Bearer sk-role" {
		t.Errorf("Authorization = %q", a)
	}
	if r.Header.Get("X-Api-Key") != "" {
		t.Error("the VM's X-Api-Key reached litellm")
	}
	if r.URL.Path != "/v1/chat/completions" {
		t.Errorf("path = %q", r.URL.Path)
	}
}

func TestRefusesOtherPaths(t *testing.T) {
	u, got := upstream(t)
	p := New(u, staticKey{key: "sk-role"}, nil, quiet())
	for _, path := range []string{"/key/generate", "/v1", "/v1/../key/generate", "/v1/./x/../../user/new", "/v1/%2e%2e/key/info"} {
		req := httptest.NewRequest(http.MethodPost, "http://x"+path, nil)
		w := httptest.NewRecorder()
		p.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s: status %d", path, w.Code)
		}
	}
	if got() != nil {
		t.Error("a refused request reached litellm")
	}
}

func TestOnlyTheVM(t *testing.T) {
	u, _ := upstream(t)
	p := New(u, staticKey{key: "sk-role"}, net.ParseIP("10.232.0.2"), quiet())
	for addr, want := range map[string]int{"10.232.0.2:4567": http.StatusOK, "10.232.0.3:4567": http.StatusForbidden, "bad": http.StatusForbidden} {
		req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		req.RemoteAddr = addr
		w := httptest.NewRecorder()
		p.ServeHTTP(w, req)
		if w.Code != want {
			t.Errorf("%s: status %d, want %d", addr, w.Code, want)
		}
	}
}

func TestNoKey(t *testing.T) {
	u, got := upstream(t)
	p := New(u, staticKey{err: errors.New("refused")}, nil, quiet())
	w := httptest.NewRecorder()
	p.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("status %d", w.Code)
	}
	if got() != nil {
		t.Error("a request without a key reached litellm")
	}
}

type fakeSVIDs struct{ audiences []string }

func (f *fakeSVIDs) FetchJWTSVID(_ context.Context, aud string) (string, error) {
	f.audiences = append(f.audiences, aud)
	return "header.payload.sig", nil
}

func TestAgentToken(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		for k, want := range map[string]string{
			"grant_type":            "client_credentials",
			"client_assertion_type": AssertionTypeSPIFFE,
			"client_assertion":      "header.payload.sig",
			"audience":              "litellm",
		} {
			if got := r.PostForm.Get(k); got != want {
				t.Errorf("%s = %q, want %q", k, got, want)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"access_token":"sk-implementer","token_type":"Bearer","expires_in":3600}`)
	}))
	defer srv.Close()
	now := time.Unix(1_800_000_000, 0)
	svids := &fakeSVIDs{}
	a := &AgentToken{URL: srv.URL, SVIDAudience: "spiffe://home.garvey.sh/ns/agents/sa/agent-token",
		Audience: "litellm", SVIDs: svids, Now: func() time.Time { return now }}
	for range 3 {
		tok, err := a.Token(context.Background())
		if err != nil || tok != "sk-implementer" {
			t.Fatalf("Token = %q, %v", tok, err)
		}
	}
	if calls.Load() != 1 {
		t.Errorf("%d grants for a cached key", calls.Load())
	}
	if svids.audiences[0] != "spiffe://home.garvey.sh/ns/agents/sa/agent-token" {
		t.Errorf("SVID audience %q", svids.audiences[0])
	}
	now = now.Add(59*time.Minute + time.Second)
	if _, err := a.Token(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Errorf("not renewed within a minute of expiry (%d grants)", calls.Load())
	}
}

func TestAgentTokenRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"error":"invalid_target","error_description":"no credential"}`)
	}))
	defer srv.Close()
	a := &AgentToken{URL: srv.URL, Audience: "litellm", SVIDs: &fakeSVIDs{}}
	_, err := a.Token(context.Background())
	if err == nil || !strings.Contains(err.Error(), "invalid_target") {
		t.Errorf("err = %v", err)
	}
}
