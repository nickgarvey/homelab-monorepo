// The recipe carry screen: recipes, pets and bags bought on 110 and sold on
// 116 (the doc's "Recipes, pets and bags", the backtested rule).
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// RecipeRow is one row of sql/recipes.sql.
type RecipeRow struct {
	ItemID      int      `json:"item_id"`
	Name        string   `json:"name"`
	Kind        string   `json:"kind"` // recipe, pet or bag
	VendorSell  *int64   `json:"vendor_sell"`
	Sales       int      `json:"sales"`  // hours with a cheapest-copy sale
	Copies      int      `json:"copies"` // listings counted as sold in those hours
	Days        int      `json:"days"`
	SaleMed     int64    `json:"sale_med"`
	SaleMin     int64    `json:"sale_min"`
	SaleMax     int64    `json:"sale_max"`
	RepostLike  int      `json:"repost_like"` // sale hours that match one seller's copies at other prices
	Prices      []int64  `json:"prices"`
	NNow        int      `json:"n_now"`
	DstMin      *int64   `json:"dst_min"`
	DstPrices   []int64  `json:"dst_prices"`
	SrcPrices   []int64  `json:"src_prices"`
	Vendors     []Vendor `json:"vendors"`
	SrcSnapshot string   `json:"src_snapshot"`
	DstSnapshot string   `json:"dst_snapshot"`
	DstFirst    string   `json:"dst_first"`
}

// RecipeDetail is what a recipe pick rests on beyond the shared Evidence.
type RecipeDetail struct {
	Kind       string  `json:"kind"`
	Sales      int     `json:"sales"`
	Copies     int     `json:"copies"`
	Days       int     `json:"days"`
	RepostLike int     `json:"repost_like"`
	SaleMin    int64   `json:"sale_min"`
	SaleMed    int64   `json:"sale_med"`
	SaleMax    int64   `json:"sale_max"`
	Prices     []int64 `json:"prices"`
	ListedNow  int     `json:"listed_now"` // copies on the destination now
	DstMin     *int64  `json:"dst_min"`
}

// MethodReport is the output of `wow-trade recipes` and `wow-trade gear`:
// picks in the shared shape, with method-specific detail by pick key.
type MethodReport struct {
	Method      string         `json:"method"`
	Generated   time.Time      `json:"generated"`
	IntervalH   int            `json:"interval_h"`
	SrcSnapshot string         `json:"src_snapshot,omitempty"`
	DstSnapshot string         `json:"dst_snapshot,omitempty"`
	DataFrom    string         `json:"data_from,omitempty"`
	Candidates  int            `json:"candidates"`
	Picks       []*Pick        `json:"picks"`
	Details     map[string]any `json:"details"`
	Dropped     []Dropped      `json:"dropped"`
	Inputs      []GearInput    `json:"inputs,omitempty"`
	Scan        *ScanInfo      `json:"scan,omitempty"`
	Notes       []string       `json:"notes,omitempty"`
}

// RecipeParams are the run's settings.
type RecipeParams struct {
	Src, Dst  int
	IntervalH int
	WindowH   float64 // hours of data behind the sales
}

// runMethod runs `wow-trade recipes` or `wow-trade gear`.
func runMethod(cmd string, fs *flag.FlagSet, args []string, interval *string, w io.Writer, now time.Time) (int, error) {
	md := fs.Bool("md", false, "")
	reuse := fs.Bool("reuse", false, "")
	if err := fs.Parse(args); err != nil {
		return 2, err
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
	case *md && cmd == "recipes":
		writeRecipesMarkdown(w, r)
	case *md:
		writeGearMarkdown(w, r)
	default:
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return 0, enc.Encode(r)
	}
	return 0, nil
}

