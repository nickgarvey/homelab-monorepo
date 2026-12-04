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
  sync    copy s3://wow-ah (without raw/) to ~/wow-ah and s3://wow-gamedata
          to ~/wow-gamedata (profile wow-ah)
  fresh   the freshness gate: exits 1, saying what to refresh, when the
          holdings snapshot, Journalator, the collector or (with --buy) the
          Auctionator scan is too old
            --interval 2h|8h|24h  the check interval (default 8h)
            --buy                 a buy is about to happen: the scan must be fresh
            --json                checks as JSON
  carry   the commodity carry screen, both directions (110→116, 116→110)
            --interval 2h|8h|24h  listing length = check interval (default 8h)
            --budget GOLD         gold to plan with (default: the bank alt's
                                  deployable gold: free gold less a buffer of
                                  10% of the bankroll, if holdings exist)
            --direction both|110-116|116-110
            --md                  markdown tables instead of JSON
  recipes recipes, pets and bags: buy one on 110, sell on 116 (the doc's rule)
            --interval 2h|8h|24h  --md
  gear    runs the gear model on refreshed inputs (~/.cache/wow-trade/gear,
          or WOW_TRADE_GEAR_DIR), checks picks against the Auctionator scan
            --interval 2h|8h|24h  --md
            --reuse               re-check the last model output (after a scan)
  status  the bank alt's portfolio by method: gold at cost by location,
          deposits out, 7-day realised return per gold-day, graduation,
          target share, gap; unmanaged holdings; free gold, buffer,
          deployable
            --interval 2h|8h|24h  for the freshness verdict (default 8h)
            --md                  markdown instead of JSON
  flags   wrong-house flags (move, stop, draining) for every item the bank
          alt holds or has listed, with the gold per day each costs
            --interval 2h|8h|24h  listing length (default 8h)
            --md                  markdown instead of JSON
  plan    spend the deployable gold on the methods' picks, most underweight
          method first; write the plan record ($WOW_TRADE_PLANS, default
          ~/.local/share/wow-trade/plans/<UTC>.json) and the buy list
          ("Plan: <Mon D>, <h:mmam>" Pacific). Stops (exit 1) when the
          freshness gate fails.
            --interval 2h|8h|24h  required: the check interval
            --cap GOLD            spend at most this
            --dry-run             write nothing
            --force               plan even when the gate fails
            --no-gear             leave gear out (the model takes ~1 min;
                                  its output is reused when under 1h old)
            --md                  markdown instead of JSON

Environment: WOWAH_ROOT, WOWGD_ROOT (local copies; default ~/wow-ah,
~/wow-gamedata), WOW_DIR (the WoW Forever directory), DUCKDB, JOURNALATOR,
WOW_ADDONS, AWS (the commands to run).
`

func main() {
	code, err := run(os.Args[1:], os.Stdout, time.Now())
	if err != nil {
		fmt.Fprintln(os.Stderr, "wow-trade:", err)
		os.Exit(2)
	}
	os.Exit(code)
}

func run(args []string, w io.Writer, now time.Time) (int, error) {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(w, usage)
		return 0, nil
	}
	cmd, args := args[0], args[1:]
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	interval := fs.String("interval", "8h", "")
	switch cmd {
	case "sync":
		if err := fs.Parse(args); err != nil {
			return 2, err
		}
		return 0, runSync()
	case "fresh":
		buy := fs.Bool("buy", false, "")
		asJSON := fs.Bool("json", false, "")
		if err := fs.Parse(args); err != nil {
			return 2, err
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
		budget := fs.Float64("budget", 0, "")
		dir := fs.String("direction", "both", "")
		md := fs.Bool("md", false, "")
		if err := fs.Parse(args); err != nil {
			return 2, err
		}
		h, err := parseInterval(*interval)
		if err != nil {
			return 2, err
		}
		r, err := runCarry(now, h, *dir, int64(math.Round(*budget*10000)))
		if err != nil {
			return 2, err
		}
		if *md {
			writeCarryMarkdown(w, r)
			return 0, nil
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return 0, enc.Encode(r)
	case "recipes", "gear":
		return runMethod(cmd, fs, args, interval, w, now)
	case "status", "flags":
		md := fs.Bool("md", false, "")
		if err := fs.Parse(args); err != nil {
			return 2, err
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
			if *md {
				writeStatusMarkdown(w, p)
				return 0, nil
			}
			return 0, encodeJSON(w, p)
		}
		r, err := runFlags(now, h)
		if err != nil {
			return 2, err
		}
		if *md {
			writeFlagsMarkdown(w, r)
			return 0, nil
		}
		return 0, encodeJSON(w, r)
	case "plan":
		capGold := fs.Float64("cap", 0, "")
		dry := fs.Bool("dry-run", false, "")
		force := fs.Bool("force", false, "")
		noGear := fs.Bool("no-gear", false, "")
		md := fs.Bool("md", false, "")
		if err := fs.Parse(args); err != nil {
			return 2, err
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
		r, code, err := runPlan(now, h, int64(math.Round(*capGold*10000)), *dry, *force, *noGear)
		if err != nil {
			return 2, err
		}
		if *md {
			writePlanMarkdown(w, r)
		} else if err := encodeJSON(w, r); err != nil {
			return 2, err
		}
		return code, nil
	}
	return 2, fmt.Errorf("unknown command %q (see --help)", cmd)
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
	held := map[[2]int]int{} // (item, house) → active units listed
	var bankGold int64 = -1
	for _, h := range holdings {
		if h.Location == "auction" && h.House != nil && h.ItemID != nil && h.Count != nil &&
			(h.Status == nil || *h.Status == "active") {
			held[[2]int{*h.ItemID, *h.House}] += *h.Count
		}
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
		for _, row := range rows {
			settle := now.Add(-SettleWindow)
			if t, err := time.Parse(time.RFC3339, row.DstSnapshot); err == nil {
				settle = t.Add(-SettleWindow)
			}
			p := CarryParams{Src: src, Dst: dst, IntervalH: intervalH, SettleStart: settle, Hours: hours}
			pick, drop := evalCarry(row, p, own[row.ItemID], held[[2]int{row.ItemID, dst}])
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
