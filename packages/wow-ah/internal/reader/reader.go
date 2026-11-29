// Package reader reads what the collector saved (keys in internal/snapshot
// and internal/items) for the MCP server: the collector's status, the list of
// snapshots, a snapshot's listings, and item details. It never writes.
package reader

import (
	"container/list"
	"context"
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"homelab/wow-ah/internal/blob"
	"homelab/wow-ah/internal/collector"
	"homelab/wow-ah/internal/items"
	"homelab/wow-ah/internal/snapshot"
)

type Reader struct {
	Blob blob.Store
	// ItemsTTL is how long the item table is reused before checking for
	// new item files (default 10 minutes).
	ItemsTTL time.Duration
	// CacheFiles is how many parsed snapshots to keep (default 48).
	CacheFiles int
	Now        func() time.Time

	mu        sync.Mutex
	items     map[int32]items.Record
	itemFiles map[string]bool
	itemsAt   time.Time

	cacheMu sync.Mutex
	lru     *list.List // of *entry, most recent first
	byKey   map[string]*list.Element
}

type entry struct {
	key  string
	rows []snapshot.Listing
}

func (r *Reader) now() time.Time {
	if r.Now != nil {
		return r.Now().UTC()
	}
	return time.Now().UTC()
}

// Status is the collector's status.json.
func (r *Reader) Status(ctx context.Context) (*collector.Status, error) {
	b, err := r.Blob.Get(ctx, collector.StatusKey)
	if err != nil {
		return nil, fmt.Errorf("status.json: %w", err)
	}
	var s collector.Status
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("status.json: %w", err)
	}
	return &s, nil
}

// Snapshot is one stored snapshot of one house and kind.
type Snapshot struct {
	House int
	Kind  string
	Time  time.Time
	Key   string
}

// parseListingsKey reads listings/house=<h>/date=<d>/<kind>-<stamp>.parquet.
func parseListingsKey(key string) (Snapshot, bool) {
	parts := strings.Split(key, "/")
	if len(parts) != 4 || parts[0] != "listings" {
		return Snapshot{}, false
	}
	h, err := strconv.Atoi(strings.TrimPrefix(parts[1], "house="))
	if err != nil {
		return Snapshot{}, false
	}
	kind, stamp, ok := strings.Cut(strings.TrimSuffix(parts[3], ".parquet"), "-")
	if !ok {
		return Snapshot{}, false
	}
	t, err := time.Parse("20060102T150405Z", stamp)
	if err != nil {
		return Snapshot{}, false
	}
	return Snapshot{House: h, Kind: kind, Time: t, Key: key}, true
}

// Snapshots lists the snapshots of house (and kind, if not "") with times
// in [from, to], oldest first. It lists one date directory per day, so the
// range is limited to maxDays.
func (r *Reader) Snapshots(ctx context.Context, house int, kind string, from, to time.Time) ([]Snapshot, error) {
	const maxDays = 62
	from, to = from.UTC(), to.UTC()
	if to.Before(from) {
		return nil, fmt.Errorf("the range ends before it starts")
	}
	if to.Sub(from) > maxDays*24*time.Hour {
		return nil, fmt.Errorf("the range is longer than %d days; use DuckDB for bulk analysis", maxDays)
	}
	var out []Snapshot
	for d := from.Truncate(24 * time.Hour); !d.After(to); d = d.Add(24 * time.Hour) {
		prefix := fmt.Sprintf("listings/house=%d/date=%s/", house, d.Format("2006-01-02"))
		keys, err := r.Blob.List(ctx, prefix)
		if err != nil {
			return nil, err
		}
		for _, k := range keys {
			s, ok := parseListingsKey(k)
			if !ok || (kind != "" && s.Kind != kind) || s.Time.Before(from) || s.Time.After(to) {
				continue
			}
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Time.Equal(out[j].Time) {
			return out[i].Time.Before(out[j].Time)
		}
		return out[i].Kind < out[j].Kind
	})
	return out, nil
}

