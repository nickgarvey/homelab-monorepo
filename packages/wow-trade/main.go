// wow-trade: the routine work of the WoW Forever trading system (ait epic
// nix-g01HJ), so the wow-trading skill calls commands instead of writing SQL.
// It shells out to duckdb (embedded SQL), journalator and wow-addons.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"
)

const usage = `usage: wow-trade <command> [flags]

Commands:
  sync     copy the collector's data and forever-db to ~/wow-ah, ~/wow-gamedata
  fresh    the freshness gate: exits 1, saying what to refresh
  status   the bank alt's portfolio by method, targets and deployable gold
  flags    wrong-house flags for everything the bank alt holds or has listed
  plan     spend the deployable gold on the methods' picks (carry, gear,
           highend, recipes; bought on 110, some gear on 116) and show each screen's evidence and
           drops; write the plan record and the buy list
  advice   what to do with each item the bank alt holds or has listed (list
           on a house at a price, or stop), for the addon's bag rings,
           tooltips and post check; plan and flags refresh it too
  values   the bargain table: per gear key, the most worth paying, for the
           addon's shopping list of bargains after each scan
  books    the bank alt's books as a Beancount ledger, for the wow-books
           service's financial statements (--upload puts it in its bucket)
  autoplan write the plan after a new scan of 110 by the bank alt (talos runs
           it at every game save)
  pricing  how the Selling tab's post-time prices do: suggested against
           posted, the model's p against what sold, and the cost floor

Run 'wow-trade <command> --help' for a command's flags.

Environment: WOWAH_ROOT, WOWGD_ROOT (local copies; default ~/wow-ah,
~/wow-gamedata), WOW_TRADE_PLANS (plan records), WOW_TRADE_GEAR_DIR (the
gear model's directory).
`

