// The bargain table (`wow-trade values`): for every gear key, at each house the
// user may scan, the most worth paying for a copy (the cap), where it sells and
// at what price. AuctionatorNeutralHouse's Bargains.lua compares every scan
// with it and makes a shopping list of the copies under their cap at once
// (doc: "Bargain method").
package main

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ValuesReuseAge: values reuses the gear model's output when it is younger
// than this. The table holds prices of what sells, which move slowly; the
// scan supplies the live buy prices.
const ValuesReuseAge = 6 * time.Hour

// ValueRow is one line of the gear model's values.csv: a variant on a route,
// listed at what similar gear sells for on the sell house, with the sell
// model's chance per 8h listing at that price.
type ValueRow struct {
	Route         string
	ItemID, Bonus int
	Name, Suffix  string
	Quality       string  // POOR … EPIC
	List          float64 // copper
	Deposit       float64 // the 8h deposit on the sell house
	PSell8h       float64
	StrictSales   int
	HistSource    string
}

// ValueLine is one key of the bargain table at the house it is bought on.
type ValueLine struct {
	ScanHouse int     `json:"scan_house"`
	MatchKey  string  `json:"match_key"` // the addon's key: "<id>" or "<id>:<suffix name>"
	Key       string  `json:"key"`       // wow-trade's: "<id>" or "<id>:<bonus>"
	ItemID    int     `json:"item_id"`
	Name      string  `json:"name"` // with the suffix
	Route     string  `json:"route"`
	SellHouse int     `json:"sell_house"`
	List      int64   `json:"list"`
	Cap       int64   `json:"cap"`     // min(BargainMaxShare × list, BargainMaxFloorShare × floor24, the gear rules' buy limit), within the item cap
	Floor24   int64   `json:"floor24"` // the key's 24h median floor at the scan house (0: not listed there)
	Limit     int64   `json:"limit"`   // the gear rules' buy limit alone
	Deposit   int64   `json:"deposit"`
	PSell     float64 `json:"p_sell"` // per listing at the interval
	PSource   string  `json:"p_source"`
	Expected  int64   `json:"expected"` // expected profit over the horizon when bought at the cap
	Genuine   int     `json:"genuine_sales"`
}

// ValuesReport is the output of `wow-trade values`.
type ValuesReport struct {
	Generated  time.Time      `json:"generated"`
	IntervalH  int            `json:"interval_h"`
	Share      float64        `json:"share"`
	Deployable *int64         `json:"deployable"`
	ItemCap    int64          `json:"item_cap"`
	Lines      []ValueLine    `json:"lines"`
	Dropped    map[string]int `json:"dropped"` // reason → rows
	Notes      []string       `json:"notes"`
	TSV        string         `json:"tsv,omitempty"`
}

func parseValues(r io.Reader) ([]ValueRow, error) {
	cr := csv.NewReader(r)
	head, err := cr.Read()
	if errors.Is(err, io.EOF) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	col := map[string]int{}
	for i, h := range head {
		col[h] = i
	}
	for _, need := range []string{"route", "item_id", "bonus", "name", "suffix", "list_price", "deposit", "p_sell_8h", "strict_sales"} {
		if _, ok := col[need]; !ok {
			return nil, fmt.Errorf("values.csv: no column %q", need)
		}
	}
	var out []ValueRow
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		s := func(k string) string {
			if i, ok := col[k]; ok && i < len(rec) {
				return rec[i]
			}
			return ""
		}
		fl := func(k string) float64 { v, _ := strconv.ParseFloat(s(k), 64); return v }
		out = append(out, ValueRow{Route: s("route"), ItemID: int(fl("item_id")), Bonus: int(fl("bonus")),
			Name: s("name"), Suffix: s("suffix"), Quality: strings.ToUpper(strings.TrimSpace(s("quality"))), List: fl("list_price"), Deposit: fl("deposit"),
			PSell8h: fl("p_sell_8h"), StrictSales: int(fl("strict_sales")), HistSource: s("hist_source")})
	}
	return out, nil
}

// valueInputs is what valueLines judges the rows with.
type valueInputs struct {
	IntervalH int
	Now       time.Time              // the recent sales (BargainRecentH) end here
	Floor24   map[[3]int]int64       // (house, item, bonus) → 24h median floor
	Sales     []GearSale             // strict sales of the rows' items, with the cancel signs
	Own       map[string]*OwnStats   // the user's own record by key
	Held      map[[2]int]int         // listed or held per (item, house)
	ItemCap   func(itemID int) int64 // what one more copy may cost (0: none)
}

