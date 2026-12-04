// The user's Auctionator scans (`journalator auctionator`): current to the
// minute where the collector is up to an hour old, but only the cheapest
// unit price and the units available per item and day at the house scanned.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ScanInfo is the Auctionator scan of one house's table.
type ScanInfo struct {
	Realm      string    `json:"realm"`
	Saved      time.Time `json:"saved"` // Auctionator.lua's modification time
	NewestDay  int64     `json:"newest_day"`
	NewestDate string    `json:"newest_date"`
	Today      int64     `json:"today"` // the game client's scan day now
}

// ScanPrice is one line of `journalator auctionator prices`.
type ScanPrice struct {
	Realm        string `json:"realm"`
	Key          string `json:"key"`
	ItemID       int    `json:"item_id"`
	Suffix       string `json:"suffix"`
	SuffixIndex  int    `json:"suffix_index"`
	LastMin      *int64 `json:"last_min"`
	LastSeenDay  int64  `json:"last_seen_day"`
	LastSeenDate string `json:"last_seen_date"`
	Available    int64  `json:"available"`
}

// scanRealm is Auctionator's table for a house.
func scanRealm(house int) string {
	if house == HouseBlackwater {
		return ScanRealmNeutral
	}
	return ScanRealmAlliance
}

var (
	scanInfoLine  = regexp.MustCompile(`^(PvP [A-Za-z]+)\s+\d+\s+(\d+) \((\d{4}-\d\d-\d\d)\)`)
	scanTodayLine = regexp.MustCompile(`^today\s+scan day (\d+)`)
)

// parseScanInfo reads `journalator auctionator scan-info` for one realm.
func parseScanInfo(out []byte, realm string) (*ScanInfo, error) {
	info := &ScanInfo{Realm: realm}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if m := scanInfoLine.FindStringSubmatch(line); m != nil && m[1] == realm {
			info.NewestDay, _ = strconv.ParseInt(m[2], 10, 64)
			info.NewestDate = m[3]
		}
		if m := scanTodayLine.FindStringSubmatch(line); m != nil {
			info.Today, _ = strconv.ParseInt(m[1], 10, 64)
		}
	}
	if info.NewestDay == 0 {
		return nil, fmt.Errorf("no %q table in the scan", realm)
	}
	return info, nil
}

// readScan reads one realm's table of the Auctionator scan for some items,
// and the table's newest scan day.
func readScan(realm string, ids []int) ([]ScanPrice, *ScanInfo, error) {
	jn := envOr("JOURNALATOR", "journalator")
	var buf, errb bytes.Buffer
	cmd := exec.Command(jn, "auctionator", "scan-info")
	cmd.Stdout, cmd.Stderr = &buf, &errb
	if err := cmd.Run(); err != nil {
		return nil, nil, fmt.Errorf("journalator auctionator scan-info: %v: %s", err, strings.TrimSpace(errb.String()))
	}
	info, err := parseScanInfo(buf.Bytes(), realm)
	if err != nil {
		return nil, nil, err
	}
	info.Saved = savedVarTime("Auctionator.lua").UTC()
	if len(ids) == 0 {
		return nil, info, nil
	}
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.Itoa(id)
	}
	buf.Reset()
	errb.Reset()
	cmd = exec.Command(jn, "auctionator", "prices", "--realm", realm, "--items", strings.Join(parts, ","))
	cmd.Stdout, cmd.Stderr = &buf, &errb
	if err := cmd.Run(); err != nil {
		return nil, nil, fmt.Errorf("journalator auctionator prices: %v: %s", err, strings.TrimSpace(errb.String()))
	}
	var out []ScanPrice
	sc := bufio.NewScanner(&buf)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var p ScanPrice
		if err := json.Unmarshal(line, &p); err != nil {
			return nil, nil, fmt.Errorf("journalator auctionator prices: %v", err)
		}
		out = append(out, p)
	}
	return out, info, sc.Err()
}

// SourceScan is the source house's scan as carry and recipes use it: the
// cheapest unit price per plain item key, when the scan is newer than the
// collector's snapshot of that house.
type SourceScan struct {
	Info   *ScanInfo
	Prices map[string]ScanPrice // plain item keys seen on the newest scan day
}

// price is the scan's cheapest unit of a plain item key; ok is false when
// the item was not seen in the latest scan (nothing listed).
func (s *SourceScan) price(key string) (ScanPrice, bool) {
	p, ok := s.Prices[key]
	return p, ok && p.LastMin != nil
}

// sourceScan reads the source house's scan for some items. It returns nil
// with a note when there is no scan of that house from today, or when the
// file was saved before the collector's snapshot (the collector is newer).
func sourceScan(house int, ids []int, snapshot time.Time, now time.Time) (*SourceScan, string) {
	realm := scanRealm(house)
	prices, info, err := readScan(realm, ids)
	if err != nil {
		return nil, fmt.Sprintf("%d: no Auctionator scan (%v); buy prices from the collector", house, err)
	}
	if ok, why := scanNewer(info, snapshot); !ok {
		return nil, fmt.Sprintf("%d: buy prices from the collector (%s snapshot); the Auctionator %s scan %s",
			house, snapshot.UTC().Format("Jan 2 15:04 UTC"), realm, why)
	}
	s := &SourceScan{Info: info, Prices: map[string]ScanPrice{}}
	for _, p := range prices {
		if p.Key == strconv.Itoa(p.ItemID) && p.LastSeenDay == info.NewestDay {
			s.Prices[p.Key] = p
		}
	}
	return s, fmt.Sprintf("%d: buy prices from the Auctionator %s scan of %s (file saved %s, %s ago), newer than the collector's %s snapshot",
		house, realm, info.NewestDate, info.Saved.In(pacific).Format("Jan 2 3:04pm"), dur(now.Sub(info.Saved).Round(time.Minute)),
		snapshot.UTC().Format("15:04 UTC"))
}

// scanNewer: the realm was scanned today (the client's day) and the file
// saved after the collector's snapshot. Scan days have no time, so a table
// scanned this morning and saved again tonight passes; the skill has the
// user scan the source house just before buying.
func scanNewer(info *ScanInfo, snapshot time.Time) (bool, string) {
	switch {
	case info.Today != 0 && info.NewestDay < info.Today:
		return false, fmt.Sprintf("is from %s, not today", info.NewestDate)
	case !info.Saved.After(snapshot):
		return false, fmt.Sprintf("was saved %s, before it", info.Saved.UTC().Format("Jan 2 15:04 UTC"))
	}
	return true, ""
}
