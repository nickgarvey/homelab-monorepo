// Reads the user's own data: `wow-addons holdings` and `journalator dump`
// (JSON lines), and the save times of the addons' SavedVariables files.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Holding is one line of `wow-addons holdings`.
type Holding struct {
	Character  string   `json:"character"`
	Faction    string   `json:"faction"`
	Location   string   `json:"location"` // gold|bags|bank|mail|auction|auction_house (a visit: house and updated only)
	House      *int     `json:"house"`
	ItemID     *int     `json:"item_id"`
	Key        *string  `json:"key"`
	Name       *string  `json:"name"`
	Count      *int     `json:"count"`
	Bound      *bool    `json:"bound"`
	UnitBuyout *int64   `json:"unit_buyout"`
	Status     *string  `json:"status"`
	TimeLeftS  *float64 `json:"time_left_s"`
	// Posted, on an auction line: when it was posted (unix time).
	Posted    *int64 `json:"posted"`
	AuctionID *int64 `json:"auction_id"`
	Deposit   *int64 `json:"deposit"`
	Gold      *int64 `json:"gold"`
	MailMoney *int64 `json:"mail_money"`
	// MailLetters, on the gold line: the letters the inbox showed;
	// MailLettersTotal adds those waiting on the server behind a full inbox,
	// whose gold and items no line carries.
	MailLetters      *int `json:"mail_letters"`
	MailLettersTotal *int `json:"mail_letters_total"`
	// MailUpdated, on the gold line: when the mailbox was last seen.
	MailUpdated *int64 `json:"mail_updated"`
	// Slots: the bag slots a bags item takes; StackSize how many fit in one.
	Slots     *int `json:"slots"`
	StackSize *int `json:"stack_size"`
	// BagSlots and BagFree, on the gold line: the bags in all, and free.
	BagSlots *int   `json:"bag_slots"`
	BagFree  *int   `json:"bag_free"`
	Updated  *int64 `json:"updated"`
}

// readHoldings runs `wow-addons holdings`. A missing snapshot (the addon
// has not saved one yet) is not an error: it returns no lines and the reason.
func readHoldings() ([]Holding, string, error) {
	cmd := exec.Command("wow-addons", "holdings")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if i := strings.Index(msg, "\n"); i >= 0 {
			msg = msg[:i]
		}
		msg = regexp.MustCompile(`^lua: [^:]*:[0-9]+: `).ReplaceAllString(msg, "")
		return nil, "holdings unavailable: " + msg, nil
	}
	var out []Holding
	sc := bufio.NewScanner(&stdout)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var h Holding
		if err := json.Unmarshal(line, &h); err != nil {
			return nil, "", fmt.Errorf("wow-addons holdings: %v", err)
		}
		out = append(out, h)
	}
	return out, "", sc.Err()
}

// sameCharacter compares names ignoring case, spaces, dashes and realm
// separators ("Bankalt Gur", "Bankalt-Gur").
func sameCharacter(a, b string) bool { return normName(a) == normName(b) }

func normName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Entry is one line of `journalator dump` (Invoices, Posting, Failures).
// item_id is missing on some entries (seller invoices carry only the name);
// house is present once journalator records it.
type Entry struct {
	Section     string `json:"section"`
	ItemID      *int   `json:"item_id"`
	Key         string `json:"key"`
	ItemName    string `json:"itemName"`
	Count       int    `json:"count"`
	Time        int64  `json:"time"`
	InvoiceType string `json:"invoiceType"`
	FailedType  string `json:"failedType"`
	Value       int64  `json:"value"`
	Consignment int64  `json:"consignment"`
	Buyout      int64  `json:"buyout"`
	Deposit     int64  `json:"deposit"`
	// DepositQuoted is the game's quote, when the charge was less.
	DepositQuoted int64 `json:"deposit_quoted"`
	House         *int  `json:"house"`
	DurationH     int   `json:"duration_h"`
	Source        struct {
		Character string `json:"character"`
	} `json:"source"`
}