// commandHelp is each command's --help text, above its flags.
var commandHelp = map[string]string{
	"autoplan": `Writes the plan at 110 (plan --interval <the newest plan record's>
--at 110) when the bank alt has scanned the Alliance auction house (wow-addons
scans) since the last scan it handled, and that scan is under 30 minutes old;
otherwise says why not and does nothing. A failed freshness gate writes
nothing, sends a desktop notification naming what to refresh, and leaves the
scan to the next save. A written plan's markdown report is saved beside its
record (<UTC>.md). On talos a watcher runs it at every game save
(modules/desktop/wow/auto-plan.nix), so the plan is written while the user
buys the scan's bargains.`,
	"books": `Writes the bank alt's books as a Beancount ledger (default
~/.local/share/wow-trade/books.beancount) and prints its path; --upload
also puts it in s3://wow-books/books.beancount, where the wow-books service
(https://wow-books.home.garvey.sh) reads it for the income statement,
balance sheet and cash flow statement. Built from journalator ledger
--events, over the newest game save, plans and estimates in the bucket: each item a commodity held in lots at cost (first in, first out);
items that came in at no cost are owner contributions at that day's floor;
gold and items mailed to the owner's other characters are owner draws. The
opening gold is pinned; gold in the holdings snapshot that the logs don't
explain is booked as Income:Unreconciled on the day it appeared
(book-gaps.json; only --upload updates it). The collector's daily floors
are the ledger's prices.`,
	"pricing": `How the Selling tab's post-time prices do. The addon logs each auction
posted with a post-time price (wow-addons post-log: the price suggested,
the best without the cost floor, the price posted, and the model's p and
expected profit at each); each is matched to its Journalator post and that
post's outcome (sold, expired, cancelled or still open). Shows posts at the
suggestion against posts at another price (sold share, realised gold per
resolved post), the model's p against the share that sold, and how often
the cost floor changed the price. The log is saved at /reload or logout.
JSON unless --md.`,
	"sync": `Copies s3://wow-ah (without raw/) to ~/wow-ah and s3://wow-gamedata to
~/wow-gamedata with the wow-ah AWS profile, then prints each house's newest
snapshot.`,
	"fresh": `The freshness gate. Exits 1, naming what to refresh, when the bank alt's
holdings snapshot, Journalator, the collector or (with --buy) the
Auctionator scan of 110 is too old; exits 0 when all are fresh.`,
	"status": `The bank alt's portfolio by method: gold at cost by location, deposits
out, 7-day realised return per gold-day, finished listings and days,
graduation, target share and gap; unmanaged holdings; free gold, buffer
and deployable gold. JSON unless --md.`,
	"flags": `Wrong-house flags (move, stop, draining) for every item the bank alt holds
or has listed, with the deposits each loses per day. JSON unless --md.`,
	"advice": `What to do with each item the bank alt holds or has listed, one line per
item key (each suffix its own): stop listing it (a stop flag, or a post that
expects under 30s), hold it for a later check (only with --posts N: past N
posts, the held items with the best value per post going first), or list
it on a house at a price (a
move flag, else the newest plan record within 7 days that bought it unless
the item was since moved from the plan's house, else where it is listed).
Commodities list at the floor. Auctions follow the step-down: after k
expiries at a house the price is the key's expected sale price there (the
median of its recent sales, at most the gear model's value) less 10% per
expiry, at most 30%; the run's earlier prices play no part. --write loads it into the
AuctionatorNeutralHouse_Advice addon (wow-addons advice); plan and flags
write it too. The interval defaults to the newest plan record's. JSON unless
--md.`,
	"values": `The bargain table: for every gear key with enough real sales, at each
house the user may scan, the most worth paying for a copy (the cap: at most
half its list price, what similar gear sells for, and within the gear rules'
buy limit at the interval and the item cap), where it sells and at what
price. AuctionatorNeutralHouse compares every Auctionator scan with it and
makes a "Bargains: <Mon D>, <HH:MM>" shopping list of the copies under
their cap, best expected profit / sqrt(price) first. The gear model's
values.csv is reused while under 6h old (--refresh runs it). --write loads
the table into the AuctionatorNeutralHouse_Values addon (wow-addons
values); plan and flags write it too when the model's output can be
reused. JSON unless --md.`,
	"plan": `Spends the deployable gold on the methods' picks, most underweight method
first (what the methods leave undeployed overflows into the graduated ones,
past their targets), and writes the plan record ($WOW_TRADE_PLANS, default
~/.local/share/wow-trade/plans/<UTC>.json) and the buy list ("Plan: <Mon D>,
<HH:MM>" Pacific). Picks are bought on 110 (gear on the 116→110 route at Booty Bay): commodity carries (the
doc's "Arbitrage method"), recipes, pets and bags,
gear (the gear model's picks) and high-end gear (its epics and rares of level 45+). Besides the picks it shows each
screen's evidence and what its rules dropped. A plan covers the house the
user is at (--at, by default the bank alt's last auctioneer visit): at
Booty Bay (116) it buys only the 116→110 gear, the "(Booty Bay)" list, and
refreshes the advice; at 110 everything, the "(Booty Bay)" list included. Stops (exit 1) when the
freshness gate fails. It needs no Auctionator scan: buy prices are the
collector's, or a scan's when it is newer (carry, recipes) or saved within
30 minutes (gear), and the plan bar buys only at or under each line's limit. Carries are sized to a selling horizon
(--horizon, default 24h) and relisted every interval within it, so a short
interval means more listings, not smaller buys. Lines whose post isn't worth
listing are dropped, then the best by value per post are kept while their
bag slots fit the bank alt's bags, read from the holdings every run, less 4
slots and less what stays in them (unlisted items in bags and mail). With
--posts N they must instead fit the posts the relists leave of N. JSON unless --md.`,
}

func main() {
	code, err := run(os.Args[1:], os.Stdout, time.Now())
	if err != nil {
		fmt.Fprintln(os.Stderr, "wow-trade:", err)
		os.Exit(2)
	}
	os.Exit(code)
}

// parseFlags parses a command's flags. With -h or --help it prints the
// command's help to w and reports help = true.
func parseFlags(fs *flag.FlagSet, args []string, w io.Writer) (help bool, err error) {
	fs.SetOutput(io.Discard)
	err = fs.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		writeCommandHelp(w, fs)
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("%s: %v (see wow-trade %s --help)", fs.Name(), err, fs.Name())
	}
	if fs.NArg() > 0 {
		return false, fmt.Errorf("%s: unexpected argument %q (see wow-trade %s --help)", fs.Name(), fs.Arg(0), fs.Name())
	}
	return false, nil
}

