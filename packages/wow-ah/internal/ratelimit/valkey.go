package ratelimit

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/valkey-io/valkey-go"
)

// Keys share the {bnet} hash tag, so they live in one slot and MULTI/EXEC
// works in cluster mode. The ACL user (k8s/manifests/valkey) may only touch
// {bnet}* keys and may not run scripts.
const (
	keyBackoff = "{bnet}:backoff"
	secTTL     = 10 * time.Second
	minuteTTL  = 2 * time.Hour
)

func secKey(sec int64) string  { return "{bnet}:sec:" + strconv.FormatInt(sec, 10) }
func minuteKey(m int64) string { return "{bnet}:min:" + strconv.FormatInt(m, 10) }

// ValkeyStore keeps the counters in Valkey.
type ValkeyStore struct {
	C valkey.Client
}

// ValkeyConfig is how to reach the shared Valkey (k8s/manifests/valkey).
type ValkeyConfig struct {
	Addrs    []string // host:port of any node; the client discovers the rest
	Username string
	Password string
	// SourceIP, if set, is the local address to dial from. talos must use
	// 2001:470:482f::5, the only one of its addresses the network policy
	// allows.
	SourceIP net.IP
}

// NewValkeyStore connects to Valkey.
func NewValkeyStore(cfg ValkeyConfig) (*ValkeyStore, error) {
	opt := valkey.ClientOption{
		InitAddress: cfg.Addrs,
		Username:    cfg.Username,
		Password:    cfg.Password,
		// Client-side caching uses CLIENT TRACKING, which the ACL user does
		// not need; every read here must see the server's current value.
		DisableCache: true,
		Dialer:       net.Dialer{Timeout: 5 * time.Second},
	}
	if cfg.SourceIP != nil {
		opt.Dialer.LocalAddr = &net.TCPAddr{IP: cfg.SourceIP}
	}
	c, err := valkey.NewClient(opt)
	if err != nil {
		return nil, fmt.Errorf("valkey: %w", err)
	}
	return &ValkeyStore{C: c}, nil
}

func (s *ValkeyStore) Close() { s.C.Close() }

func (s *ValkeyStore) Now(ctx context.Context) (time.Time, error) {
	v, err := s.C.Do(ctx, s.C.B().Time().Build()).AsStrSlice()
	if err != nil {
		return time.Time{}, err
	}
	if len(v) != 2 {
		return time.Time{}, fmt.Errorf("TIME: %d fields", len(v))
	}
	sec, err := strconv.ParseInt(v[0], 10, 64)
	if err != nil {
		return time.Time{}, err
	}
	usec, err := strconv.ParseInt(v[1], 10, 64)
	if err != nil {
		return time.Time{}, err
	}
	return time.Unix(sec, usec*1000), nil
}

func (s *ValkeyStore) Incr(ctx context.Context, sec, min int64) (int64, int64, error) {
	b := s.C.B()
	sk, mk := secKey(sec), minuteKey(min)
	res := s.C.DoMulti(ctx,
		b.Multi().Build(),
		b.Incr().Key(sk).Build(),
		b.Expire().Key(sk).Seconds(int64(secTTL/time.Second)).Build(),
		b.Incr().Key(mk).Build(),
		b.Expire().Key(mk).Seconds(int64(minuteTTL/time.Second)).Build(),
		b.Exec().Build(),
	)
	for _, r := range res {
		if err := r.Error(); err != nil {
			return 0, 0, err
		}
	}
	exec, err := res[len(res)-1].ToArray()
	if err != nil {
		return 0, 0, err
	}
	if len(exec) != 4 {
		return 0, 0, fmt.Errorf("EXEC: %d results", len(exec))
	}
	sc, err := exec[0].AsInt64()
	if err != nil {
		return 0, 0, err
	}
	mc, err := exec[2].AsInt64()
	if err != nil {
		return 0, 0, err
	}
	return sc, mc, nil
}

func (s *ValkeyStore) Release(ctx context.Context, sec, min int64) error {
	b := s.C.B()
	for _, r := range s.C.DoMulti(ctx,
		b.Multi().Build(),
		b.Decr().Key(secKey(sec)).Build(),
		b.Decr().Key(minuteKey(min)).Build(),
		b.Exec().Build(),
	) {
		if err := r.Error(); err != nil {
			return err
		}
	}
	return nil
}

func (s *ValkeyStore) Minutes(ctx context.Context, from, to int64) ([]int64, error) {
	keys := make([]string, 0, to-from+1)
	for m := from; m <= to; m++ {
		keys = append(keys, minuteKey(m))
	}
	vals, err := s.C.Do(ctx, s.C.B().Mget().Key(keys...).Build()).ToArray()
	if err != nil {
		return nil, err
	}
	out := make([]int64, len(vals))
	for i, v := range vals {
		if v.IsNil() {
			continue
		}
		if out[i], err = v.AsInt64(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *ValkeyStore) Backoff(ctx context.Context) (time.Duration, error) {
	ms, err := s.C.Do(ctx, s.C.B().Pttl().Key(keyBackoff).Build()).AsInt64()
	if err != nil {
		return 0, err
	}
	if ms <= 0 { // -2: no key, -1: no expiry (never set that way)
		return 0, nil
	}
	return time.Duration(ms) * time.Millisecond, nil
}

func (s *ValkeyStore) SetBackoff(ctx context.Context, d time.Duration) error {
	ms := d.Milliseconds()
	if ms <= 0 {
		return nil
	}
	b := s.C.B()
	// Create it if absent, then only ever lengthen it (PEXPIRE GT), so a
	// short backoff never cuts a longer one short.
	for _, r := range s.C.DoMulti(ctx,
		b.Set().Key(keyBackoff).Value("1").Nx().PxMilliseconds(ms).Build(),
		b.Pexpire().Key(keyBackoff).Milliseconds(ms).Gt().Build(),
	) {
		if err := r.Error(); err != nil && !valkey.IsValkeyNil(err) {
			return err
		}
	}
	return nil
}
