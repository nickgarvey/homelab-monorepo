package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"time"
)

const auctionatorUsage = `usage: journalator auctionator <command> [flags] [path]

Reads Auctionator.lua, the Auctionator addon's SavedVariables: its price
database (the minimum price, per day, of every item its scans saw). WoW
writes the file only on /reload or logout, so a scan shows up here after one
of those.

Commands:
  scan-info         when the file was saved, and per realm the item count
                    and the newest scan day
  prices            per item and realm: the last minimum price, and the
                    chosen day's units available and low and high minimum
  history ITEM      per day: units available and low and high minimum, for
                    one item id (every key of that item) or one full key

Flags:
  --realm NAME      only this realm, such as "PvP Alliance", or "PvP
                    Neutral" with our AuctionatorNeutralHouse addon (any case)
  --items LIST      prices: only these items, comma-separated item ids
                    (every key of the item) or full keys such as
                    "gr:15520:28"
  --day DAY         prices: latest (default: each item's newest day), today,
                    a scan day number or a date (2026-11-29)

Item keys are the id ("10560"), "gr:<id>:<n>" for gear with a random suffix
(n indexes Auctionator's suffix list; the output gives the suffix name, and
realms saved before Auctionator 358 have "gr:<id>:<suffix name>"),
"g:<id>:<item level>" and "p:<species>" for battle pets. Scan day N
is the date 2020-01-01 + N days in the game client's time zone. Prices are
copper per unit; low and high are the lowest and highest of the minimum
prices that day's scans saw, not the range of all listings.

path is found as for the Journalator commands.
`

type aucOptions struct {
	path  string
	item  string
	realm string
	items itemFilter
	day   daySpec
}

func runAuctionator(args []string, w io.Writer, now time.Time) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(w, auctionatorUsage)
		return nil
	}
	cmd, args := args[0], args[1:]
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	realm := fs.String("realm", "", "")
	items := fs.String("items", "", "")
	day := fs.String("day", "", "")
	rest, err := parseInterspersed(fs, args)
	if err != nil {
		return fmt.Errorf("%v\n\n%s", err, auctionatorUsage)
	}
	opts := aucOptions{realm: *realm, items: parseItemFilter(*items)}
	if opts.day, err = parseDaySpec(*day, now); err != nil {
		return err
	}
	if cmd == "history" {
		if len(rest) == 0 {
			return fmt.Errorf("history needs an item id or key\n\n%s", auctionatorUsage)
		}
		opts.item, rest = rest[0], rest[1:]
	}
	if len(rest) > 1 {
		return fmt.Errorf("one path at most, got %q", rest)
	}
	if len(rest) == 1 {
		opts.path = rest[0]
	}
	switch cmd {
	case "scan-info", "prices", "history":
	default:
		return fmt.Errorf("unknown auctionator command %q\n\n%s", cmd, auctionatorUsage)
	}
	path, err := resolvePath(opts.path, "Auctionator.lua")
	if err != nil {
		return err
	}
	f, err := LoadAuctionator(path)
	if err != nil {
		return err
	}
	switch cmd {
	case "scan-info":
		return aucScanInfo(w, f, opts, now)
	case "prices":
		return aucPrices(w, f, opts)
	default:
		return aucHistory(w, f, opts)
	}
}

// parseInterspersed parses flags before and after the positional arguments
// and returns the positional ones.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var rest []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return rest, nil
		}
		rest = append(rest, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func writeJSONLine(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	w.Write(b)
	_, err = io.WriteString(w, "\n")
	return err
}

func ago(d time.Duration) string {
	switch {
	case d < 0:
		return "in the future"
	case d < time.Minute:
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh %02dm ago", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}

func aucScanInfo(w io.Writer, f *AuctionatorFile, opts aucOptions, now time.Time) error {
	realms, err := f.realms(opts.realm)
	if err != nil {
		return err
	}
	today := scanDay(now)
	fmt.Fprintf(w, "%s\n", f.Path)
	fmt.Fprintf(w, "saved      %s (%s)\n", f.ModTime.Format("2006-01-02 15:04:05 MST"), ago(now.Sub(f.ModTime)))
	fmt.Fprintf(w, "today      scan day %d (%s)\n", today, scanDate(today))
	fmt.Fprintf(w, "db version %d\n\n", f.DBVersion)
	fmt.Fprintf(w, "%-24s %7s  %-20s %s\n", "realm", "items", "newest day", "items seen that day")
	for _, r := range realms {
		last, ok := r.LastDay()
		newest, seen := "none", 0
		if ok {
			newest = fmt.Sprintf("%d (%s)", last, scanDate(last))
			for _, it := range r.Items {
				if _, ok := it.High[last]; ok {
					seen++
				}
			}
		}
		fmt.Fprintf(w, "%-24s %7d  %-20s %d\n", r.Name, len(r.Items), newest, seen)
	}
	return nil
}

func aucPrices(w io.Writer, f *AuctionatorFile, opts aucOptions) error {
	realms, err := f.realms(opts.realm)
	if err != nil {
		return err
	}
	for _, r := range realms {
		for _, it := range r.Items {
			if !opts.items.match(it.ItemKey) {
				continue
			}
			last, ok := it.LastDay()
			if !ok {
				continue
			}
			day := opts.day.day
			if opts.day.latest {
				day = last
			} else if _, ok := it.High[day]; !ok {
				continue
			}
			out := priceJSON{
				keyJSON:      newKeyJSON(r.Name, it.ItemKey),
				LastSeenDay:  last,
				LastSeenDate: scanDate(last),
				dayJSON:      newDayJSON(it, day),
			}
			if it.HasMin {
				m := it.Min
				out.LastMin, out.LastMinText = &m, money(m)
			}
			if err := writeJSONLine(w, out); err != nil {
				return err
			}
		}
	}
	return nil
}

func aucHistory(w io.Writer, f *AuctionatorFile, opts aucOptions) error {
	realms, err := f.realms(opts.realm)
	if err != nil {
		return err
	}
	match := parseItemFilter(opts.item)
	found := false
	for _, r := range realms {
		for _, it := range r.Items {
			if !match.match(it.ItemKey) {
				continue
			}
			found = true
			for _, day := range it.Days() {
				out := struct {
					keyJSON
					dayJSON
				}{newKeyJSON(r.Name, it.ItemKey), newDayJSON(it, day)}
				if err := writeJSONLine(w, out); err != nil {
					return err
				}
			}
		}
	}
	if !found {
		return fmt.Errorf("no item %q in the price database", opts.item)
	}
	return nil
}
