package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
)

// Archive is one decoded Archivist record of JOURNALATOR_ARCHIVE: a store
// (such as SometimesLocked) holds records named Logs-<unix time>, each a
// table of sections (Invoices, Posting, ...) that are arrays of entries.
type Archive struct {
	Store string
	Name  string
	Data  *Table
}

// Entry is one log entry with where it came from.
type Entry struct {
	Section string
	Store   string
	Archive string
	Fields  *Table
}

// Time is the entry's unix time, if it has one.
func (e Entry) Time() (int64, bool) { return getInt(e.Fields, "time") }

var itemIDRe = regexp.MustCompile(`\|Hitem:(\d+)`)

// itemID parses the item id out of an item link such as
// |cnIQ1:|Hitem:2589::::::::21:1490:::::::::|h[Linen Cloth]|h|r.
func itemID(link string) (int64, bool) {
	m := itemIDRe.FindStringSubmatch(link)
	if m == nil {
		return 0, false
	}
	id, err := strconv.ParseInt(m[1], 10, 64)
	return id, err == nil
}

// LoadArchives reads Journalator.lua and decodes every archive record. The
// legacy JOURNALATOR_LOGS table, when not nil, is returned as store
// "JOURNALATOR_LOGS" with an empty archive name.
func LoadArchives(path string) ([]Archive, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	globals, err := ParseSavedVariables(string(src))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return archivesFromGlobals(globals)
}

func archivesFromGlobals(globals map[string]Value) ([]Archive, error) {
	var out []Archive
	if legacy, ok := globals["JOURNALATOR_LOGS"].(*Table); ok {
		out = append(out, Archive{Store: "JOURNALATOR_LOGS", Data: legacy})
	}
	archive, _ := globals["JOURNALATOR_ARCHIVE"].(*Table)
	stores := getTable(archive, "stores")
	if stores == nil {
		if len(out) == 0 {
			return nil, fmt.Errorf("no JOURNALATOR_ARCHIVE.stores table")
		}
		return out, nil
	}
	for _, sk := range stores.SortedKeys() {
		store, ok := stores.Get(sk).(*Table)
		if !ok {
			continue
		}
		for _, rk := range store.SortedKeys() {
			rec, ok := store.Get(rk).(*Table)
			if !ok {
				continue
			}
			data := getString(rec, "data")
			if data == "" {
				continue
			}
			vals, err := unarchive(data)
			if err != nil {
				return nil, fmt.Errorf("store %s record %s: %w", keyString(sk), keyString(rk), err)
			}
			var t *Table
			if len(vals) > 0 {
				t, _ = vals[0].(*Table)
			}
			if t == nil {
				return nil, fmt.Errorf("store %s record %s: decoded value is not a table", keyString(sk), keyString(rk))
			}
			out = append(out, Archive{Store: keyString(sk), Name: keyString(rk), Data: t})
		}
	}
	return out, nil
}

// Entries flattens archives into entries: sections in name order, entries
// in array order. Values in an archive table that are not arrays of tables
// (such as its Version number) are skipped.
func Entries(archives []Archive) []Entry {
	var out []Entry
	for _, a := range archives {
		for _, k := range a.Data.SortedKeys() {
			section, ok := k.(string)
			if !ok {
				continue
			}
			sec, ok := a.Data.Get(k).(*Table)
			if !ok {
				continue
			}
			for _, v := range sec.Array() {
				if e, ok := v.(*Table); ok {
					out = append(out, Entry{Section: section, Store: a.Store, Archive: a.Name, Fields: e})
				}
			}
		}
	}
	return out
}

// Sections lists every section name in the archives, entries or not.
func Sections(archives []Archive) []string {
	seen := map[string]bool{}
	for _, a := range archives {
		for _, k := range a.Data.Keys() {
			if s, ok := k.(string); ok {
				if _, ok := a.Data.Get(k).(*Table); ok {
					seen[s] = true
				}
			}
		}
	}
	var out []string
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// defaultWoWDir is WoW Forever under Steam's Proton prefix.
func defaultWoWDir() string {
	if d := os.Getenv("JOURNALATOR_WOW_DIR"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local/share/Steam/steamapps/compatdata/2762441279/pfx/drive_c/Program Files (x86)/World of Warcraft/_forever_")
}

// resolvePath finds a SavedVariables file. An empty path searches the
// default WoW directory; a directory is taken as a SavedVariables directory
// when it holds the file, and otherwise as a WoW directory to search under
// WTF/Account/*/SavedVariables.
func resolvePath(path, file string) (string, error) {
	dir := path
	if dir == "" {
		dir = defaultWoWDir()
	} else if st, err := os.Stat(path); err != nil {
		return "", err
	} else if !st.IsDir() {
		return path, nil
	}
	if direct := filepath.Join(dir, file); fileExists(direct) {
		return direct, nil
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "WTF", "Account", "*", "SavedVariables", file))
	switch len(matches) {
	case 0:
		return "", fmt.Errorf("no %s under %s/WTF/Account/*/SavedVariables", file, dir)
	case 1:
		return matches[0], nil
	}
	return "", fmt.Errorf("several accounts have %s; pass one as the path: %v", file, matches)
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}