// readJournal runs `journalator dump` for the auction sections since a time.
func readJournal(since time.Time) ([]Entry, error) {
	cmd := exec.Command("journalator", "dump",
		"--section", "Invoices,Posting,Failures", "--since", since.UTC().Format(time.RFC3339))
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("journalator dump: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return parseJournal(stdout.Bytes())
}

func parseJournal(b []byte) ([]Entry, error) {
	var out []Entry
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var e Entry
		if err := json.Unmarshal(line, &e); err != nil {
			return nil, fmt.Errorf("journalator dump: %v", err)
		}
		out = append(out, e)
	}
	return out, sc.Err()
}

// wowDir is WoW Forever under Steam's Proton prefix, where journalator and
// wow-addons find it too.
func wowDir() string {
	return filepath.Join(home(), ".local/share/Steam/steamapps/compatdata/2762441279/pfx/drive_c/Program Files (x86)/World of Warcraft/_forever_")
}

// savedVarTime is the modification time of an account-wide SavedVariables
// file (WoW writes them at /reload and logout); zero if missing.
func savedVarTime(name string) time.Time {
	matches, _ := filepath.Glob(filepath.Join(wowDir(), "WTF/Account/*/SavedVariables", name))
	var newest time.Time
	for _, m := range matches {
		if st, err := os.Stat(m); err == nil && st.ModTime().After(newest) {
			newest = st.ModTime()
		}
	}
	return newest
}

// newestSnapshot is the time of a house's newest collector snapshot in the
// local copy, from the file names (<kind>-20261204T050432Z.parquet).
func newestSnapshot(root string, house int) time.Time {
	dates, _ := filepath.Glob(filepath.Join(root, "listings", "house="+strconv.Itoa(house), "date=*"))
	var newest time.Time
	for i := len(dates) - 1; i >= 0 && i >= len(dates)-2; i-- {
		files, _ := filepath.Glob(filepath.Join(dates[i], "*.parquet"))
		for _, f := range files {
			base := strings.TrimSuffix(filepath.Base(f), ".parquet")
			j := strings.LastIndex(base, "-")
			if j < 0 {
				continue
			}
			if t, err := time.Parse("20060102T150405Z", base[j+1:]); err == nil && t.After(newest) {
				newest = t
			}
		}
	}
	return newest
}

// heldStock is each item's units already headed for a house, per (item,
// house): the active auctions there (any character), plus the bank alt's
// unlisted stock in bags, bank and mail, counted toward both houses. A
// carry bought this morning sits in the bags until it is posted; without
// it a new plan buys the same units again.
func heldStock(holdings []Holding) map[[2]int]int {
	held := map[[2]int]int{}
	for _, h := range holdings {
		if h.ItemID == nil || h.Count == nil {
			continue
		}
		switch h.Location {
		case "auction":
			if h.House != nil && (h.Status == nil || *h.Status == "active") {
				held[[2]int{*h.ItemID, *h.House}] += *h.Count
			}
		case "bags", "bank", "mail":
			if !sameCharacter(h.Character, BankAlt) || (h.Bound != nil && *h.Bound) {
				continue
			}
			for _, house := range []int{HouseAlliance, HouseBlackwater} {
				held[[2]int{*h.ItemID, house}] += *h.Count
			}
		}
	}
	return held
}

// carriedStock is the bank alt's units per item in bags, bank and mail, bound
// ones too: what counts against an item's carry limit (CarryRow.MaxCount)
// now or once the mail is taken. Listed units do not count.
func carriedStock(holdings []Holding) map[int]int {
	carried := map[int]int{}
	for _, h := range holdings {
		if h.ItemID == nil || h.Count == nil || !sameCharacter(h.Character, BankAlt) {
			continue
		}
		switch h.Location {
		case "bags", "bank", "mail":
			carried[*h.ItemID] += *h.Count
		}
	}
	return carried
}