// Latest is the newest snapshot of house and kind, looking back up to a
// week.
func (r *Reader) Latest(ctx context.Context, house int, kind string) (*Snapshot, error) {
	now := r.now()
	for back := 0; back < 7; back++ {
		day := now.Add(-time.Duration(back) * 24 * time.Hour)
		snaps, err := r.Snapshots(ctx, house, kind, day.Truncate(24*time.Hour), now)
		if err != nil {
			return nil, err
		}
		if len(snaps) > 0 {
			return &snaps[len(snaps)-1], nil
		}
	}
	return nil, fmt.Errorf("no %s snapshot of house %d in the last week", kind, house)
}

// Listings reads one snapshot's rows, from the cache when it can.
func (r *Reader) Listings(ctx context.Context, s Snapshot) ([]snapshot.Listing, error) {
	r.cacheMu.Lock()
	if r.lru == nil {
		r.lru, r.byKey = list.New(), map[string]*list.Element{}
	}
	if el, ok := r.byKey[s.Key]; ok {
		r.lru.MoveToFront(el)
		rows := el.Value.(*entry).rows
		r.cacheMu.Unlock()
		return rows, nil
	}
	r.cacheMu.Unlock()

	b, err := r.Blob.Get(ctx, s.Key)
	if err != nil {
		return nil, err
	}
	rows, err := snapshot.ReadParquet[snapshot.Listing](b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path.Base(s.Key), err)
	}

	r.cacheMu.Lock()
	defer r.cacheMu.Unlock()
	if _, ok := r.byKey[s.Key]; !ok {
		r.byKey[s.Key] = r.lru.PushFront(&entry{key: s.Key, rows: rows})
		limit := r.CacheFiles
		if limit == 0 {
			limit = 48
		}
		for r.lru.Len() > limit {
			old := r.lru.Remove(r.lru.Back()).(*entry)
			delete(r.byKey, old.key)
		}
	}
	return rows, nil
}

// Items is the current version of every item, reread when new item files
// appear (checked at most every ItemsTTL).
func (r *Reader) Items(ctx context.Context) (map[int32]items.Record, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ttl := r.ItemsTTL
	if ttl == 0 {
		ttl = 10 * time.Minute
	}
	if r.items != nil && r.now().Sub(r.itemsAt) < ttl {
		return r.items, nil
	}
	keys, err := r.Blob.List(ctx, "items/")
	if err != nil {
		if r.items != nil {
			return r.items, nil // keep serving the last table
		}
		return nil, err
	}
	if r.items == nil {
		r.items, r.itemFiles = map[int32]items.Record{}, map[string]bool{}
	}
	for _, k := range keys {
		if r.itemFiles[k] || !strings.HasSuffix(k, ".parquet") {
			continue
		}
		b, err := r.Blob.Get(ctx, k)
		if err != nil {
			return nil, err
		}
		recs, err := snapshot.ReadParquet[items.Record](b)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", k, err)
		}
		for _, rec := range recs {
			cur, ok := r.items[rec.ItemID]
			if !ok || rec.LastModified.After(cur.LastModified) ||
				(rec.LastModified.Equal(cur.LastModified) && rec.FetchedAt.After(cur.FetchedAt)) {
				r.items[rec.ItemID] = rec
			}
		}
		r.itemFiles[k] = true
	}
	r.itemsAt = r.now()
	return r.items, nil
}

// ItemVersions is every stored version of one item, oldest first.
func (r *Reader) ItemVersions(ctx context.Context, id int32) ([]items.Record, error) {
	keys, err := r.Blob.List(ctx, "items/")
	if err != nil {
		return nil, err
	}
	var out []items.Record
	for _, k := range keys {
		if !strings.HasSuffix(k, ".parquet") {
			continue
		}
		b, err := r.Blob.Get(ctx, k)
		if err != nil {
			return nil, err
		}
		recs, err := snapshot.ReadParquet[items.Record](b)
		if err != nil {
			return nil, err
		}
		for _, rec := range recs {
			if rec.ItemID == id {
				out = append(out, rec)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].FetchedAt.Before(out[j].FetchedAt) })
	return out, nil
}