func writeCommandHelp(w io.Writer, fs *flag.FlagSet) {
	fmt.Fprintf(w, "usage: wow-trade %s [flags]\n\n%s\n", fs.Name(), commandHelp[fs.Name()])
	n := 0
	fs.VisitAll(func(*flag.Flag) { n++ })
	if n == 0 {
		fmt.Fprintln(w, "\nNo flags.")
		return
	}
	fmt.Fprintln(w, "\nFlags:")
	fs.VisitAll(func(f *flag.Flag) {
		arg, desc := flag.UnquoteUsage(f)
		head := "--" + f.Name
		if arg != "" {
			head += " " + arg
		}
		if f.DefValue != "" && f.DefValue != "false" && f.DefValue != "0" && !(fs.Name() == "plan" && f.Name == "interval") {
			desc += fmt.Sprintf(" (default %s)", f.DefValue)
		}
		fmt.Fprintf(w, "  %-22s %s\n", head, desc)
	})
}

func run(args []string, w io.Writer, now time.Time) (int, error) {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(w, usage)
		return 0, nil
	}
	cmd, args := args[0], args[1:]
	if _, ok := commandHelp[cmd]; !ok {
		return 2, fmt.Errorf("unknown command %q (see --help)", cmd)
	}
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	var interval *string
	if cmd != "sync" && cmd != "books" && cmd != "pricing" && cmd != "autoplan" {
		desc := "check interval (`2h|8h|24h`): when the user next checks the auction house, which is the listing length"
		if cmd == "advice" {
			desc += "; default: the newest plan record's, else 8h"
		}
		if cmd == "plan" {
			desc = "required, no default: the " + desc
		}
		interval = fs.String("interval", "8h", desc)
	}
	md := func() *bool { return fs.Bool("md", false, "markdown for the report instead of JSON") }
	switch cmd {
	case "books":
		out := fs.String("out", defaultBooksPath(), "where to write the ledger")
		upload := fs.Bool("upload", false, "also put it in the RGW bucket "+booksBucket+" (AWS profile "+booksProfile+"), where the wow-books service reads it")
		if help, err := parseFlags(fs, args, w); help || err != nil {
			return exitFor(err), err
		}
		if err := runBooks(now, *out, *upload); err != nil {
			return 2, err
		}
		fmt.Fprintln(w, *out)
		return 0, nil
	case "autoplan":
		if help, err := parseFlags(fs, args, w); help || err != nil {
			return exitFor(err), err
		}
		return runAutoPlan(now, w)
	case "pricing":
		since := fs.Duration("since", 30*24*time.Hour, "posts logged in the last `DURATION` (the log keeps 60 days)")
		asMD := md()
		if help, err := parseFlags(fs, args, w); help || err != nil {
			return exitFor(err), err
		}
		r, err := runPricing(now, *since)
		if err != nil {
			return 2, err
		}
		if *asMD {
			writePricingMarkdown(w, r)
			return 0, nil
		}
		return 0, encodeJSON(w, r)
	case "sync":
		if help, err := parseFlags(fs, args, w); help || err != nil {
			return exitFor(err), err
		}
		return 0, runSync()
	case "fresh":
		buy := fs.Bool("buy", false, "a buy is about to happen: the Auctionator scan of 110 must be from today and saved within 30 minutes")
		if help, err := parseFlags(fs, args, w); help || err != nil {
			return exitFor(err), err
		}
		h, err := parseInterval(*interval)
		if err != nil {
			return 2, err
		}
		in, err := gatherFresh(now, h, *buy)
		if err != nil {
			return 2, err
		}
		cs := freshChecks(in)
		writeFreshText(w, cs)
		if !freshOK(cs) {
			return 1, nil
		}
		return 0, nil
	case "status", "flags":
		asMD := md()
		if help, err := parseFlags(fs, args, w); help || err != nil {
			return exitFor(err), err
		}
		h, err := parseInterval(*interval)
		if err != nil {
			return 2, err
		}
		if cmd == "status" {
			p, _, _, _, err := gatherPortfolio(now, h, nil)
			if err != nil {
				return 2, err
			}
			if *asMD {
				writeStatusMarkdown(w, p)
				return 0, nil
			}
			return 0, encodeJSON(w, p)
		}
		r, err := runFlags(now, h)
		if err != nil {
			return 2, err
		}
		refreshAdvice(now, h, os.Stderr)
		refreshValues(now, h, os.Stderr)
		if *asMD {
			writeFlagsMarkdown(w, r)
			return 0, nil
		}
		return 0, encodeJSON(w, r)
	case "advice":
		write := fs.Bool("write", false, "load the advice into the game (the AuctionatorNeutralHouse_Advice addon; /reload to see it)")
		posts := fs.Int("posts", PostBudget, "cap this check at `N` posts (about 2s each): held items are listed by value per post up to it and the rest held for a later check, and the plan's buys get what the relists leave; 0 (the default): no post cap, the plan's buys fit the bags less 4 slots")
		asMD := md()
		if help, err := parseFlags(fs, args, w); help || err != nil {
			return exitFor(err), err
		}
		h := 0
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "interval" {
				h = -1
			}
		})
		if h == -1 {
			var err error
			if h, err = parseInterval(*interval); err != nil {
				return 2, err
			}
		}
		if *posts < 0 {
			return 2, errors.New("--posts must be 0 or more")
		}
		PostBudget = *posts
		r, err := runAdvice(now, h)
		if err != nil {
			return 2, err
		}
		if *write {
			if err := writeAdvice(r); err != nil {
				return 2, err
			}
		}
		if *asMD {
			writeCancelMarkdown(w, r.Cancels)
			writeAdviceMarkdown(w, r)
			return 0, nil
		}
		return 0, encodeJSON(w, r)
	case "values":
		write := fs.Bool("write", false, "load the table into the game (the AuctionatorNeutralHouse_Values addon; /reload to use it)")
		refresh := fs.Bool("refresh", false, "run the gear model even when its output is under 6h old (about a minute)")
		asMD := md()
		if help, err := parseFlags(fs, args, w); help || err != nil {
			return exitFor(err), err
		}
		h, err := parseInterval(*interval)
		if err != nil {
			return 2, err
		}
		r, err := runValues(now, h, *refresh)
		if err != nil {
			return 2, err
		}
		if *write {
			if err := writeValues(r); err != nil {
				return 2, err
			}
		}
		if *asMD {
			writeValuesMarkdown(w, r)
			return 0, nil
		}
		return 0, encodeJSON(w, r)
	case "plan":
		capGold := fs.Float64("cap", 0, "spend at most `GOLD` (with no holdings snapshot it stands in for the deployable gold)")
		dry := fs.Bool("dry-run", false, "write no plan record and no buy list")
		force := fs.Bool("force", false, "plan even when the freshness gate fails (never for the user's report)")
		noGear := fs.Bool("no-gear", false, "leave gear out (the model takes 1-3 minutes; its output is reused when under 90 minutes old, and talos reruns it hourly)")
		minNet := fs.Float64("min-net", 0.35, "`GOLD` each line must net if it all sells: per unit for gear and recipes, per stack for carries (the user's click-worth rule); 0 to measure what the rule costs")
		maxGear := fs.Int("max-gear", 0, "buy at most `N` gear lines, the best by expected profit per gold (0: no cap); for when many gear copies are already listed")
		horizon := fs.String("horizon", "24h", "carry selling horizon (`HOURS`h, at least the interval): carries are sized to DemandShare (config.go) of 116's real buys over it and scored over every listing in it, since unsold units are relisted each interval")
		posts := fs.Int("posts", PostBudget, "cap this check at `N` posts (about 2s each): held items are listed by value per post up to it and the rest held for a later check, and the plan's buys get what the relists leave; 0 (the default): no post cap, the plan's buys fit the bags less 4 slots")
		at := fs.String("at", "auto", "the house the user is at (`auto|110|116`; auto: the bank alt's last auctioneer visit): at 116 the plan buys only the gear bought there for 110 (the \"(Booty Bay)\" list), at 110 everything")
		gearFresh := fs.Bool("gear-fresh", false, "run the gear model now, training its networks from random weights instead of fine-tuning the last run's (it does so by itself after a code change, a market shift, or a week)")
		asMD := md()
		if help, err := parseFlags(fs, args, w); help || err != nil {
			return exitFor(err), err
		}
		GearFresh = *gearFresh
		if GearFresh && *noGear {
			return 2, errors.New("--gear-fresh and --no-gear: pick one")
		}
		set := false
		fs.Visit(func(f *flag.Flag) { set = set || f.Name == "interval" })
		if !set {
			return 2, errors.New("plan needs --interval 2h|8h|24h (the check interval the user confirmed)")
		}
		h, err := parseInterval(*interval)
		if err != nil {
			return 2, err
		}
		if *minNet < 0 {
			return 2, errors.New("--min-net must be 0 or more")
		}
		MinNetSale = int64(math.Round(*minNet * 10000))
		MinLineNet = MinNetSale
		if *maxGear < 0 {
			return 2, errors.New("--max-gear must be 0 or more")
		}
		MaxGearPicks = *maxGear
		hz, err := strconv.Atoi(strings.TrimSuffix(*horizon, "h"))
		if err != nil || hz < h || hz > 7*24 {
			return 2, fmt.Errorf("--horizon must be hours from the interval (%dh) to 168h, not %q", h, *horizon)
		}
		HorizonH = hz
		if *posts < 0 {
			return 2, errors.New("--posts must be 0 or more")
		}
		PostBudget = *posts
		atHouse := 0
		switch *at {
		case "auto":
		case "110":
			atHouse = HouseAlliance
		case "116":
			atHouse = HouseBlackwater
		default:
			return 2, fmt.Errorf("--at must be auto, 110 or 116, not %q", *at)
		}
		r, code, err := runPlan(now, h, PlanOpts{Cap: int64(math.Round(*capGold * 10000)), Dry: *dry, Force: *force,
			NoGear: *noGear, At: atHouse})
		if err != nil {
			return 2, err
		}
		if r.Record != "" {
			refreshAdvice(now, h, os.Stderr)
			refreshValues(now, h, os.Stderr)
		}
		if *asMD {
			writePlanMarkdown(w, r)
		} else if err := encodeJSON(w, r); err != nil {
			return 2, err
		}
		return code, nil
	}
	return 2, fmt.Errorf("unknown command %q (see --help)", cmd)
}