// valueLine judges one row as evalGear judges a candidate, with the buy left
// open: the cap is the most worth paying. reason is why it has none.
func valueLine(v ValueRow, in valueInputs, sales []GearSale) (*ValueLine, string) {
	buyHouse, sellHouse := gearRoute(v.Route)
	if buyHouse == 0 || v.List <= 0 {
		return nil, "unknown route or no price"
	}
	if buyHouse != sellHouse && sellHouse == HouseBlackwater {
		// Booty Bay is thin and its deposits dear: in the replay, gear carried
		// there at half of fair lost money. The plan's gear screen carries it.
		return nil, "carried to 116 (the plan's gear screen)"
	}
	if v.Quality == "POOR" {
		return nil, "poor quality"
	}
	if v.Bonus != 0 && (v.Suffix == "" || strings.HasPrefix(v.Suffix, "bonus ")) {
		return nil, "suffix without a name (the scan keys suffixes by name)"
	}
	key := strconv.Itoa(v.ItemID)
	if v.Bonus != 0 {
		key += ":" + strconv.Itoa(v.Bonus)
	}
	if in.Held[[2]int{v.ItemID, sellHouse}] > 0 || listedItem(in.Own, v.ItemID, sellHouse) > 0 {
		return nil, "already held or listed"
	}
	genuine, recent := []int64{}, []int64{}
	since := in.Now.Add(-BargainRecentH * time.Hour)
	for _, s := range sales {
		if s.genuine() {
			genuine = append(genuine, s.UnitPrice)
			if t, err := time.Parse(time.RFC3339, s.LastSeen); err == nil && !t.Before(since) {
				recent = append(recent, s.UnitPrice)
			}
		}
	}
	minGenuine := GearMinGenuine116
	if sellHouse == HouseAlliance {
		minGenuine = GearMinGenuine110
	}
	if len(genuine) < minGenuine {
		return nil, "too few real sales"
	}
	if len(recent) == 0 {
		return nil, fmt.Sprintf("no real sale in %dh", BargainRecentH)
	}
	list := int64(math.Floor(v.List))
	if !strings.HasPrefix(v.HistSource, "item") {
		sort.Slice(genuine, func(i, j int) bool { return genuine[i] < genuine[j] })
		list = min(list, genuine[len(genuine)-1])
	}
	sort.Slice(recent, func(i, j int) bool { return recent[i] < recent[j] })
	med := recent[len(recent)/2]
	if len(recent)%2 == 0 {
		med = (recent[len(recent)/2-1] + recent[len(recent)/2]) / 2
	}
	list = min(list, med)
	ct := cut(sellHouse)
	listNet := int64(math.Floor(float64(list) * (1 - ct)))
	vendor := int64(math.Round(v.Deposit / depositRate(sellHouse, 8)))
	dep := depositFor(vendor, sellHouse, in.IntervalH)
	n := listingsIn(max(HorizonH, in.IntervalH), in.IntervalH)
	p := 1 - math.Pow(1-v.PSell8h, float64(in.IntervalH)/8)
	pk := &Pick{PSell: round2(p), PSellSource: gearSellModel()}
	ownEvidence(pk, in.Own[key].SellThrough(sellHouse))
	limit := gearBuyLimit(listNet, dep, pk.PSell, n)
	c := min(int64(math.Floor(BargainMaxShare*float64(list))), limit)
	floor := in.Floor24[[3]int{buyHouse, v.ItemID, v.Bonus}]
	if floor > 0 {
		c = min(c, int64(math.Floor(BargainMaxFloorShare*float64(floor))))
	}
	if in.ItemCap != nil {
		c = min(c, in.ItemCap(v.ItemID))
	}
	if c <= 0 {
		return nil, "no price worth paying"
	}
	name := v.Name
	match := strconv.Itoa(v.ItemID)
	if v.Bonus != 0 {
		name += " " + v.Suffix
		match += ":" + v.Suffix
	}
	return &ValueLine{ScanHouse: buyHouse, MatchKey: match, Key: key, ItemID: v.ItemID, Name: name, Route: v.Route,
		SellHouse: sellHouse, List: list, Cap: c, Limit: limit, Floor24: floor, Deposit: dep, PSell: pk.PSell, PSource: pk.PSellSource,
		Expected: int64(math.Round(expectedUnit(pk.PSell, n, listNet-c, dep))), Genuine: len(genuine)}, ""
}

