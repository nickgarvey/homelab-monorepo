package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// ItemData is what our AuctionatorNeutralHouse addon recorded about items
// (AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA in AuctionatorNeutralHouse.lua, see
// packages/wow-addons/AuctionatorNeutralHouse/ItemData.lua): vendor sell
// prices, which auction deposits are a share of, and item names. The addon
// starts its item records over on each game build but keeps every sell price
// it has seen in "sells", so an item not yet seen on this build takes its
// sell price from there.
type ItemData struct {
	Sell  map[int64]int64     // vendor sell price in copper, by item id
	Stack map[int64]int64     // how many fit in one bag slot, by item id, where recorded
	names map[string][]string // item name -> item keys with that name
}

// LoadItemData reads AuctionatorNeutralHouse.lua.
func LoadItemData(path string) (*ItemData, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	globals, err := ParseSavedVariables(string(src))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	root, _ := globals["AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA"].(*Table)
	if root == nil {
		return nil, errors.New(path + ": no AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA table")
	}
	d := &ItemData{Sell: map[int64]int64{}, Stack: map[int64]int64{}, names: map[string][]string{}}
	if items := getTable(root, "items"); items != nil {
		for _, k := range items.Keys() {
			id, ok := k.(int64)
			it, _ := items.Get(k).(*Table)
			if !ok || it == nil {
				continue
			}
			if sell, ok := getInt(it, "sell"); ok {
				d.Sell[id] = sell
			}
			if stack, ok := getInt(it, "stack"); ok {
				d.Stack[id] = stack
			}
			d.addName(getString(it, "name"), strconv.FormatInt(id, 10))
		}
	}
	if sells := getTable(root, "sells"); sells != nil {
		for _, k := range sells.Keys() {
			id, ok := k.(int64)
			sell, okSell := sells.Get(k).(int64)
			if f, isFloat := sells.Get(k).(float64); isFloat {
				sell, okSell = int64(f), true
			}
			if _, have := d.Sell[id]; ok && okSell && !have {
				d.Sell[id] = sell
			}
		}
	}
	if variants := getTable(root, "variants"); variants != nil {
		for _, k := range variants.Keys() {
			key, ok := k.(string)
			v, _ := variants.Get(k).(*Table)
			if !ok || v == nil {
				continue
			}
			d.addName(getString(v, "name"), normalizeKey(key))
		}
	}
	return d, nil
}

func (d *ItemData) addName(name, key string) {
	if name == "" {
		return
	}
	for _, k := range d.names[name] {
		if k == key {
			return
		}
	}
	d.names[name] = append(d.names[name], key)
}

// keyForName is the one item key with this name, if exactly one has it.
func (d *ItemData) keyForName(name string) (string, bool) {
	if d == nil || len(d.names[name]) != 1 {
		return "", false
	}
	return d.names[name][0], true
}

// normalizeKey writes a plain item's key as "<id>": the addon writes
// "<id>:" for an item without bonus ids.
func normalizeKey(k string) string { return strings.TrimSuffix(k, ":") }

// keyItemID is the item id at the start of an item key.
func keyItemID(key string) (int64, bool) {
	id, _, _ := strings.Cut(key, ":")
	n, err := strconv.ParseInt(id, 10, 64)
	return n, err == nil
}

// linkKey is an item link's key: "<id>" for a plain item and
// "<id>:<bonus ids, comma-separated>" for one with bonus ids (suffixed
// gear), as ItemData.lua and Holdings.lua make it. The fields after "item:"
// are the id, enchant, four gems, suffix, unique id, level, spec, modifier
// mask, context, the number of bonus ids, then those.
func linkKey(link string) (string, bool) {
	i := strings.Index(link, "item:")
	if i < 0 {
		return "", false
	}
	body := link[i+len("item:"):]
	if j := strings.IndexAny(body, "|["); j >= 0 {
		body = body[:j]
	}
	f := strings.Split(body, ":")
	if _, err := strconv.ParseInt(f[0], 10, 64); err != nil {
		return "", false
	}
	var bonuses []string
	if len(f) > 12 {
		n, _ := strconv.Atoi(f[12])
		for k := 13; k < 13+n && k < len(f); k++ {
			if _, err := strconv.ParseInt(f[k], 10, 64); err == nil {
				bonuses = append(bonuses, f[k])
			}
		}
	}
	if len(bonuses) == 0 {
		return f[0], true
	}
	return f[0] + ":" + strings.Join(bonuses, ","), true
}
