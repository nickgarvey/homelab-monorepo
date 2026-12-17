// Package ratelimit is the Battle.net request budget shared by every caller
// (the collector, dev tools on talos, scripts), kept in Valkey so they all
// count against one limit (ait nix-kgIKT.10).
//
// Before each request a caller increments a per-second and a per-minute
// counter (reserving a slot) and then reads the minute counters of the last
// hour; if either limit is exceeded it gives the slot back, waits and tries
// again. Reserving before checking means concurrent callers can overshoot by
// at most their own number. Giving refused slots back matters: if they
// stayed counted, callers waiting at the hourly cap would each add one as an
// old minute aged out, and the total would never fall. A 429 from
// Blizzard sets a shared backoff that every caller honours. The clock is the
// store's (Valkey's TIME), so callers on different machines agree on it.
//
// When the store is unreachable no request is made: Wait keeps retrying with
// backoff until the context ends.
package ratelimit

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

// Store is where the counters live. ValkeyStore is the real one.
type Store interface {
	// Now is the store's clock.
	Now(ctx context.Context) (time.Time, error)
	// Incr atomically adds one to the counters for second sec and minute
	// min (Unix seconds and minutes), returning both new values.
	Incr(ctx context.Context, sec, min int64) (secCount, minCount int64, err error)
	// Release undoes one Incr of the same sec and min.
	Release(ctx context.Context, sec, min int64) error
	// Minutes returns the counters for minutes from..to inclusive, oldest
	// first; missing ones are 0.
	Minutes(ctx context.Context, from, to int64) ([]int64, error)
	// Backoff returns how long the shared backoff still lasts (0 if none).
	Backoff(ctx context.Context) (time.Duration, error)
	// SetBackoff extends the shared backoff to at least d from now.
	SetBackoff(ctx context.Context, d time.Duration) error
}

// Published limits (Blizzard Developer API Terms of Use, section 2 item 17:
// 36,000 calls per hour; 100 per second from developer reports) and ours,
// half of each.
const (
	PublishedPerHour = 36000
	PublishedPerSec  = 100
	DefaultPerHour   = PublishedPerHour / 2
	DefaultPerSec    = PublishedPerSec / 2
)

// Limiter hands out permission to make one Battle.net request at a time.
type Limiter struct {
	Store   Store
	PerSec  int64
	PerHour int64
	Log     *slog.Logger

	// sleep is time.Sleep that honours ctx; replaced in tests.
	sleep func(ctx context.Context, d time.Duration) error
}

// New returns a Limiter with our default limits.
func New(s Store, log *slog.Logger) *Limiter {
	return &Limiter{Store: s, PerSec: DefaultPerSec, PerHour: DefaultPerHour, Log: log}
}

func (l *Limiter) wait(ctx context.Context, d time.Duration) error {
	if l.sleep != nil {
		return l.sleep(ctx, d)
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

func (l *Limiter) log() *slog.Logger {
	if l.Log != nil {
		return l.Log
	}
	return slog.Default()
}

// Wait blocks until one request may be made, and counts it. It returns
// only nil or the context's error.
func (l *Limiter) Wait(ctx context.Context) error {
	errDelay := time.Second
	for {
		d, err := l.try(ctx)
		switch {
		case err != nil:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// Fail closed: no request until the store answers again.
			l.log().Warn("rate limit store unavailable; not calling Battle.net", "error", err, "retry_in", errDelay)
			d = errDelay
			errDelay = min(errDelay*2, 30*time.Second)
		case d == 0:
			return nil
		default:
			errDelay = time.Second
		}
		if err := l.wait(ctx, d); err != nil {
			return err
		}
	}
}

// try makes one attempt: 0 means granted (and counted), otherwise how long
// to wait before the next attempt.
func (l *Limiter) try(ctx context.Context) (time.Duration, error) {
	if b, err := l.Store.Backoff(ctx); err != nil {
		return 0, fmt.Errorf("backoff: %w", err)
	} else if b > 0 {
		return b, nil
	}
	now, err := l.Store.Now(ctx)
	if err != nil {
		return 0, fmt.Errorf("time: %w", err)
	}
	sec := now.Unix()
	minute := sec / 60
	secCount, _, err := l.Store.Incr(ctx, sec, minute)
	if err != nil {
		return 0, fmt.Errorf("incr: %w", err)
	}
	if secCount > l.PerSec {
		// Wait for the next second.
		return time.Unix(sec+1, 0).Sub(now), l.release(ctx, sec, minute)
	}
	mins, err := l.Store.Minutes(ctx, minute-59, minute)
	if err != nil {
		return 0, fmt.Errorf("minutes: %w", err)
	}
	var sum int64
	for _, n := range mins {
		sum += n
	}
	if sum > l.PerHour {
		// Wait until the oldest non-empty minute leaves the window: minute
		// b is in the window until the current minute reaches b+60.
		for i, n := range mins {
			if n > 0 {
				b := minute - 59 + int64(i)
				return time.Unix((b+60)*60, 0).Sub(now), l.release(ctx, sec, minute)
			}
		}
	}
	return 0, nil
}

func (l *Limiter) release(ctx context.Context, sec, minute int64) error {
	if err := l.Store.Release(ctx, sec, minute); err != nil {
		return fmt.Errorf("release: %w", err)
	}
	return nil
}

// Backoff makes every caller pause for at least d, after a 429.
func (l *Limiter) Backoff(ctx context.Context, d time.Duration) error {
	return l.Store.SetBackoff(ctx, d)
}

// Usage is the number of requests counted in the last hour's window, by
// every caller, for logs and metrics.
func (l *Limiter) Usage(ctx context.Context) (int64, error) {
	now, err := l.Store.Now(ctx)
	if err != nil {
		return 0, err
	}
	minute := now.Unix() / 60
	mins, err := l.Store.Minutes(ctx, minute-59, minute)
	if err != nil {
		return 0, err
	}
	var hour int64
	for _, n := range mins {
		hour += n
	}
	return hour, nil
}
