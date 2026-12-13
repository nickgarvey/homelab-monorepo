// journalator reads WoW addons' SavedVariables: Journalator's compressed log
// archives (Journalator.lua), Auctionator's price scans (Auctionator.lua, see
// auctionator.go), and our
// AuctionatorNeutralHouse addon's item data (itemdata.go). It works out the
// item and auction house of each log entry (annotate.go) and follows bought
// lots to their outcome (ledger.go).
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const usage = `usage: journalator <command> [flags] [path]

Commands:
  dump     every log entry as a JSON line
  summary  entries per section with their time range, and auction house totals
  ledger   lots from buy to outcome, tagged by trading method, and a
           summary per item and house; see journalator ledger --help
  auctionator COMMAND
           Auctionator.lua: price scans;
           see journalator auctionator --help

path is a SavedVariables file, a SavedVariables directory, or a WoW
directory to search under WTF/Account/*/SavedVariables. Without one,
journalator searches $JOURNALATOR_WOW_DIR, or else WoW Forever under Steam's
Proton prefix.

Flags (dump, summary):
  --section NAMES  only these sections (comma-separated, any case)
  --since WHEN     only entries at or after WHEN: an RFC 3339 time, a date
                   (2026-11-28, UTC), or an age such as 36h or 7d
Flags (dump, summary, ledger):
  --character NAME only this character's entries, such as "Bankalt Gur"
                   (any case)
Flags (dump, ledger):
  --item-data FILE our AuctionatorNeutralHouse addon's SavedVariables, for
                   vendor sell prices and item names (default:
                   AuctionatorNeutralHouse.lua next to Journalator.lua, if
                   there)
Flags (dump, summary, ledger):
  --commodities FILE  item ids the auction houses list as commodities, one a
                   line (default ~/.local/share/wow-trade/commodities.txt,
                   which wow-trade books writes); items that stack count too
  --estimates FILE entries written by hand for what the log lost in a game
                   crash, as dump's JSON lines; their store is "Estimated"
                   (default ~/.local/share/wow-trade/estimated.jsonl)

A post's deposit is what it was charged. Journalator logs the game's quote,
which for a commodity on Blackwater is five times the charge; dump keeps it
as deposit_quoted.

dump adds to entries with an item:
  item_id, key     the item id and key ("<id>", or "<id>:<bonus ids>" for
                   suffixed gear); null when unresolved
  item_id_source   link (the entry's own link), log (another entry's link
                   with the same name: seller invoices have only the name),
                   item_data (our addon's item data, by name) or unresolved
and to auction house entries (Invoices, Posting, Failures):
  house            110 (faction house), 116 (Blackwater), or null when the
                   evidence fits both or there is none (buyer invoices)
  house_source     cut (a sale's cut: 5% or 15%), deposit (a post's deposit
                   against the vendor sell price and the house's rates),
                   session (a post between posts at one house by the same
                   character minutes apart, with no flight between), post (an
                   expiry, cancellation or sale matched to posts at one house)
  duration_h       posts: 2, 8 or 24 when the deposit tells, else null
`

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "journalator:", err)
		os.Exit(1)
	}
}

type options struct {
	path      string
	sections  map[string]bool
	since     *time.Time
	character string
	itemData  string
	// commodities and estimates are the files of deposits.go.
	commodities, estimates string
	plans                  string
	events                 bool
	now                    time.Time
}

