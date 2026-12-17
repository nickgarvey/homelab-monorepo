package ratelimit

import (
	"context"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

// TestLiveCluster runs against the real shared Valkey (k8s/manifests/valkey)
// when WOWAH_VALKEY_ADDRS (comma-separated host:port) and
// WOWAH_VALKEY_PASSWORD are set; WOWAH_VALKEY_SOURCE_IP is the address to
// dial from (2001:470:482f::5 on talos). It adds three requests to the real
// budget and sets no backoff.
func TestLiveCluster(t *testing.T) {
	addrs := os.Getenv("WOWAH_VALKEY_ADDRS")
	if addrs == "" {
		t.Skip("WOWAH_VALKEY_ADDRS not set")
	}
	cfg := ValkeyConfig{Addrs: strings.Split(addrs, ","), Username: "wow-ah",
		Password: os.Getenv("WOWAH_VALKEY_PASSWORD")}
	if ip := os.Getenv("WOWAH_VALKEY_SOURCE_IP"); ip != "" {
		cfg.SourceIP = net.ParseIP(ip)
	}
	s, err := NewValkeyStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	l := New(s, nil)
	before, err := l.Usage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err := l.Wait(ctx); err != nil {
			t.Fatal(err)
		}
	}
	after, err := l.Usage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Other callers may count too, so at least 3 more.
	if after-before < 3 {
		t.Fatalf("usage %d -> %d, want +3", before, after)
	}
	if d, err := s.Backoff(ctx); err != nil {
		t.Fatal(err)
	} else {
		t.Logf("usage %d -> %d in the last hour; backoff %v", before, after, d)
	}
}