// valueLines is the bargain table: per scan house and addon key, the route
// that expects most when bought at its cap.
func valueLines(rows []ValueRow, in valueInputs) ([]ValueLine, map[string]int) {
	byItem := map[[2]int][]GearSale{} // (house, item) → sales
	for _, s := range in.Sales {
		k := [2]int{s.House, s.ItemID}
		byItem[k] = append(byItem[k], s)
	}
	best := map[[2]string]*ValueLine{}
	dropped := map[string]int{}
	for _, v := range rows {
		_, sellHouse := gearRoute(v.Route)
		var mine []GearSale
		for _, s := range byItem[[2]int{sellHouse, v.ItemID}] {
			if strings.HasPrefix(v.HistSource, "item") || s.Bonus == v.Bonus {
				mine = append(mine, s)
			}
		}
		l, why := valueLine(v, in, mine)
		if l == nil {
			dropped[why]++
			continue
		}
		k := [2]string{strconv.Itoa(l.ScanHouse), l.MatchKey}
		if b := best[k]; b == nil || l.Expected > b.Expected {
			best[k] = l
		}
	}
	out := make([]ValueLine, 0, len(best))
	for _, l := range best {
		out = append(out, *l)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ScanHouse != out[j].ScanHouse {
			return out[i].ScanHouse < out[j].ScanHouse
		}
		return out[i].MatchKey < out[j].MatchKey
	})
	return out, dropped
}

// runValues is `wow-trade values`: the gear model's values.csv (rerun when
// older than ValuesReuseAge, or refresh), judged by the gear rules at the
// interval, within the item cap.
func runValues(now time.Time, intervalH int, refresh bool) (*ValuesReport, error) {
	r := &ValuesReport{Generated: now.UTC(), IntervalH: intervalH, Share: BargainMaxShare, Dropped: map[string]int{}}
	out := filepath.Join(gearDir(), "out")
	if refresh || !gearOutputReusable(now, "values.csv", ValuesReuseAge) {
		_, note, err := refreshGearModel(now)
		if err != nil {
			return nil, err
		}
		r.Notes = append(r.Notes, note)
	} else if st, err := os.Stat(filepath.Join(out, "values.csv")); err == nil {
		r.Notes = append(r.Notes, fmt.Sprintf("gear model output reused from %s (%s old)", st.ModTime().UTC().Format(time.RFC3339), dur(now.Sub(st.ModTime()))))
	}
	f, err := os.Open(filepath.Join(out, "values.csv"))
	if err != nil {
		return nil, fmt.Errorf("no values.csv from the gear model (%v); the model writes it since 2026-12-06", err)
	}
	rows, err := parseValues(f)
	f.Close()
	if err != nil {
		return nil, err
	}
	ids := []int{}
	seen := map[int]bool{}
	names := map[string]int{}
	for _, v := range rows {
		if !seen[v.ItemID] {
			seen[v.ItemID] = true
			ids = append(ids, v.ItemID)
		}
		names[strings.ToLower(v.Name)] = v.ItemID
	}
	sort.Ints(ids)
	in := valueInputs{IntervalH: intervalH, Now: now, Floor24: map[[3]int]int64{}}
	if err := runSQLOnDB(filepath.Join(out, "work.duckdb"), "gear_sales.sql", map[string]any{
		"items": ids, "repost_h": GearRepostH, "ending": GearRepostEnding,
	}, &in.Sales); err != nil {
		return nil, err
	}
	var floors []struct {
		House   int   `json:"house"`
		ItemID  int   `json:"item_id"`
		Bonus   int   `json:"bonus"`
		Floor24 int64 `json:"floor24"`
	}
	if err := runSQLOnDB(filepath.Join(out, "work.duckdb"), "gear_floor24.sql", map[string]any{"items": ids}, &floors); err != nil {
		return nil, err
	}
	for _, f := range floors {
		in.Floor24[[3]int{f.House, f.ItemID, f.Bonus}] = f.Floor24
	}
	held, hnote, err := heldListings()
	if err != nil {
		return nil, err
	}
	if hnote != "" {
		r.Notes = append(r.Notes, hnote)
	}
	in.Held = held
	entries, jerr := readJournal(now.Add(-Lookback))
	if jerr != nil {
		r.Notes = append(r.Notes, "no Journalator data ("+jerr.Error()+"); own history unknown")
	}
	in.Own = ownHistory(entries, names, now)
	p, _, _, _, perr := gatherPortfolio(now, intervalH, nil)
	if perr != nil {
		r.Notes = append(r.Notes, "no portfolio ("+perr.Error()+"); no item cap or gold limit")
	} else {
		r.Deployable = p.Deployable
		r.ItemCap = int64(math.Floor(ItemMaxShare * float64(p.Bankroll)))
		in.ItemCap = func(itemID int) int64 { return r.ItemCap - p.ItemAtCost[itemID] }
	}
	r.Lines, r.Dropped = valueLines(rows, in)
	return r, nil
}