func run(args []string, stdout io.Writer) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(stdout, usage)
		return nil
	}
	cmd, args := args[0], args[1:]
	if cmd == "auctionator" {
		w := bufio.NewWriter(stdout)
		defer w.Flush()
		return runAuctionator(args, w, time.Now())
	}
	if cmd == "ledger" && len(args) > 0 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		fmt.Fprint(stdout, ledgerUsage)
		return nil
	}
	opts, err := parseFlags(cmd, args, time.Now())
	if err != nil {
		return err
	}
	w := bufio.NewWriter(stdout)
	defer w.Flush()
	switch cmd {
	case "dump", "summary", "ledger":
		path, err := resolvePath(opts.path, "Journalator.lua")
		if err != nil {
			return err
		}
		archives, err := LoadArchives(path)
		if err != nil {
			return err
		}
		var data *ItemData
		if data, err = loadItemDataFor(path, opts.itemData); err != nil {
			return err
		}
		commodities, err := loadCommodities(opts.commodities)
		if err != nil {
			return err
		}
		estimates, err := loadEstimates(opts.estimates)
		if err != nil {
			return err
		}
		entries := append(Entries(archives), estimates...)
		switch cmd {
		case "dump":
			return dump(w, entries, data, commodities, opts)
		case "summary":
			chargeDeposits(entries, annotate(entries, data), data, commodities)
			fmt.Fprintf(w, "%s\n\n", path)
			return summary(w, Sections(archives), entries, opts)
		default:
			plans, err := LoadPlans(opts.plans)
			if err != nil {
				return err
			}
			pending, err := loadPendingBuys(pendingPathFor(path, opts.itemData))
			if err != nil {
				return err
			}
			return ledger(w, append(entries, pending...), data, commodities, plans, opts)
		}
	}
	return fmt.Errorf("unknown command %q\n\n%s", cmd, usage)
}

// parseFlags accepts flags before and after the path.
func parseFlags(cmd string, args []string, now time.Time) (options, error) {
	var opts options
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	section := fs.String("section", "", "")
	since := fs.String("since", "", "")
	fs.StringVar(&opts.character, "character", "", "")
	fs.StringVar(&opts.itemData, "item-data", "", "")
	fs.StringVar(&opts.commodities, "commodities", wowTradeFile("commodities.txt"), "")
	fs.StringVar(&opts.estimates, "estimates", wowTradeFile("estimated.jsonl"), "")
	if cmd == "ledger" {
		fs.StringVar(&opts.plans, "plans", defaultPlansDir(), "")
		fs.BoolVar(&opts.events, "events", false, "")
	}
	opts.now = now
	rest, err := parseInterspersed(fs, args)
	if err != nil {
		return opts, fmt.Errorf("%v\n\n%s", err, usage)
	}
	if len(rest) > 1 {
		return opts, fmt.Errorf("one path at most, got %q", rest)
	}
	if len(rest) == 1 {
		opts.path = rest[0]
	}
	if *section != "" {
		opts.sections = map[string]bool{}
		for _, s := range strings.Split(*section, ",") {
			if s = strings.TrimSpace(s); s != "" {
				opts.sections[strings.ToLower(s)] = true
			}
		}
	}
	if opts.events && opts.character == "" {
		return opts, fmt.Errorf("--events needs --character: the books are one character's")
	}
	if *since != "" {
		t, err := parseSince(*since, now)
		if err != nil {
			return opts, err
		}
		opts.since = &t
	}
	return opts, nil
}

var ageRe = regexp.MustCompile(`^(\d+(?:\.\d+)?)d$`)

func parseSince(s string, now time.Time) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t, nil
	}
	if m := ageRe.FindStringSubmatch(s); m != nil {
		days, _ := strconv.ParseFloat(m[1], 64)
		return now.Add(-time.Duration(days * 24 * float64(time.Hour))), nil
	}
	if d, err := time.ParseDuration(s); err == nil && d >= 0 {
		return now.Add(-d), nil
	}
	return time.Time{}, fmt.Errorf("--since %q: want an RFC 3339 time, a date (2006-01-02) or an age (36h, 7d)", s)
}

// keep applies --section, --since and --character. With --since, entries
// without a time are left out.
func (o options) keep(e Entry) bool {
	if !o.keepCharacter(e) {
		return false
	}
	if o.sections != nil && !o.sections[strings.ToLower(e.Section)] {
		return false
	}
	if o.since != nil {
		t, ok := e.Time()
		if !ok || t < o.since.Unix() {
			return false
		}
	}
	return true
}

func (o options) keepCharacter(e Entry) bool {
	return o.character == "" || strings.EqualFold(getString(getTable(e.Fields, "source"), "character"), o.character)
}

func (o options) keepSection(s string) bool {
	return o.sections == nil || o.sections[strings.ToLower(s)]
}

// loadItemDataFor loads --item-data, or else AuctionatorNeutralHouse.lua
// next to Journalator.lua when it is there; without either it returns nil.
func loadItemDataFor(journalator, flagPath string) (*ItemData, error) {
	if flagPath != "" {
		return LoadItemData(flagPath)
	}
	p := filepath.Join(filepath.Dir(journalator), "AuctionatorNeutralHouse.lua")
	if !fileExists(p) {
		return nil, nil
	}
	return LoadItemData(p)
}

