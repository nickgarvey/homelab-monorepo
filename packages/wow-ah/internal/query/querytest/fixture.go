// Package querytest is a small store for tests of internal/query and the
// front ends over it: houses 110 and 116, two hourly snapshots each, three
// items, and a collector status, read at Now.
package querytest

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"homelab/wow-ah/internal/blob"
	"homelab/wow-ah/internal/collector"
	"homelab/wow-ah/internal/items"
	"homelab/wow-ah/internal/snapshot"
)

// Now is the time the fixture is read at.
var Now = time.Date(2026, 11, 29, 6, 40, 0, 0, time.UTC)

func p(v int64) *int64 { return &v }

// Fixture is the store.
func Fixture(t testing.TB) *blob.Memory {
	t.Helper()
	now := Now
	m := blob.NewMemory()
	ctx := context.Background()
	put := func(key string, b []byte) {
		if err := m.Put(ctx, key, b, ""); err != nil {
			t.Fatal(err)
		}
	}
	t1 := time.Date(2026, 11, 29, 5, 26, 13, 0, time.UTC)
	t2 := t1.Add(time.Hour)
	for _, house := range []int{110, 116} {
		for i, ts := range []time.Time{t1, t2} {
			price := int64(500 + 100*i + house) // changes between snapshots
			auctions := []snapshot.Listing{
				{SnapshotTime: ts, Kind: "auctions", AuctionID: int64(house*10 + i), ItemID: 9851, Quantity: 1,
					Buyout: p(3900), UnitPrice: p(3900), TimeLeft: "LONG"},
			}
			commodities := []snapshot.Listing{
				{SnapshotTime: ts, Kind: "commodities", AuctionID: 1, ItemID: 2605, Quantity: 20, UnitPrice: p(price), TimeLeft: "LONG"},
				{SnapshotTime: ts, Kind: "commodities", AuctionID: 2, ItemID: 2605, Quantity: 5, UnitPrice: p(price - 50), TimeLeft: "SHORT"},
				{SnapshotTime: ts, Kind: "commodities", AuctionID: 3, ItemID: 3240, Quantity: 10, UnitPrice: p(112), TimeLeft: "LONG"},
			}
			for kind, rows := range map[string][]snapshot.Listing{"auctions": auctions, "commodities": commodities} {
				b, err := snapshot.Parquet(rows)
				if err != nil {
					t.Fatal(err)
				}
				put(snapshot.ListingsKey(house, kind, ts), b)
			}
		}
	}
	recs := []items.Record{
		{ItemID: 2605, Name: "Green Dye", Quality: "COMMON", SellPrice: 25, Namespace: "static-1", LastModified: t1.Add(-48 * time.Hour), FetchedAt: t1},
		{ItemID: 3240, Name: "Coarse Weightstone", SellPrice: 10, Namespace: "static-1", LastModified: t1.Add(-48 * time.Hour), FetchedAt: t1},
		{ItemID: 9851, Name: "Cutthroat's Vest", SellPrice: 900, Namespace: "static-1", LastModified: t1.Add(-48 * time.Hour), FetchedAt: t1},
	}
	b, _ := snapshot.Parquet(recs)
	put(items.Key(t1), b)
	// A later version of Green Dye.
	b, _ = snapshot.Parquet([]items.Record{{ItemID: 2605, Name: "Green Dye", SellPrice: 30, Namespace: "static-2",
		LastModified: t2, FetchedAt: t2}})
	put(items.Key(t2), b)

	t2c := t2
	st := collector.Status{Updated: now.Add(-3 * time.Minute), OK: true, Stale: []string{},
		Houses: []collector.HouseStatus{{ID: 110, Name: "Alliance Auction House", Auctions: &t2c, Commodities: &t2c},
			{ID: 116, Name: "Blackwater Auction House", Auctions: &t2c, Commodities: &t2c}}}
	sb, _ := json.Marshal(st)
	put(collector.StatusKey, sb)
	return m
}