func runRecipes(now time.Time, intervalH int) (*MethodReport, error) {
	r := &MethodReport{Method: "recipes", Generated: now.UTC(), IntervalH: intervalH,
		Picks: []*Pick{}, Details: map[string]any{}, Dropped: []Dropped{}}
	src, dst := HouseAlliance, HouseBlackwater
	var rows []RecipeRow
	err := runSQL("recipes.sql", map[string]any{
		"wowah_root": wowahRoot(), "wowgd_root": wowgdRoot(), "src": src, "dst": dst,
		"since": now.Add(-RecipeWindow), "repost_h": RecipeRepostH, "ending": GearRepostEnding, "min_sales": RecipeMinSales,
	}, &rows)
	if err != nil {
		return nil, err
	}
	r.Candidates = len(rows)
	if len(rows) > 0 {
		r.SrcSnapshot, r.DstSnapshot, r.DataFrom = rows[0].SrcSnapshot, rows[0].DstSnapshot, rows[0].DstFirst
	}
	windowH := RecipeWindow.Hours()
	if t0, err1 := time.Parse(time.RFC3339, r.DataFrom); err1 == nil {
		if t1, err2 := time.Parse(time.RFC3339, r.DstSnapshot); err2 == nil && t1.Sub(t0).Hours() > 0 {
			windowH = t1.Sub(t0).Hours()
		}
	}

	held, hnote, err := heldListings()
	if err != nil {
		return nil, err
	}
	if hnote != "" {
		r.Notes = append(r.Notes, hnote+"; listed units come from Journalator only")
	}
	entries, err := readJournal(now.Add(-RecipeOwnLookback))
	if err != nil {
		r.Notes = append(r.Notes, "no Journalator data ("+err.Error()+"); own posts and listed units unknown")
	}
	names := map[string]int{}
	for _, row := range rows {
		names[strings.ToLower(row.Name)] = row.ItemID
	}
	own := ownHistory(entries, names, now)

	p := RecipeParams{Src: src, Dst: dst, IntervalH: intervalH, WindowH: windowH}
	for _, row := range rows {
		pick, detail, drop := evalRecipe(row, p, own[row.ItemID], held[[2]int{row.ItemID, dst}])
		if pick == nil {
			r.Dropped = append(r.Dropped, *drop)
			continue
		}
		r.Picks = append(r.Picks, pick)
		r.Details[pick.Key] = detail
	}
	sort.SliceStable(r.Picks, func(i, j int) bool { return r.Picks[i].ExpectedUnit > r.Picks[j].ExpectedUnit })
	sort.SliceStable(r.Dropped, func(i, j int) bool { return r.Dropped[i].WindowBuys > r.Dropped[j].WindowBuys })
	r.Notes = append(r.Notes, fmt.Sprintf("sales: at most one per item per hour, over %s of 116 data", dur(time.Duration(windowH*float64(time.Hour)))))
	return r, nil
}

// heldListings is what the holdings snapshot shows listed, per (item, house).
func heldListings() (map[[2]int]int, string, error) {
	holdings, hnote, err := readHoldings()
	if err != nil {
		return nil, "", err
	}
	held := map[[2]int]int{}
	for _, h := range holdings {
		if h.Location == "auction" && h.House != nil && h.ItemID != nil && h.Count != nil &&
			(h.Status == nil || *h.Status == "active") {
			held[[2]int{*h.ItemID, *h.House}] += *h.Count
		}
	}
	return held, hnote, nil
}

