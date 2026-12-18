// The item ids the auction houses list as commodities, for journalator:
// Blackwater quotes a commodity's deposit at five times what it charges, and
// the log does not say which posts were commodities.
package main

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

func commoditiesPath() string {
	return filepath.Join(home(), ".local/share/wow-trade/commodities.txt")
}

// updateCommodities adds the commodities the collector saw lately to the
// file: everything it has when there is no file yet, else the last two days.
func updateCommodities(now time.Time) error {
	path := commoditiesPath()
	ids := map[int]bool{}
	src, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, f := range strings.Fields(string(src)) {
		if id, err := strconv.Atoi(f); err == nil {
			ids[id] = true
		}
	}
	since := now.Add(-48 * time.Hour)
	if len(ids) == 0 {
		since = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC) // before the collector's first snapshot
	}
	var rows []struct {
		ItemID int `json:"item_id"`
	}
	if err := runSQL("commodities.sql", map[string]any{"wowah_root": wowahRoot(), "since": since}, &rows); err != nil {
		return err
	}
	before := len(ids)
	for _, r := range rows {
		ids[r.ItemID] = true
	}
	if len(ids) == before {
		return nil
	}
	sorted := make([]int, 0, len(ids))
	for id := range ids {
		sorted = append(sorted, id)
	}
	sort.Ints(sorted)
	var b strings.Builder
	for _, id := range sorted {
		b.WriteString(strconv.Itoa(id) + "\n")
	}
	return writeFileAtomic(path, []byte(b.String()))
}

// writeFileAtomic replaces a file in one step, so a reader never sees half
// of it.
func writeFileAtomic(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