// exitFor is the exit code after parseFlags: 0 for --help, 2 for a bad flag.
func exitFor(err error) int {
	if err != nil {
		return 2
	}
	return 0
}

func parseInterval(s string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSuffix(s, "h"))
	if err != nil || (n != 2 && n != 8 && n != 24) {
		return 0, fmt.Errorf("--interval must be 2h, 8h or 24h, not %q", s)
	}
	return n, nil
}

func runSync() error {
	for _, s := range []struct{ bucket, dest string }{
		{"s3://wow-ah", wowahRoot()},
		{"s3://wow-gamedata", wowgdRoot()},
	} {
		fmt.Fprintf(os.Stderr, "syncing %s to %s\n", s.bucket, s.dest)
		c := exec.Command("aws", "--endpoint-url", rgwEndpoint, "s3", "sync", s.bucket, s.dest,
			"--exclude", "raw/*", "--only-show-errors")
		c.Env = append(os.Environ(), "AWS_PROFILE=wow-ah", "AWS_DEFAULT_REGION=default",
			"AWS_REQUEST_CHECKSUM_CALCULATION=when_required")
		c.Stdout, c.Stderr = os.Stderr, os.Stderr
		if err := c.Run(); err != nil {
			return fmt.Errorf("aws s3 sync %s: %v", s.bucket, err)
		}
	}
	for _, h := range []int{HouseAlliance, HouseBlackwater} {
		t := newestSnapshot(wowahRoot(), h)
		fmt.Fprintf(os.Stderr, "house %d: newest snapshot %s (%s old)\n", h, t.UTC().Format(time.RFC3339), dur(time.Since(t)))
	}
	return nil
}

