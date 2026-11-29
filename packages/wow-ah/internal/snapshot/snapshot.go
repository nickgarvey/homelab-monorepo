// Package snapshot turns one auction API response into what the collector
// stores: the response as fetched, zstd-compressed, and a Parquet table with
// one row per listing.
//
// Object keys (bucket wow-ah):
//
//	raw/<house>/<kind>/<YYYY-MM-DD>/<YYYYMMDDTHHMMSSZ>.json.zst
//	listings/house=<house>/date=<YYYY-MM-DD>/<kind>-<YYYYMMDDTHHMMSSZ>.parquet
//
// kind is "auctions" (items listed one by one, with a stack buyout and bid)
// or "commodities" (stackable goods with a unit price). The time is the
// snapshot's Last-Modified. The house is in the listings path, not in the
// rows, so DuckDB's hive partitioning supplies it.
package snapshot

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/parquet-go/parquet-go"
)

const (
	Auctions    = "auctions"
	Commodities = "commodities"
)

var Kinds = []string{Auctions, Commodities}

const stampLayout = "20060102T150405Z"

func Stamp(t time.Time) string { return t.UTC().Format(stampLayout) }

func RawKey(house int, kind string, t time.Time) string {
	t = t.UTC()
	return fmt.Sprintf("raw/%d/%s/%s/%s.json.zst", house, kind, t.Format("2006-01-02"), Stamp(t))
}

func ListingsKey(house int, kind string, t time.Time) string {
	t = t.UTC()
	return fmt.Sprintf("listings/house=%d/date=%s/%s-%s.parquet", house, t.Format("2006-01-02"), kind, Stamp(t))
}

// Modifier is one of an item's modifiers (type and value, as the API gives).
type Modifier struct {
	Type  int32 `parquet:"type"`
	Value int32 `parquet:"value"`
}

// Listing is one row. Copper amounts are int64; absent values are null.
type Listing struct {
	SnapshotTime time.Time  `parquet:"snapshot_time,timestamp(millisecond)"`
	Kind         string     `parquet:"kind,dict"`
	AuctionID    int64      `parquet:"auction_id"`
	ItemID       int32      `parquet:"item_id"`
	Quantity     int32      `parquet:"quantity"`
	UnitPrice    *int64     `parquet:"unit_price,optional"` // commodities; for auctions, buyout / quantity
	Buyout       *int64     `parquet:"buyout,optional"`     // auctions: whole stack
	Bid          *int64     `parquet:"bid,optional"`        // auctions: whole stack
	TimeLeft     string     `parquet:"time_left,dict"`      // SHORT, MEDIUM, LONG, VERY_LONG
	Context      *int32     `parquet:"context,optional"`
	BonusLists   []int32    `parquet:"bonus_lists,list"`
	Modifiers    []Modifier `parquet:"modifiers,list"`
	PetSpeciesID *int32     `parquet:"pet_species_id,optional"`
	PetBreedID   *int32     `parquet:"pet_breed_id,optional"`
	PetLevel     *int32     `parquet:"pet_level,optional"`
	PetQualityID *int32     `parquet:"pet_quality_id,optional"`
}

type apiAuction struct {
	ID   int64 `json:"id"`
	Item struct {
		ID           int32      `json:"id"`
		Context      *int32     `json:"context"`
		BonusLists   []int32    `json:"bonus_lists"`
		Modifiers    []Modifier `json:"modifiers"`
		PetSpeciesID *int32     `json:"pet_species_id"`
		PetBreedID   *int32     `json:"pet_breed_id"`
		PetLevel     *int32     `json:"pet_level"`
		PetQualityID *int32     `json:"pet_quality_id"`
	} `json:"item"`
	Quantity  int32  `json:"quantity"`
	UnitPrice *int64 `json:"unit_price"`
	Buyout    *int64 `json:"buyout"`
	Bid       *int64 `json:"bid"`
	TimeLeft  string `json:"time_left"`
}

// Parse reads an auctions or commodities response.
func Parse(body []byte, kind string, t time.Time) ([]Listing, error) {
	var doc struct {
		Auctions []apiAuction `json:"auctions"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", kind, err)
	}
	out := make([]Listing, 0, len(doc.Auctions))
	for _, a := range doc.Auctions {
		l := Listing{
			SnapshotTime: t.UTC(), Kind: kind, AuctionID: a.ID, ItemID: a.Item.ID, Quantity: a.Quantity,
			UnitPrice: a.UnitPrice, Buyout: a.Buyout, Bid: a.Bid, TimeLeft: a.TimeLeft,
			Context: a.Item.Context, BonusLists: a.Item.BonusLists, Modifiers: a.Item.Modifiers,
			PetSpeciesID: a.Item.PetSpeciesID, PetBreedID: a.Item.PetBreedID,
			PetLevel: a.Item.PetLevel, PetQualityID: a.Item.PetQualityID,
		}
		if l.UnitPrice == nil && l.Buyout != nil && l.Quantity > 0 {
			u := *l.Buyout / int64(l.Quantity)
			l.UnitPrice = &u
		}
		out = append(out, l)
	}
	return out, nil
}

// ItemIDs are the distinct items in listings.
func ItemIDs(ls []Listing) map[int32]struct{} {
	out := map[int32]struct{}{}
	for _, l := range ls {
		out[l.ItemID] = struct{}{}
	}
	return out
}

// Parquet encodes rows of any struct type with zstd compression.
func Parquet[T any](rows []T) ([]byte, error) {
	var buf bytes.Buffer
	w := parquet.NewGenericWriter[T](&buf, parquet.Compression(&parquet.Zstd))
	if _, err := w.Write(rows); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ReadParquet decodes what Parquet wrote (tests, internal/reader).
func ReadParquet[T any](b []byte) ([]T, error) {
	return parquet.Read[T](bytes.NewReader(b), int64(len(b)))
}

var encoder, _ = zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedBetterCompression))

// Zstd compresses a raw response.
func Zstd(b []byte) []byte { return encoder.EncodeAll(b, nil) }

// Unzstd reverses Zstd.
func Unzstd(b []byte) ([]byte, error) {
	d, err := zstd.NewReader(nil)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	return d.DecodeAll(b, nil)
}
