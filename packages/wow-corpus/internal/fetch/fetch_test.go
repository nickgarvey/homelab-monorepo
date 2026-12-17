package fetch

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestGet(t *testing.T) {
	codes := map[string]int{"/ok": 200, "/gone": 404, "/no": 403, "/slow": 429, "/down": 503}
	var ua string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua = r.UserAgent()
		w.WriteHeader(codes[r.URL.Path])
		w.Write([]byte("body"))
	}))
	defer srv.Close()
	var slept []time.Duration
	c := New(time.Second, 6)
	c.sleep = func(_ context.Context, d time.Duration) error { slept = append(slept, d); return nil }
	ctx := context.Background()

	b, err := c.Get(ctx, srv.URL+"/ok")
	if err != nil || string(b) != "body" || ua != UserAgent {
		t.Fatalf("ok: %q %v ua=%q", b, err, ua)
	}
	if _, err := c.Get(ctx, srv.URL+"/gone"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("404: %v", err)
	}
	for _, p := range []string{"/no", "/slow", "/down"} {
		if _, err := c.Get(ctx, srv.URL+p); !errors.Is(err, ErrStop) {
			t.Fatalf("%s: %v, want ErrStop", p, err)
		}
	}
	if _, err := c.Get(ctx, srv.URL+"/ok"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Get(ctx, srv.URL+"/ok"); !errors.Is(err, ErrStop) {
		t.Fatalf("cap: %v, want ErrStop", err)
	}
	if c.Count() != 6 || len(slept) != 5 {
		t.Fatalf("count %d, slept %d times", c.Count(), len(slept))
	}
	for _, d := range slept {
		if d <= 0 || d > time.Second {
			t.Fatalf("sleep %v, want (0, 1s]", d)
		}
	}
}