// valuesTSV is the file `wow-addons values` reads.
func valuesTSV(lines []ValueLine) string {
	var b strings.Builder
	b.WriteString("# scan house\tmatch key\tkey\titem id\tname\tcap\tlist\tsell house\texpected (copper)\n")
	for _, l := range lines {
		fmt.Fprintf(&b, "%d\t%s\t%s\t%d\t%s\t%d\t%d\t%d\t%d\n", l.ScanHouse, tsvName(l.MatchKey, l.ItemID), l.Key,
			l.ItemID, tsvName(l.Name, l.ItemID), l.Cap, l.List, l.SellHouse, l.Expected)
	}
	return b.String()
}

// writeValues writes the TSV beside the plan records and loads it into the
// addon through `wow-addons values`.
func writeValues(r *ValuesReport) error {
	path := filepath.Join(filepath.Dir(plansDir()), "values.tsv")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(valuesTSV(r.Lines)), 0o644); err != nil {
		return err
	}
	r.TSV = path
	args := []string{"values", path, "--share", strconv.FormatFloat(r.Share, 'f', -1, 64)}
	if r.Deployable != nil {
		args = append(args, "--deployable", strconv.FormatInt(*r.Deployable, 10))
	}
	cmd := exec.Command("wow-addons", args...)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("wow-addons values: %v", err)
	}
	return nil
}

// refreshValues rebuilds and writes the bargain table after plan or flags
// when the gear model's output can be reused (it never runs the model); a
// failure is reported, never fatal.
func refreshValues(now time.Time, intervalH int, w io.Writer) {
	if !gearOutputReusable(now, "values.csv", ValuesReuseAge) {
		return
	}
	r, err := runValues(now, intervalH, false)
	if err == nil {
		err = writeValues(r)
	}
	if err != nil {
		fmt.Fprintf(w, "bargain table not written: %v\n", err)
	}
}

func writeValuesMarkdown(w io.Writer, r *ValuesReport) {
	fmt.Fprintf(w, "## Bargain table (%dh check interval, caps at most %s of the list price and %s of the 24h floor where scanned)\n\n", r.IntervalH, pct(r.Share), pct(BargainMaxFloorShare))
	for _, n := range r.Notes {
		fmt.Fprintf(w, "- %s\n", n)
	}
	if r.Deployable != nil {
		fmt.Fprintf(w, "- The addon adds lines while their caps total within the deployable %s; one copy at most %s (the item cap).\n", money(*r.Deployable), money(r.ItemCap))
	}
	per := map[int]int{}
	for _, l := range r.Lines {
		per[l.ScanHouse]++
	}
	fmt.Fprintf(w, "- %d keys priced for a scan at 110, %d at 116.\n", per[HouseAlliance], per[HouseBlackwater])
	reasons := make([]string, 0, len(r.Dropped))
	for k := range r.Dropped {
		reasons = append(reasons, k)
	}
	sort.Slice(reasons, func(i, j int) bool { return r.Dropped[reasons[i]] > r.Dropped[reasons[j]] })
	for _, k := range reasons {
		fmt.Fprintf(w, "- dropped: %s, %d rows\n", k, r.Dropped[k])
	}
	top := append([]ValueLine(nil), r.Lines...)
	sort.Slice(top, func(i, j int) bool { return top[i].Expected > top[j].Expected })
	if len(top) > 25 {
		top = top[:25]
	}
	fmt.Fprint(w, "\nThe 25 that expect most at their cap:\n\n")
	fmt.Fprintln(w, "| Item | Scan at | Route | Cap | List | 24h floor there | Deposit | p (source) | Expected at cap | Real sales |")
	fmt.Fprintln(w, "|---|---|---|---|---|---|---|---|---|---|")
	for _, l := range top {
		fmt.Fprintf(w, "| %s (%s) | %d | %s | %s | %s | %s | %s | %s (%s) | %s | %d |\n", l.Name, l.Key, l.ScanHouse, l.Route,
			money(l.Cap), money(l.List), money(l.Floor24), money(l.Deposit), pct(l.PSell), l.PSource, money(l.Expected), l.Genuine)
	}
}
