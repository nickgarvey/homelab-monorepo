package ratelimit

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"
)

// startValkey runs a throwaway valkey-server on a free localhost port, with
// an ACL user shaped like the real one (k8s/manifests/valkey): {bnet}* keys
// only, no scripts. Skips when valkey-server is not on PATH; the Nix build
// puts it there.
func startValkey(t *testing.T) *ValkeyStore {
	t.Helper()
	bin, err := exec.LookPath("valkey-server")
	if err != nil {
		t.Skip("valkey-server not on PATH")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	dir := t.TempDir()
	cmd := exec.Command(bin, "--port", fmt.Sprint(port), "--bind", "127.0.0.1", "--save", "",
		"--appendonly", "no", "--dir", dir,
		"--user", "default", "off",
		"--user", "wow-ah", "on", ">pw", "~{bnet}*", "+@read", "+@write", "+@transaction", "+@connection", "+@fast",
		"-@admin", "-@dangerous", "-@scripting")
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	for i := 0; ; i++ {
		if c, err := net.Dial("tcp", addr); err == nil {
			c.Close()
			break
		}
		if i > 100 {
			t.Fatal("valkey-server did not start")
		}
		time.Sleep(50 * time.Millisecond)
	}
	s, err := NewValkeyStore(ValkeyConfig{Addrs: []string{addr}, Username: "wow-ah", Password: "pw"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func TestValkeyStore(t *testing.T) {
	s := startValkey(t)
	ctx := context.Background()

	now, err := s.Now(ctx)
	if err != nil || time.Since(now).Abs() > time.Minute {
		t.Fatalf("Now %v, %v", now, err)
	}
	sc, mc, err := s.Incr(ctx, 100, 7)
	if err != nil || sc != 1 || mc != 1 {
		t.Fatalf("Incr %d %d %v", sc, mc, err)
	}
	sc, mc, _ = s.Incr(ctx, 100, 7)
	if sc != 2 || mc != 2 {
		t.Fatalf("second Incr %d %d", sc, mc)
	}
	mins, err := s.Minutes(ctx, 5, 8)
	if err != nil || fmt.Sprint(mins) != "[0 0 2 0]" {
		t.Fatalf("Minutes %v %v", mins, err)
	}

	if d, err := s.Backoff(ctx); err != nil || d != 0 {
		t.Fatalf("Backoff before set: %v %v", d, err)
	}
	if err := s.SetBackoff(ctx, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := s.SetBackoff(ctx, time.Second); err != nil { // must not shorten
		t.Fatal(err)
	}
	if d, _ := s.Backoff(ctx); d < 9*time.Second {
		t.Fatalf("Backoff %v, want ~10s", d)
	}
	if err := s.SetBackoff(ctx, 60*time.Second); err != nil { // lengthens
		t.Fatal(err)
	}
	if d, _ := s.Backoff(ctx); d < 59*time.Second {
		t.Fatalf("Backoff %v, want ~60s", d)
	}
}

// Many callers at once never get more than the per-second limit granted in
// one second of the store's clock.
func TestValkeyConcurrent(t *testing.T) {
	s := startValkey(t)
	l := &Limiter{Store: s, PerSec: 20, PerHour: 100000}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var mu sync.Mutex
	perSec := map[int64]int{}
	var wg sync.WaitGroup
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				if err := l.Wait(ctx); err != nil {
					t.Error(err)
					return
				}
				now, _ := s.Now(ctx)
				mu.Lock()
				perSec[now.Unix()]++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	total := 0
	for sec, n := range perSec {
		total += n
		// A grant near the end of a second can be observed in the next one,
		// so allow the limit plus the number of callers.
		if n > 20+8 {
			t.Errorf("second %d: %d grants", sec, n)
		}
	}
	if total != 80 {
		t.Fatalf("%d grants, want 80", total)
	}
	if len(perSec) < 4 {
		t.Fatalf("80 grants at 20/s took %d seconds; the limit did not hold", len(perSec))
	}
}

// The ACL refuses scripts, like the real user; the store never needs them.
func TestValkeyNoScripts(t *testing.T) {
	s := startValkey(t)
	err := s.C.Do(context.Background(), s.C.B().Eval().Script("return 1").Numkeys(0).Build()).Error()
	if err == nil {
		t.Fatal("EVAL allowed")
	}
}
