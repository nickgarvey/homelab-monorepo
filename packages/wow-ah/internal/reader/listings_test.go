package reader

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"testing"
	"time"

	"homelab/wow-ah/internal/blob"
	"homelab/wow-ah/internal/snapshot"
)

func p64(v int64) *int64 { return &v }

// bigSnapshot is shaped like house 110's auctions: ~170k rows, each with
// bonus lists and modifiers (the columns the reader skips).
func bigSnapshot(t testing.TB, rows int) []byte {
	t.Helper()
	ts := time.Date(2026, 11, 29, 6, 26, 43, 0, time.UTC)
	ls := make([]snapshot.Listing, rows)
	for i := range ls {
		ls[i] = snapshot.Listing{SnapshotTime: ts, Kind: "auctions", AuctionID: int64(i), ItemID: int32(i % 6000),
			Quantity: 1, Buyout: p64(int64(1000 + i)), UnitPrice: p64(int64(1000 + i)), TimeLeft: "LONG",
			BonusLists: []int32{12720, 12729}, Modifiers: []snapshot.Modifier{{Type: 28, Value: 4522}, {Type: 9, Value: 30}}}
		if i%3 == 0 {
			ls[i].Bid = p64(900)
		}
	}
	b, err := snapshot.Parquet(ls)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDecodeMemory(t *testing.T) {
	b := bigSnapshot(t, 170_000)
	runtime.GC()
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	rows, err := decodeRows(b)
	runtime.ReadMemStats(&m1)
	if err != nil || len(rows) != 170_000 {
		t.Fatalf("%d rows, %v", len(rows), err)
	}
	alloc := (m1.TotalAlloc - m0.TotalAlloc) >> 20
	kept := (int64(cap(rows)) * rowSize) >> 20
	t.Logf("170k rows: allocated %d MB while decoding, %d MB kept", alloc, kept)
	// Decoding every column of house 110's real auctions file took ~320 MB.
	if alloc > 100 && !raceEnabled {
		t.Errorf("decode allocated %d MB, want under 100", alloc)
	}
	if kept > 12 {
		t.Errorf("rows take %d MB, want under 12", kept)
	}
	r := rows[3]
	if r.AuctionID != 3 || r.UnitPrice != 1003 || r.Buyout != 1003 || r.Bid != 900 || r.TimeLeft.String() != "LONG" {
		t.Errorf("row %+v", r)
	}
	if rows[1].Bid != -1 {
		t.Errorf("absent bid %d, want -1", rows[1].Bid)
	}
}

// countingStore counts Gets and can hold them until released.
type countingStore struct {
	*blob.Memory
	mu   sync.Mutex
	gets map[string]int
	hold chan struct{}
}

func (s *countingStore) Get(ctx context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	s.gets[key]++
	s.mu.Unlock()
	if s.hold != nil {
		<-s.hold
	}
	return s.Memory.Get(ctx, key)
}

func TestConcurrentCallersShareOneDecode(t *testing.T) {
	m := blob.NewMemory()
	key := "listings/house=110/date=2026-11-29/auctions-20261129T062643Z.parquet"
	_ = m.Put(context.Background(), key, bigSnapshot(t, 50_000), "")
	cs := &countingStore{Memory: m, gets: map[string]int{}, hold: make(chan struct{})}
	r := &Reader{Blob: cs}
	sn, _ := parseListingsKey(key)

	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rows, err := r.Listings(context.Background(), sn)
			if err == nil && len(rows) != 50_000 {
				err = fmt.Errorf("%d rows", len(rows))
			}
			errs <- err
		}()
	}
	time.Sleep(50 * time.Millisecond) // let all 20 queue behind the held Get
	close(cs.hold)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if cs.gets[key] != 1 {
		t.Errorf("%d reads of the file for 20 concurrent callers, want 1", cs.gets[key])
	}
	// Later calls come from the cache.
	if _, err := r.Listings(context.Background(), sn); err != nil || cs.gets[key] != 1 {
		t.Errorf("cached call: err %v, reads %d", err, cs.gets[key])
	}
}

func TestCacheStaysInBudget(t *testing.T) {
	m := blob.NewMemory()
	var snaps []Snapshot
	for i := 0; i < 6; i++ {
		key := fmt.Sprintf("listings/house=110/date=2026-11-29/auctions-20261129T%02d2643Z.parquet", i)
		_ = m.Put(context.Background(), key, bigSnapshot(t, 20_000), "")
		sn, _ := parseListingsKey(key)
		snaps = append(snaps, sn)
	}
	per := int64(20_000) * rowSize
	r := &Reader{Blob: m, CacheBytes: 3*per + per/2} // room for three
	for _, sn := range snaps {
		if _, err := r.Listings(context.Background(), sn); err != nil {
			t.Fatal(err)
		}
		if b := r.CachedBytes(); b > r.CacheBytes {
			t.Fatalf("cache holds %d bytes, budget %d", b, r.CacheBytes)
		}
	}
	if b := r.CachedBytes(); b != 3*per {
		t.Errorf("cache holds %d bytes, want three snapshots (%d)", b, 3*per)
	}
}

func TestCancelledCallerDoesNotWait(t *testing.T) {
	m := blob.NewMemory()
	key := "listings/house=110/date=2026-11-29/auctions-20261129T062643Z.parquet"
	_ = m.Put(context.Background(), key, bigSnapshot(t, 1000), "")
	cs := &countingStore{Memory: m, gets: map[string]int{}, hold: make(chan struct{})}
	r := &Reader{Blob: cs}
	sn, _ := parseListingsKey(key)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := r.Listings(ctx, sn)
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > time.Second {
		t.Fatalf("err %v after %v", err, time.Since(start))
	}
	// The decode finishes for later callers anyway.
	close(cs.hold)
	rows, err := r.Listings(context.Background(), sn)
	if err != nil || len(rows) != 1000 {
		t.Fatalf("after release: %d rows, %v", len(rows), err)
	}
}