// evalRecipe applies the rule to one row: one unit, bought at the source's
// cheapest copy and listed at the median sale. own may be nil.
func evalRecipe(r RecipeRow, p RecipeParams, own *OwnStats, heldListed int) (*Pick, *RecipeDetail, *Dropped) {
	drop := func(reason string) (*Pick, *RecipeDetail, *Dropped) {
		return nil, nil, &Dropped{ItemID: r.ItemID, Name: r.Name, Reason: reason, WindowBuys: int64(r.Sales)}
	}
	c := cut(p.Dst)
	flags := []string{r.Kind}
	if r.Days < RecipeMinDays {
		return drop(fmt.Sprintf("sales on %d day only", r.Days))
	}
	if len(r.SrcPrices) == 0 {
		return drop(fmt.Sprintf("none on %d", p.Src))
	}
	buy := r.SrcPrices[0]
	if buy > RecipeMaxBuy {
		return drop(fmt.Sprintf("cheapest on %d is %s, over %s", p.Src, money(buy), money(RecipeMaxBuy)))
	}
	if r.SaleMed == 0 {
		return drop(fmt.Sprintf("every sale looks like a repost (%d hours)", r.Sales))
	}
	list := r.SaleMed
	listNet := int64(math.Floor(float64(list) * (1 - c)))
	net := listNet - buy
	if net < MinNetSale {
		return drop(fmt.Sprintf("net %s under %s (buy %s, list %s)", money(net), money(MinNetSale), money(buy), money(list)))
	}
	if r.VendorSell == nil {
		return drop("no vendor sell price, so the deposit is unknown")
	}
	dep := depositFor(*r.VendorSell, p.Dst, p.IntervalH)
	if float64(dep) > float64(net)*RecipeMaxDeposit {
		return drop(fmt.Sprintf("deposit %s at %dh over a third of net %s", money(dep), p.IntervalH, money(net)))
	}
	if genuine := r.Sales - r.RepostLike; genuine < RecipeMinSales {
		return drop(fmt.Sprintf("sales look like reposts: %d of %d hours match one seller's copies at other prices with the same price ending", r.RepostLike, r.Sales))
	}
	if r.RepostLike > 0 {
		flags = append(flags, fmt.Sprintf("%d of %d sale hours repost-like, left out of the price", r.RepostLike, r.Sales))
	}
	listed := max(own.ListedAt(p.Dst), heldListed)
	if listed > 0 {
		return drop(fmt.Sprintf("already listed (%d)", listed))
	}
	if own != nil {
		var sold, failed int
		for _, n := range own.Sold {
			sold += n
		}
		for _, n := range own.Failed {
			failed += n
		}
		if sold == 0 && failed > 0 {
			return drop(fmt.Sprintf("own posts never sold (0 of %d)", failed))
		}
	}
	if why, elsewhere := vendorVerdict(r.Vendors, p.Dst); why != "" {
		flags = append(flags, why)
	} else if len(elsewhere) > 0 {
		flags = append(flags, "vendor elsewhere")
	}

	// The most to pay that still meets every rule.
	limit := min(RecipeMaxBuy, listNet-MinNetSale, listNet-int64(math.Ceil(float64(dep)/RecipeMaxDeposit)))
	var ahead int64
	for _, x := range r.DstPrices {
		if x < list {
			ahead++
		}
	}
	var avail int64
	for _, x := range r.SrcPrices {
		if x <= limit {
			avail++
		}
	}
	if ahead > 0 {
		flags = append(flags, fmt.Sprintf("%d listed under the list price", ahead))
	}
	bpi := float64(r.Sales) * float64(p.IntervalH) / p.WindowH
	st, resolved := own.SellThrough(p.Dst)
	var stPtr *float64
	if resolved > 0 {
		stPtr = &st
	}
	pick := &Pick{
		Method: "recipes", ItemID: r.ItemID, Key: strconv.Itoa(r.ItemID), Name: r.Name,
		BuyHouse: p.Src, SellHouse: p.Dst, BuyLimit: limit, Qty: 1, Cost: buy,
		ListPrice: list, NetUnit: net, TotalNet: net, ROI: round3(float64(net) / float64(buy)),
		DepositUnit: dep, BreakEven: round3(breakEven(dep, net)), Flags: flags,
		ladder: []Level{{Price: buy, Qty: 1}}, cut: c,
		Evidence: Evidence{
			BuysPerInterval: round1(bpi), Buys: int64(r.Sales), Fills: r.Copies, FillHours: r.Sales,
			Days: float64(r.Days), FloorMin: r.SaleMin, FloorMax: r.SaleMax, Ahead: ahead, SrcAvail: avail,
			OwnResolved: resolved, OwnSellThrough: stPtr, Cap: 1, Listed: listed,
		},
	}
	if r.DstMin != nil {
		pick.Evidence.FloorNow = *r.DstMin
	}
	if own != nil {
		pick.Evidence.OwnSold = int(math.Round(st * float64(resolved)))
	}
	if resolved >= 3 {
		pick.PSell, pick.PSellSource = st, "own"
	} else {
		pick.PSell, pick.PSellSource = pSellMarket(bpi, ahead, 1), "market"
	}
	pick.PSell = round2(pick.PSell)
	pick.ExpectedUnit = int64(math.Round(pick.PSell*float64(net) - (1-pick.PSell)*float64(dep)))
	pick.Tier = recipeTier(r, pick)
	return pick, &RecipeDetail{Kind: r.Kind, Sales: r.Sales, Copies: r.Copies, Days: r.Days, RepostLike: r.RepostLike,
		SaleMin: r.SaleMin, SaleMed: r.SaleMed, SaleMax: r.SaleMax, Prices: r.Prices, ListedNow: r.NNow, DstMin: r.DstMin}, nil
}