// runCarry is the commodity carry screen, 110 → 116: every candidate of
// carry.sql either a pick or dropped with the rule that dropped it. Plan
// sizes the picks.
func runCarry(now time.Time, intervalH int) (*MethodReport, error) {
	src, dst := HouseAlliance, HouseBlackwater
	hours := listingHours(now, intervalH)
	r := &MethodReport{Method: "carry", Generated: now.UTC(), IntervalH: intervalH,
		Picks: []*Pick{}, Details: map[string]any{}, Dropped: []Dropped{}}

	holdings, hnote, err := readHoldings()
	if err != nil {
		return nil, err
	}
	if hnote != "" {
		r.Notes = append(r.Notes, hnote+"; listed units come from Journalator only")
	}
	held := heldStock(holdings) // (item, house) → units listed there or held unlisted
	carried := carriedStock(holdings)

	entries, err := readOwnJournal(now.Add(-Lookback))
	if err != nil {
		r.Notes = append(r.Notes, "no Journalator data ("+err.Error()+"); own sell-through and listed units unknown")
	}
	fits, ferr := marketFits(entries, now)
	r.Notes = append(r.Notes, fitNotes(fits, ferr, dst)...)

	var rows []CarryRow
	err = runSQL("carry.sql", map[string]any{
		"wowah_root": wowahRoot(), "wowgd_root": wowgdRoot(),
		"src": src, "dst": dst, "cut": cut(dst), "min_net": MinNetUnit,
		"lookback": now.Add(-Lookback), "settle_h": int(SettleWindow.Hours()), "hours": hours,
	}, &rows)
	if err != nil {
		return nil, err
	}
	r.Candidates = len(rows)
	if len(rows) > 0 {
		r.SrcSnapshot, r.DstSnapshot, r.DataFrom = rows[0].SrcSnapshot, rows[0].DstSnapshot, rows[0].DstFirst
	}
	names := map[string]int{}
	for _, row := range rows {
		names[strings.ToLower(row.Name)] = row.ItemID
	}
	own := ownHistory(entries, names, now, now.Add(-Lookback))
	if len(rows) > 0 {
		ids := make([]int, len(rows))
		for i, row := range rows {
			ids[i] = row.ItemID
		}
		snap, _ := time.Parse(time.RFC3339, r.SrcSnapshot)
		scan, note := sourceScan(ids, snap, now)
		r.Notes = append(r.Notes, note)
		if scan != nil {
			r.Scan = scan.Info
			for i := range rows {
				if sp, ok := scan.price(strconv.Itoa(rows[i].ItemID)); ok {
					rows[i].Scan = &RowScan{Min: *sp.LastMin, Available: sp.Available}
				} else {
					rows[i].Scan = &RowScan{Missing: true}
				}
			}
		}
	}
	last := readLastCarries(r, rows, dst, now)
	for _, row := range rows {
		row.Last = last[row.ItemID]
		row.Carried = carried[row.ItemID]
		settle := now.Add(-SettleWindow)
		if t, err := time.Parse(time.RFC3339, row.DstSnapshot); err == nil {
			settle = t.Add(-SettleWindow)
		}
		p := CarryParams{Src: src, Dst: dst, IntervalH: intervalH, HorizonH: HorizonH, SettleStart: settle, Hours: hours, Fits: fits}
		pick, drop := evalCarry(row, p, own[strconv.Itoa(row.ItemID)], held[[2]int{row.ItemID, dst}])
		if pick != nil {
			r.Picks = append(r.Picks, pick)
		} else {
			r.Dropped = append(r.Dropped, *drop)
		}
	}
	sort.SliceStable(r.Picks, func(i, j int) bool { return r.Picks[i].TotalNet > r.Picks[j].TotalNet })
	sort.SliceStable(r.Dropped, func(i, j int) bool { return r.Dropped[i].WindowBuys > r.Dropped[j].WindowBuys })
	return r, nil
}

func encodeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
