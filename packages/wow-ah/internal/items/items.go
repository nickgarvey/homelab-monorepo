// Package items holds item details (name, quality, vendor prices, class)
// from the static Game Data API. They change only when Blizzard republishes
// the game data, which so far happens once per client build, so the
// collector keeps every version it sees instead of overwriting:
//
//	items/date=<YYYY-MM-DD>/items-<YYYYMMDDTHHMMSSZ>.parquet
//
// one file per collector cycle that fetched new or changed items. The latest
// row per item_id (by last_modified, then fetched_at) is the current one.
package items

import (
	"encoding/json"
	"fmt"
	"time"
)

// Record is one version of an item.
type Record struct {
	ItemID        int32     `parquet:"item_id"`
	FetchedAt     time.Time `parquet:"fetched_at,timestamp(millisecond)"`
	LastModified  time.Time `parquet:"last_modified,timestamp(millisecond)"`
	Namespace     string    `parquet:"namespace,dict"` // e.g. static-1.60.1_70399-forever-us
	Name          string    `parquet:"name"`
	Quality       string    `parquet:"quality,dict"`
	Level         int32     `parquet:"level"`
	RequiredLevel int32     `parquet:"required_level"`
	ItemClass     string    `parquet:"item_class,dict"`
	ItemSubclass  string    `parquet:"item_subclass,dict"`
	InventoryType string    `parquet:"inventory_type,dict"`
	PurchasePrice int64     `parquet:"purchase_price"`
	SellPrice     int64     `parquet:"sell_price"` // what a vendor pays, copper
	MaxCount      int32     `parquet:"max_count"`
	IsEquippable  bool      `parquet:"is_equippable"`
	IsStackable   bool      `parquet:"is_stackable"`
	Raw           string    `parquet:"raw"` // the API document, for fields not flattened here
}

func Key(t time.Time) string {
	t = t.UTC()
	return fmt.Sprintf("items/date=%s/items-%s.parquet", t.Format("2006-01-02"), t.Format("20060102T150405Z"))
}

// Effects is the tooltip text of the item's spells in its Raw document
// (preview_item.spells[].description), e.g. "Use: Restores 841 health over
// 27 sec. ...": what a consumable does or an equip effect gives. It is nil
// when the item has none or Raw cannot be read.
func (r Record) Effects() []string {
	var d struct {
		PreviewItem struct {
			Spells []struct {
				Description string `json:"description"`
			} `json:"spells"`
		} `json:"preview_item"`
	}
	if r.Raw == "" || json.Unmarshal([]byte(r.Raw), &d) != nil {
		return nil
	}
	var out []string
	for _, s := range d.PreviewItem.Spells {
		if s.Description != "" {
			out = append(out, s.Description)
		}
	}
	return out
}

// Parse reads /data/wow/item/<id>.
func Parse(body []byte, namespace string, lastModified, fetched time.Time) (Record, error) {
	var d struct {
		ID      int32 `json:"id"`
		Name    string
		Quality struct {
			Type string `json:"type"`
		} `json:"quality"`
		Level         int32 `json:"level"`
		RequiredLevel int32 `json:"required_level"`
		ItemClass     struct {
			Name string `json:"name"`
		} `json:"item_class"`
		ItemSubclass struct {
			Name string `json:"name"`
		} `json:"item_subclass"`
		InventoryType struct {
			Type string `json:"type"`
		} `json:"inventory_type"`
		PurchasePrice int64 `json:"purchase_price"`
		SellPrice     int64 `json:"sell_price"`
		MaxCount      int32 `json:"max_count"`
		IsEquippable  bool  `json:"is_equippable"`
		IsStackable   bool  `json:"is_stackable"`
	}
	if err := json.Unmarshal(body, &d); err != nil {
		return Record{}, fmt.Errorf("item: %w", err)
	}
	return Record{
		ItemID: d.ID, FetchedAt: fetched.UTC(), LastModified: lastModified.UTC(), Namespace: namespace,
		Name: d.Name, Quality: d.Quality.Type, Level: d.Level, RequiredLevel: d.RequiredLevel,
		ItemClass: d.ItemClass.Name, ItemSubclass: d.ItemSubclass.Name, InventoryType: d.InventoryType.Type,
		PurchasePrice: d.PurchasePrice, SellPrice: d.SellPrice, MaxCount: d.MaxCount,
		IsEquippable: d.IsEquippable, IsStackable: d.IsStackable, Raw: string(body),
	}, nil
}