// recipeTier: conservative needs steady sales on 3+ days with few repost-like
// ones, nobody under our price and a small deposit; high is a pick whose
// sales may be reposts or that sits behind cheaper copies.
func recipeTier(r RecipeRow, p *Pick) string {
	switch {
	case r.RepostLike*2 >= r.Sales || p.Evidence.Ahead > 2:
		return "high"
	case r.Sales >= 12 && r.Days >= 3 && r.RepostLike*4 < r.Sales && p.Evidence.Ahead == 0 && p.BreakEven <= 0.10:
		return "conservative"
	}
	return "balanced"
}

func writeRecipesMarkdown(w io.Writer, r *MethodReport) {
	fmt.Fprintf(w, "## Recipes, pets and bags, %dh listings\n\n", r.IntervalH)
	fmt.Fprintf(w, "Generated %s (%s Pacific). Buy one copy on 110, list on 116 at the median of its cheapest-copy sales there.\n\n",
		r.Generated.Format("2006-01-02 15:04 UTC"), r.Generated.In(pacific).Format("Jan 2, 3:04pm"))
	fmt.Fprintf(w, "- Snapshots: 110 %s (%s old), 116 %s (%s old); 116 data from %s. %d items with %d+ sale hours, %d picks.\n",
		r.SrcSnapshot, age(r.Generated, r.SrcSnapshot), r.DstSnapshot, age(r.Generated, r.DstSnapshot), r.DataFrom,
		r.Candidates, RecipeMinSales, len(r.Picks))
	for _, n := range r.Notes {
		fmt.Fprintf(w, "- %s\n", n)
	}
	fmt.Fprintln(w)
	if len(r.Picks) == 0 {
		fmt.Fprintln(w, "Nothing qualifies.")
		fmt.Fprintln(w)
	} else {
		fmt.Fprintln(w, "| Item | Kind | Tier | Buy ≤ | Buy now | List | Net if sold | ROI if sold | Deposit | Break-even | p sell | Exp. profit | Evidence |")
		fmt.Fprintln(w, "|---|---|---|---|---|---|---|---|---|---|---|---|---|")
		var cost, net, exp int64
		for _, p := range r.Picks {
			d := r.Details[p.Key].(*RecipeDetail)
			fmt.Fprintf(w, "| %s (%d) | %s | %s | %s | %s | %s | %s | %s | %s | %s | %s (%s) | %s | %s |\n",
				p.Name, p.ItemID, d.Kind, p.Tier, money(p.BuyLimit), money(p.Cost), money(p.ListPrice), money(p.NetUnit),
				pct(p.ROI), money(p.DepositUnit), pct(p.BreakEven), pct(p.PSell), p.PSellSource, money(p.ExpectedUnit),
				recipeEvidence(p, d, r.IntervalH))
			cost += p.Cost
			net += p.NetUnit
			exp += p.ExpectedUnit
		}
		fmt.Fprintf(w, "| **Total** | | | | **%s** | | **%s** | **%s** | | | | **%s** | |\n\n", money(cost), money(net), pct(float64(net)/float64(max(cost, 1))), money(exp))
	}
	writeDropped(w, r.Dropped, "sale hours")
}

func recipeEvidence(p *Pick, d *RecipeDetail, intervalH int) string {
	parts := []string{
		fmt.Sprintf("%d sale hours on %d days (%.1f per %dh)", d.Sales, d.Days, p.Evidence.BuysPerInterval, intervalH),
		fmt.Sprintf("sold %s-%s", money(d.SaleMin), money(d.SaleMax)),
		fmt.Sprintf("%d listed now", d.ListedNow),
	}
	if d.DstMin != nil {
		parts = append(parts, "cheapest "+money(*d.DstMin))
	}
	if p.Evidence.OwnResolved > 0 {
		parts = append(parts, fmt.Sprintf("own %d/%d sold", p.Evidence.OwnSold, p.Evidence.OwnResolved))
	}
	for _, f := range p.Flags[1:] {
		parts = append(parts, f)
	}
	return strings.Join(parts, "; ")
}

func writeDropped(w io.Writer, dropped []Dropped, what string) {
	if len(dropped) == 0 {
		return
	}
	fmt.Fprintf(w, "### Dropped (most %s first)\n\n", what)
	for i, d := range dropped {
		if i >= 30 {
			fmt.Fprintf(w, "- and %d more\n", len(dropped)-i)
			break
		}
		fmt.Fprintf(w, "- %s (%d): %s\n", d.Name, d.ItemID, d.Reason)
	}
	fmt.Fprintln(w)
}
