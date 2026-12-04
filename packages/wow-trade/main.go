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
  carry    the commodity carry screen, both directions, with three tier tables
  recipes  recipes, pets and bags: buy one on 110, sell on 116
  gear     the gear model's picks, checked against the Auctionator scan
  status   the bank alt's portfolio by method, targets and deployable gold
  flags    wrong-house flags for everything the bank alt holds or has listed
  plan     spend the deployable gold on the methods' picks; write the plan
           record and the buy list

Run 'wow-trade <command> --help' for a command's flags.

Environment: WOWAH_ROOT, WOWGD_ROOT (local copies; default ~/wow-ah,
~/wow-gamedata), WOW_DIR (the WoW Forever directory), WOW_TRADE_PLANS (plan
records), WOW_TRADE_GEAR_DIR (the gear model's directory), DUCKDB,
JOURNALATOR, WOW_ADDONS, AWS (the commands to run).
`

// commandHelp is each command's --help text, above its flags.
var commandHelp = map[string]string{
	"sync": `Copies s3://wow-ah (without raw/) to ~/wow-ah and s3://wow-gamedata to
~/wow-gamedata with the wow-ah AWS profile, then prints each house's newest
snapshot.`,
	"fresh": `The freshness gate. Exits 1, naming what to refresh, when the bank alt's
holdings snapshot, Journalator, the collector or (with --buy) the
Auctionator scan is too old; exits 0 when all are fresh.`,
	"carry": `The commodity carry screen (the doc's "Arbitrage method"), 110 → 116 and
116 → 110: picks with buy limit, size, list price, net, deposit, p of
selling and evidence, and three tier tables (high risk, balanced,
conservative), each a complete plan for the budget. JSON unless --md.`,
	"recipes": `Recipes, pets and bags (the doc's "Recipes, pets and bags"): one copy
bought on 110, listed on 116 at the median of its cheapest-copy sales
there. JSON unless --md.`,
	"gear": `Runs the gear model on refreshed inputs (~/.cache/wow-trade/gear, or
WOW_TRADE_GEAR_DIR), then keeps picks netting 35s+ whose exact suffix the
latest Auctionator scan shows under the buy limit. JSON unless --md.`,
	"status": `The bank alt's portfolio by method: gold at cost by location, deposits
out, 7-day realised return per gold-day, finished listings and days,
graduation, target share and gap; unmanaged holdings; free gold, buffer
and deployable gold. JSON unless --md.`,
	"flags": `Wrong-house flags (move, stop, draining) for every item the bank alt holds
or has listed, with the deposits each loses per day. JSON unless --md.`,
	"plan": `Spends the deployable gold on the methods' picks, most underweight method
first, and writes the plan record ($WOW_TRADE_PLANS, default
~/.local/share/wow-trade/plans/<UTC>.json) and the buy list ("Plan: <Mon D>,
<h:mmam>" Pacific). Stops (exit 1) when the freshness gate fails. Before
writing, the buy check (fresh --buy) runs on each house the picks are
bought from: its Auctionator table must be from today and the file saved
within 30 minutes. A stale one stops a written plan (unless --no-scan); a
dry run only says so. --source limits the picks to one house. carry and
recipes take the source house's buy prices from the scan when it is newer
than the collector. JSON unless --md.`,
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
	if cmd != "sync" {
		desc := "check interval (`2h|8h|24h`): when the user next checks the auction house, which is the listing length"
		if cmd == "plan" {
			desc = "required, no default: the " + desc
		}
		interval = fs.String("interval", "8h", desc)
	}
	md := func() *bool { return fs.Bool("md", false, "markdown for the report instead of JSON") }
	switch cmd {
	case "sync":
		if help, err := parseFlags(fs, args, w); help || err != nil {
			return exitFor(err), err
		}
		return 0, runSync()
	case "fresh":
		buy := fs.Bool("buy", false, "a buy is about to happen: the Auctionator scan of each house bought from must be from today and saved within 30 minutes")
		source := fs.Int("source", 0, "`110|116`: with --buy, the house bought from (default: both)")
		asJSON := fs.Bool("json", false, "the checks as JSON")
		if help, err := parseFlags(fs, args, w); help || err != nil {
			return exitFor(err), err
		}
		h, err := parseInterval(*interval)
		if err != nil {
			return 2, err
		}
		var houses []int
		if *buy {
			if houses, err = sourceHouses(*source); err != nil {
				return 2, err
			}
		}
		in, err := gatherFresh(now, h, houses)
		if err != nil {
			return 2, err
		}
		cs := freshChecks(in)
		if *asJSON {
			enc := json.NewEncoder(w)
			enc.SetIndent("", "  ")
			if err := enc.Encode(map[string]any{"ok": freshOK(cs), "checks": cs}); err != nil {
				return 2, err
			}
		} else {
			writeFreshText(w, cs)
		}
		if !freshOK(cs) {
			return 1, nil
		}
		return 0, nil
	case "carry":
		budget := fs.Float64("budget", 0, "`GOLD` to plan the tier tables with (default: the bank alt's deployable gold, free gold less a buffer of 30% of the bankroll, when there is a holdings snapshot)")
		dir := fs.String("direction", "both", "`both|110-116|116-110` which way to carry")
		asMD := md()
		if help, err := parseFlags(fs, args, w); help || err != nil {
			return exitFor(err), err
		}
		h, err := parseInterval(*interval)
		if err != nil {
			return 2, err
		}
		r, err := runCarry(now, h, *dir, int64(math.Round(*budget*10000)))
		if err != nil {
			return 2, err
		}
		if *asMD {
			writeCarryMarkdown(w, r)
			return 0, nil
		}
		return 0, encodeJSON(w, r)
	case "recipes", "gear":
		asMD := md()
		var reuse *bool
		if cmd == "gear" {
			reuse = fs.Bool("reuse", false, "re-check the model's last output (after a new Auctionator scan) instead of running it again")
		}
		if help, err := parseFlags(fs, args, w); help || err != nil {
			return exitFor(err), err
		}
		h, err := parseInterval(*interval)
		if err != nil {
			return 2, err
		}
		var r *MethodReport
		if cmd == "recipes" {
			r, err = runRecipes(now, h)
		} else {
			r, err = runGear(now, GearOptions{IntervalH: h, Reuse: *reuse})
		}
		if err != nil {
			return 2, err
		}
		switch {
		case *asMD && cmd == "recipes":
			writeRecipesMarkdown(w, r)
		case *asMD:
			writeGearMarkdown(w, r)
		default:
			return 0, encodeJSON(w, r)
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
		if *asMD {
			writeFlagsMarkdown(w, r)
			return 0, nil
		}
		return 0, encodeJSON(w, r)
	case "plan":
		capGold := fs.Float64("cap", 0, "spend at most `GOLD` (with no holdings snapshot it stands in for the deployable gold)")
		dry := fs.Bool("dry-run", false, "write no plan record and no buy list")
		force := fs.Bool("force", false, "plan even when the freshness gate fails (never for the user's report)")
		noGear := fs.Bool("no-gear", false, "leave gear out (the model takes about a minute; its output is reused when under 1h old)")
		tier := fs.String("tier", "", "`conservative|balanced|high`: carry picks only from that carry table (the tier and safer ones); other methods are unaffected")
		source := fs.Int("source", 0, "`110|116`: only picks bought on that house (the auctioneer the user is going to)")
		noScan := fs.Bool("no-scan", false, "write the plan without a fresh Auctionator scan of the houses bought from, when the user asks to: buy prices from the collector")
		minNet := fs.Float64("min-net", 0.35, "`GOLD` each line must net if it all sells: per unit for gear and recipes, per stack for carries (the user's click-worth rule); 0 to measure what the rule costs")
		asMD := md()
		if help, err := parseFlags(fs, args, w); help || err != nil {
			return exitFor(err), err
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
		if _, ok := tierRank[*tier]; *tier != "" && !ok {
			return 2, fmt.Errorf("--tier must be conservative, balanced or high, not %q", *tier)
		}
		if *minNet < 0 {
			return 2, errors.New("--min-net must be 0 or more")
		}
		MinNetSale = int64(math.Round(*minNet * 10000))
		MinLineNet = MinNetSale
		if _, err := sourceHouses(*source); err != nil {
			return 2, err
		}
		r, code, err := runPlan(now, h, PlanOpts{Cap: int64(math.Round(*capGold * 10000)), Dry: *dry, Force: *force,
			NoGear: *noGear, Tier: *tier, Source: *source, NoScan: *noScan})
		if err != nil {
			return 2, err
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
	aws := envOr("AWS", "aws")
	for _, s := range []struct{ bucket, dest string }{
		{"s3://wow-ah", wowahRoot()},
		{"s3://wow-gamedata", wowgdRoot()},
	} {
		fmt.Fprintf(os.Stderr, "syncing %s to %s\n", s.bucket, s.dest)
		c := exec.Command(aws, "--endpoint-url", "https://rgw.home.garvey.sh", "s3", "sync", s.bucket, s.dest,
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

func runCarry(now time.Time, intervalH int, dir string, budget int64) (*CarryReport, error) {
	var routes [][2]int
	switch dir {
	case "both":
		routes = [][2]int{{HouseAlliance, HouseBlackwater}, {HouseBlackwater, HouseAlliance}}
	case "110-116":
		routes = [][2]int{{HouseAlliance, HouseBlackwater}}
	case "116-110":
		routes = [][2]int{{HouseBlackwater, HouseAlliance}}
	default:
		return nil, fmt.Errorf("--direction must be both, 110-116 or 116-110")
	}
	hours := listingHours(now, intervalH)
	r := &CarryReport{Generated: now.UTC(), IntervalH: intervalH, WindowHours: hours, Budget: budget,
		Picks: []*Pick{}, Dropped: []Dropped{}}

	holdings, hnote, err := readHoldings()
	if err != nil {
		return nil, err
	}
	if hnote != "" {
		r.Notes = append(r.Notes, hnote+"; listed units come from Journalator only")
	}
	held := heldStock(holdings) // (item, house) → units listed there or held unlisted
	var bankGold int64 = -1
	for _, h := range holdings {
		if h.Location == "gold" && sameCharacter(h.Character, BankAlt) && h.Gold != nil {
			bankGold = *h.Gold
		}
	}
	switch {
	case budget > 0:
		r.BudgetNote = "given"
	case budget < 0:
		r.Budget, r.BudgetNote = 0, "sized by wow-trade plan"
	case bankGold >= 0:
		// The same deployable gold as `wow-trade status` and plan: free gold
		// less a buffer of CashBuffer of the whole bankroll.
		bankroll := bankGold
		if p, _, _, _, err := gatherPortfolio(now, intervalH, nil); err == nil {
			bankroll = p.Bankroll
		} else {
			r.Notes = append(r.Notes, "bankroll unknown ("+err.Error()+"): buffer taken on the gold alone")
		}
		buf, d := deployable(bankGold, bankroll)
		r.Budget = *d
		r.BudgetNote = fmt.Sprintf("%s's %s less the %s buffer (%.0f%% of the %s bankroll)",
			BankAlt, money(bankGold), money(buf), CashBuffer*100, money(bankroll))
	default:
		r.BudgetNote = "no holdings snapshot and no --budget"
	}

	entries, err := readJournal(now.Add(-Lookback))
	if err != nil {
		r.Notes = append(r.Notes, "no Journalator data ("+err.Error()+"); own sell-through and listed units unknown")
	}

	for _, rt := range routes {
		src, dst := rt[0], rt[1]
		var rows []CarryRow
		err := runSQL("carry.sql", map[string]any{
			"wowah_root": wowahRoot(), "wowgd_root": wowgdRoot(),
			"src": src, "dst": dst, "cut": cut(dst), "min_net": MinNetUnit,
			"lookback": now.Add(-Lookback), "settle_h": int(SettleWindow.Hours()), "hours": hours,
		}, &rows)
		if err != nil {
			return nil, err
		}
		d := Direction{Src: src, Dst: dst, Candidates: len(rows)}
		if len(rows) > 0 {
			d.SrcSnapshot, d.DstSnapshot, d.DataFrom = rows[0].SrcSnapshot, rows[0].DstSnapshot, rows[0].DstFirst
		}
		names := map[string]int{}
		for _, row := range rows {
			names[strings.ToLower(row.Name)] = row.ItemID
		}
		own := ownHistory(entries, names, now)
		if len(rows) > 0 {
			ids := make([]int, len(rows))
			for i, row := range rows {
				ids[i] = row.ItemID
			}
			snap, _ := time.Parse(time.RFC3339, d.SrcSnapshot)
			scan, note := sourceScan(src, ids, snap, now)
			r.Notes = append(r.Notes, note)
			if scan != nil {
				for i := range rows {
					if sp, ok := scan.price(strconv.Itoa(rows[i].ItemID)); ok {
						rows[i].Scan = &RowScan{Min: *sp.LastMin, Available: sp.Available}
					} else {
						rows[i].Scan = &RowScan{Missing: true}
					}
				}
			}
		}
		for _, row := range rows {
			settle := now.Add(-SettleWindow)
			if t, err := time.Parse(time.RFC3339, row.DstSnapshot); err == nil {
				settle = t.Add(-SettleWindow)
			}
			p := CarryParams{Src: src, Dst: dst, IntervalH: intervalH, SettleStart: settle, Hours: hours}
			pick, drop := evalCarry(row, p, own[strconv.Itoa(row.ItemID)], held[[2]int{row.ItemID, dst}])
			if pick != nil {
				r.Picks = append(r.Picks, pick)
				d.Picks++
			} else {
				r.Dropped = append(r.Dropped, *drop)
			}
		}
		r.Directions = append(r.Directions, d)
	}
	sort.SliceStable(r.Picks, func(i, j int) bool { return r.Picks[i].TotalNet > r.Picks[j].TotalNet })
	sort.SliceStable(r.Dropped, func(i, j int) bool { return r.Dropped[i].WindowBuys > r.Dropped[j].WindowBuys })
	for _, t := range []string{"high", "balanced", "conservative"} {
		r.Tiers = append(r.Tiers, planTier(r.Picks, t, r.Budget))
	}
	if len(r.Directions) == 0 {
		return nil, errors.New("no directions")
	}
	return r, nil
}

func encodeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// sourceHouses is the houses a --source flag names: 0 for both.
func sourceHouses(source int) ([]int, error) {
	switch source {
	case 0:
		return []int{HouseAlliance, HouseBlackwater}, nil
	case HouseAlliance, HouseBlackwater:
		return []int{source}, nil
	}
	return nil, fmt.Errorf("--source must be %d or %d, not %d", HouseAlliance, HouseBlackwater, source)
}
