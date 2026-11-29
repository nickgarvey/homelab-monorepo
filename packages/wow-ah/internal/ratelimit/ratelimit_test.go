package ratelimit

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// fakeStore is an in-memory Store with a clock the test moves.
type fakeStore struct {
	mu      sync.Mutex
	now     time.Time
	secs    map[int64]int64
	mins    map[int64]int64
	backoff time.Time
	fail    error
}

func newFake(now time.Time) *fakeStore {
	return &fakeStore{now: now, secs: map[int64]int64{}, mins: map[int64]int64{}}
}

func (f *fakeStore) Now(context.Context) (time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now, f.fail
}

func (f *fakeStore) Incr(_ context.Context, sec, min int64) (int64, int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return 0, 0, f.fail
	}
	f.secs[sec]++
	f.mins[min]++
	return f.secs[sec], f.mins[min], nil
}

func (f *fakeStore) Release(_ context.Context, sec, min int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.secs[sec]--
	f.mins[min]--
	return f.fail
}

func (f *fakeStore) Minutes(_ context.Context, from, to int64) ([]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []int64
	for m := from; m <= to; m++ {
		out = append(out, f.mins[m])
	}
	return out, f.fail
}

func (f *fakeStore) Backoff(context.Context) (time.Duration, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return 0, f.fail
	}
	if d := f.backoff.Sub(f.now); d > 0 {
		return d, nil
	}
	return 0, nil
}

func (f *fakeStore) SetBackoff(_ context.Context, d time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if t := f.now.Add(d); t.After(f.backoff) {
		f.backoff = t
	}
	return nil
}

func (f *fakeStore) advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

// limiter whose waits move the fake clock instead of sleeping, recording
// each wait.
func limiter(f *fakeStore, perSec, perHour int64) (*Limiter, *[]time.Duration) {
	var waits []time.Duration
	l := &Limiter{Store: f, PerSec: perSec, PerHour: perHour}
	l.sleep = func(ctx context.Context, d time.Duration) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		waits = append(waits, d)
		f.advance(d)
		return nil
	}
	return l, &waits
}

var t0 = time.Date(2026, 11, 29, 5, 0, 0, 250_000_000, time.UTC)

func TestPerSecond(t *testing.T) {
	f := newFake(t0)
	l, waits := limiter(f, 3, 1000)
	for i := 0; i < 3; i++ {
		if err := l.Wait(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if len(*waits) != 0 {
		t.Fatalf("first 3 waited: %v", *waits)
	}
	if err := l.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	// The 4th in the same second waits until the next second starts.
	if len(*waits) != 1 || (*waits)[0] != 750*time.Millisecond {
		t.Fatalf("4th: waits %v, want [750ms]", *waits)
	}
}

func TestPerHour(t *testing.T) {
	f := newFake(t0)
	l, waits := limiter(f, 1000, 5)
	for i := 0; i < 5; i++ {
		if err := l.Wait(context.Background()); err != nil {
			t.Fatal(err)
		}
		f.advance(time.Minute)
	}
	// 5 requests in minutes 0..4 of the window; the 6th must wait until
	// minute 0 leaves it, 60 minutes after it started.
	start := f.now
	if err := l.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	waited := f.now.Sub(start)
	want := t0.Truncate(time.Minute).Add(time.Hour).Sub(start)
	if len(*waits) == 0 || waited < want {
		t.Fatalf("6th waited %v (%v), want at least %v", waited, *waits, want)
	}
}

func TestBackoffShared(t *testing.T) {
	f := newFake(t0)
	a, waitsA := limiter(f, 100, 1000)
	b, _ := limiter(f, 100, 1000)
	if err := a.Backoff(context.Background(), 30*time.Second); err != nil {
		t.Fatal(err)
	}
	// A shorter backoff does not shorten it.
	if err := b.Backoff(context.Background(), time.Second); err != nil {
		t.Fatal(err)
	}
	if err := a.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(*waitsA) != 1 || (*waitsA)[0] != 30*time.Second {
		t.Fatalf("waits %v, want [30s]", *waitsA)
	}
}

func TestFailClosed(t *testing.T) {
	f := newFake(t0)
	f.fail = errors.New("connection refused")
	l, waits := limiter(f, 100, 1000)
	ctx, cancel := context.WithCancel(context.Background())
	l.sleep = func(ctx context.Context, d time.Duration) error {
		*waits = append(*waits, d)
		if len(*waits) == 4 {
			cancel()
		}
		return ctx.Err()
	}
	err := l.Wait(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v, want context.Canceled", err)
	}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}
	for i, d := range want {
		if (*waits)[i] != d {
			t.Fatalf("waits %v, want %v", *waits, want)
		}
	}
	if len(f.secs) != 0 {
		t.Fatal("counted a request while the store was down")
	}
}

func TestUsage(t *testing.T) {
	f := newFake(t0)
	l, _ := limiter(f, 100, 1000)
	for i := 0; i < 7; i++ {
		_ = l.Wait(context.Background())
	}
	f.advance(61 * time.Minute)
	_ = l.Wait(context.Background())
	n, err := l.Usage(context.Background())
	if err != nil || n != 1 {
		t.Fatalf("usage %d, %v; want 1 (the 7 aged out)", n, err)
	}
}