// entryJSON is an entry's JSON line: section, store and archive first,
// then the entry's own fields, then what annotate found out (item_id, key,
// house, ...) and time_utc when they apply.
func entryJSON(e Entry, a Ann) ([]byte, error) {
	fields, err := toJSON(e.Fields)
	if err != nil {
		return nil, err
	}
	m, ok := fields.(map[string]any)
	if !ok {
		m = map[string]any{}
	}
	var b bytes.Buffer
	b.WriteByte('{')
	write := func(k string, v any) error {
		if b.Len() > 1 {
			b.WriteByte(',')
		}
		kj, _ := json.Marshal(k)
		vj, err := json.Marshal(v)
		if err != nil {
			return err
		}
		b.Write(kj)
		b.WriteByte(':')
		b.Write(vj)
		return nil
	}
	reserved := map[string]bool{"section": true, "store": true, "archive": true, "item_id": true, "time_utc": true,
		"key": true, "item_id_source": true, "house": true, "house_source": true, "duration_h": true}
	write("section", e.Section)
	write("store", e.Store)
	write("archive", e.Archive)
	keys := make([]string, 0, len(m))
	for k := range m {
		if !reserved[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		if err := write(k, m[k]); err != nil {
			return nil, err
		}
	}
	for _, kv := range annJSON(e, a) {
		write(kv[0].(string), kv[1])
	}
	if t, ok := e.Time(); ok {
		write("time_utc", time.Unix(t, 0).UTC().Format(time.RFC3339))
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func dump(w io.Writer, entries []Entry, data *ItemData, commodities map[int64]bool, opts options) error {
	anns := annotate(entries, data)
	chargeDeposits(entries, anns, data, commodities)
	for i, e := range entries {
		if !opts.keep(e) {
			continue
		}
		line, err := entryJSON(e, anns[i])
		if err != nil {
			return fmt.Errorf("%s entry in %s/%s: %w", e.Section, e.Store, e.Archive, err)
		}
		w.Write(line)
		io.WriteString(w, "\n")
	}
	return nil
}

// money formats copper as gold, silver and copper, such as "-1g 02s 03c".
func money(c int64) string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	g, s, cu := c/10000, c/100%100, c%100
	switch {
	case g > 0:
		return fmt.Sprintf("%s%dg %02ds %02dc", sign, g, s, cu)
	case s > 0:
		return fmt.Sprintf("%s%ds %02dc", sign, s, cu)
	}
	return fmt.Sprintf("%s%dc", sign, cu)
}

// AHTotals are the auction house money flows, in copper.
type AHTotals struct {
	Spent            int64 // buyer invoices: value
	Bought           int   // buyer invoices
	Received         int64 // seller invoices: value - consignment
	Sold             int   // seller invoices
	DepositsPaid     int64 // Posting: deposit
	DepositsReturned int64 // seller invoices: deposit
	DepositsLost     int64 // failures, priced from the postings they came from
	Failures         int
	Unmatched        int // failed units with no earlier posting in the logs
}

// Net is received - spent - deposits lost.
func (t AHTotals) Net() int64 { return t.Received - t.Spent - t.DepositsLost }

// ahTotals adds up the auction house sections. A failure (an expired or
// cancelled auction) records no deposit, so its loss comes from the
// postings: per character and item, posted units are used up oldest first
// by seller invoices and failures, and each failed unit loses its posting's
// deposit per unit.
func ahTotals(entries []Entry) AHTotals {
	var t AHTotals
	type lot struct {
		units   int64
		deposit int64 // remaining deposit for the remaining units
	}
	type event struct {
		time  int64
		order int // postings before sales before failures at the same second
		e     Entry
	}
	var events []event
	for _, e := range entries {
		at, _ := e.Time()
		switch e.Section {
		case "Invoices":
			value, _ := getInt(e.Fields, "value")
			switch getString(e.Fields, "invoiceType") {
			case "buyer":
				t.Spent += value
				t.Bought++
			case "seller":
				cons, _ := getInt(e.Fields, "consignment")
				dep, _ := getInt(e.Fields, "deposit")
				t.Received += value - cons
				t.DepositsReturned += dep
				t.Sold++
				events = append(events, event{at, 1, e})
			}
		case "Posting":
			dep, _ := getInt(e.Fields, "deposit")
			t.DepositsPaid += dep
			events = append(events, event{at, 0, e})
		case "Failures":
			t.Failures++
			events = append(events, event{at, 2, e})
		}
	}
	sort.SliceStable(events, func(i, j int) bool {
		if events[i].time != events[j].time {
			return events[i].time < events[j].time
		}
		return events[i].order < events[j].order
	})
	lots := map[string][]*lot{}
	key := func(e Entry) string {
		item := getString(e.Fields, "itemName")
		if id, ok := itemID(getString(e.Fields, "itemLink")); ok {
			item = strconv.FormatInt(id, 10)
		}
		src := getTable(e.Fields, "source")
		return getString(src, "realm") + "\x00" + getString(src, "character") + "\x00" + item
	}
	for _, ev := range events {
		k := key(ev.e)
		units, ok := getInt(ev.e.Fields, "count")
		if !ok || units < 1 {
			units = 1
		}
		if ev.order == 0 {
			dep, _ := getInt(ev.e.Fields, "deposit")
			lots[k] = append(lots[k], &lot{units: units, deposit: dep})
			continue
		}
		for units > 0 && len(lots[k]) > 0 {
			l := lots[k][0]
			n := min(units, l.units)
			share := l.deposit * n / l.units
			l.units -= n
			l.deposit -= share
			units -= n
			if ev.order == 2 {
				t.DepositsLost += share
			}
			if l.units == 0 {
				lots[k] = lots[k][1:]
			}
		}
		if ev.order == 2 {
			t.Unmatched += int(units)
		}
	}
	return t
}

func summary(w io.Writer, sections []string, entries []Entry, opts options) error {
	type sec struct {
		n        int
		lo, hi   int64
		hasTimes bool
	}
	secs := map[string]*sec{}
	for _, s := range sections {
		if opts.keepSection(s) {
			secs[s] = &sec{}
		}
	}
	var kept []Entry
	for _, e := range entries {
		if !opts.keep(e) {
			continue
		}
		kept = append(kept, e)
		s := secs[e.Section]
		if s == nil {
			s = &sec{}
			secs[e.Section] = s
		}
		s.n++
		if t, ok := e.Time(); ok {
			if !s.hasTimes || t < s.lo {
				s.lo = t
			}
			if !s.hasTimes || t > s.hi {
				s.hi = t
			}
			s.hasTimes = true
		}
	}
	names := make([]string, 0, len(secs))
	for n := range secs {
		names = append(names, n)
	}
	sort.Strings(names)
	fmtTime := func(t int64) string { return time.Unix(t, 0).UTC().Format("2006-01-02 15:04:05") }
	line := func(format string, args ...any) {
		fmt.Fprintln(w, strings.TrimRight(fmt.Sprintf(format, args...), " "))
	}
	line("%-26s %6s  %-19s  %-19s", "section", "count", "first (UTC)", "last (UTC)")
	for _, n := range names {
		s := secs[n]
		first, last := "", ""
		if s.hasTimes {
			first, last = fmtTime(s.lo), fmtTime(s.hi)
		}
		line("%-26s %6d  %-19s  %-19s", n, s.n, first, last)
	}

	t := ahTotals(kept)
	fmt.Fprintf(w, "\nAuction house (copper, then gold/silver/copper):\n")
	row := func(label string, c int64) {
		fmt.Fprintf(w, "  %-46s %12d  %s\n", label, c, money(c))
	}
	row(fmt.Sprintf("spent (%d buyer invoices)", t.Bought), t.Spent)
	row(fmt.Sprintf("received (%d seller invoices, value - cut)", t.Sold), t.Received)
	row("deposits paid (posting)", t.DepositsPaid)
	row("deposits returned (seller invoices)", t.DepositsReturned)
	row(fmt.Sprintf("deposits lost (%d failures)", t.Failures), t.DepositsLost)
	row("net (received - spent - deposits lost)", t.Net())
	if t.Unmatched > 0 {
		fmt.Fprintf(w, "  %d failed units had no earlier posting in the logs; their deposits are not counted.\n", t.Unmatched)
	}
	return nil
}
