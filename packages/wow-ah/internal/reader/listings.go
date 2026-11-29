package reader

import (
	"bytes"
	"container/list"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"sync"
	"time"
	"unsafe"

	"github.com/parquet-go/parquet-go"
)

// Row is one listing as the tools and API return it, kept compact in memory: no
// pointers or strings, ~48 bytes, so the largest snapshot (~170k rows) is
// ~8 MB. Absent prices are -1. The snapshot's time and kind are its
// Snapshot's, not repeated per row.
type Row struct {
	AuctionID int64
	UnitPrice int64 // -1: no buyout
	Buyout    int64 // auctions: whole stack; -1 for commodities
	Bid       int64 // auctions: whole stack; -1 if none
	ItemID    int32
	Quantity  int32
	TimeLeft  TimeLeft
}

type TimeLeft uint8

var timeLeftNames = []string{"", "SHORT", "MEDIUM", "LONG", "VERY_LONG"}

func (t TimeLeft) String() string {
	if int(t) < len(timeLeftNames) {
		return timeLeftNames[t]
	}
	return ""
}

func parseTimeLeft(s string) TimeLeft {
	for i, n := range timeLeftNames {
		if n == s {
			return TimeLeft(i)
		}
	}
	return 0
}

// parquetRow names only the columns Row needs; parquet-go then decodes just
// those, skipping the per-row bonus_lists and modifiers lists that made full
// decodes allocate ~320 MB for one large snapshot (measured 2026-11-29: ~44 MB
// this way).
type parquetRow struct {
	AuctionID int64  `parquet:"auction_id"`
	ItemID    int32  `parquet:"item_id"`
	Quantity  int32  `parquet:"quantity"`
	UnitPrice *int64 `parquet:"unit_price,optional"`
	Buyout    *int64 `parquet:"buyout,optional"`
	Bid       *int64 `parquet:"bid,optional"`
	TimeLeft  string `parquet:"time_left"`
}

func orMinus1(p *int64) int64 {
	if p == nil {
		return -1
	}
	return *p
}

const batchRows = 8192

func decodeRows(b []byte) ([]Row, error) {
	r := parquet.NewGenericReader[parquetRow](bytes.NewReader(b))
	defer r.Close()
	out := make([]Row, 0, r.NumRows())
	buf := make([]parquetRow, batchRows)
	for {
		n, err := r.Read(buf)
		for _, p := range buf[:n] {
			out = append(out, Row{AuctionID: p.AuctionID, UnitPrice: orMinus1(p.UnitPrice), Buyout: orMinus1(p.Buyout),
				Bid: orMinus1(p.Bid), ItemID: p.ItemID, Quantity: p.Quantity, TimeLeft: parseTimeLeft(p.TimeLeft)})
		}
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

var rowSize = int64(unsafe.Sizeof(Row{}))

// snapCache holds decoded snapshots under a byte budget, least recently used
// out first, and makes concurrent requests for one snapshot share a single
// decode. Decodes of different snapshots are limited, since each briefly
// needs several times its decoded size.
type snapCache struct {
	mu       sync.Mutex
	lru      *list.List // of *snapEntry, most recent first
	byKey    map[string]*list.Element
	bytes    int64
	inflight map[string]*decode
	sem      chan struct{}
}

type snapEntry struct {
	key  string
	rows []Row
	size int64
}

type decode struct {
	done chan struct{}
	rows []Row
	err  error
}

// Decodes counts decodes (tests).
var Decodes struct {
	sync.Mutex
	N int
}

func (r *Reader) budget() int64 {
	if r.CacheBytes > 0 {
		return r.CacheBytes
	}
	return 384 << 20
}

// Listings is one snapshot's rows, from the cache when it can.
func (r *Reader) Listings(ctx context.Context, s Snapshot) ([]Row, error) {
	c := &r.snap
	c.mu.Lock()
	if c.lru == nil {
		c.lru, c.byKey, c.inflight = list.New(), map[string]*list.Element{}, map[string]*decode{}
		n := r.Decoders
		if n <= 0 {
			n = 2
		}
		c.sem = make(chan struct{}, n)
	}
	if el, ok := c.byKey[s.Key]; ok {
		c.lru.MoveToFront(el)
		rows := el.Value.(*snapEntry).rows
		c.mu.Unlock()
		return rows, nil
	}
	d, ok := c.inflight[s.Key]
	if !ok {
		d = &decode{done: make(chan struct{})}
		c.inflight[s.Key] = d
		go r.decode(s.Key, d)
	}
	c.mu.Unlock()

	select {
	case <-d.done:
		return d.rows, d.err
	case <-ctx.Done():
		// The decode carries on for whoever else is waiting, and is cached.
		return nil, ctx.Err()
	}
}

// decode runs detached from any one request, so a caller that gives up does
// not cancel it for the others.
func (r *Reader) decode(key string, d *decode) {
	c := &r.snap
	defer close(d.done)
	defer func() {
		c.mu.Lock()
		delete(c.inflight, key)
		c.mu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	c.sem <- struct{}{}
	defer func() { <-c.sem }()

	b, err := r.Blob.Get(ctx, key)
	if err != nil {
		d.err = err
		return
	}
	Decodes.Lock()
	Decodes.N++
	Decodes.Unlock()
	rows, err := decodeRows(b)
	if err != nil {
		d.err = fmt.Errorf("%s: %w", path.Base(key), err)
		return
	}
	d.rows = rows

	size := int64(cap(rows)) * rowSize
	c.mu.Lock()
	defer c.mu.Unlock()
	if size > r.budget() {
		return // larger than the whole cache: serve it, do not keep it
	}
	c.byKey[key] = c.lru.PushFront(&snapEntry{key: key, rows: rows, size: size})
	c.bytes += size
	for c.bytes > r.budget() {
		old := c.lru.Remove(c.lru.Back()).(*snapEntry)
		delete(c.byKey, old.key)
		c.bytes -= old.size
	}
}

// CachedBytes is the memory held by cached snapshots (tests, metrics).
func (r *Reader) CachedBytes() int64 {
	r.snap.mu.Lock()
	defer r.snap.mu.Unlock()
	return r.snap.bytes
}
