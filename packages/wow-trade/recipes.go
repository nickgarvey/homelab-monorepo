// The recipe carry screen: recipes, pets and bags bought on 110 and sold on
// 116 (the doc's "Recipes, pets and bags", the backtested rule).
package main

import (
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
	ItemID     int     `json:"item_id"`
	Name       string  `json:"name"`
	Kind       string  `json:"kind"` // recipe, pet or bag
	VendorSell *int64  `json:"vendor_sell"`
	Sales      int     `json:"sales"`  // hours with a cheapest-copy sale
	Copies     int     `json:"copies"` // listings counted as sold in those hours
	Days       int     `json:"days"`
	SaleMed    int64   `json:"sale_med"`
	SaleMin    int64   `json:"sale_min"`
	SaleMax    int64   `json:"sale_max"`
	RepostLike int     `json:"repost_like"` // sale hours that match one seller's copies at other prices
	Prices     []int64 `json:"prices"`
	NNow       int     `json:"n_now"`
	DstMin     *int64  `json:"dst_min"`
	DstPrices  []int64 `json:"dst_prices"`
	SrcPrices  []int64 `json:"src_prices"`
	// SrcPriorFloor is the source's earlier daily floor (carry's, before the
	// settle window) and SrcPriorDays the days it rests on; 0: none.
	SrcPriorFloor int64    `json:"src_prior_floor"`
	SrcPriorDays  int      `json:"src_prior_days"`
	Vendors       []Vendor `json:"vendors"`
	SrcSnapshot   string   `json:"src_snapshot"`
	DstSnapshot   string   `json:"dst_snapshot"`
	DstFirst      string   `json:"dst_first"`

	Scan *RowScan `json:"-"` // the source house's scan, when newer than the collector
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

// MethodReport is one method's screen, as plan gets it: picks in the shared
// shape, with method-specific detail by pick key, and what was dropped.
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

func runRecipes(now time.Time, intervalH int) (*MethodReport, error) {
	r := &MethodReport{Method: "recipes", Generated: now.UTC(), IntervalH: intervalH,
		Picks: []*Pick{}, Details: map[string]any{}, Dropped: []Dropped{}}
	src, dst := HouseAlliance, HouseBlackwater
	var rows []RecipeRow
	err := runSQL("recipes.sql", map[string]any{
		"wowah_root": wowahRoot(), "wowgd_root": wowgdRoot(), "src": src, "dst": dst,
		"since": now.Add(-RecipeWindow), "repost_h": RecipeRepostH, "ending": GearRepostEnding, "min_sales": min(RecipeMinSales, RecipeMinSalesWrit),
		"prior_since": now.Add(-Lookback), "settle_h": int(SettleWindow.Hours()),
	}, &rows)
	if err != nil {
		return nil, err
	}
	kept := rows[:0]
	for _, row := range rows {
		if row.Sales >= recipeMinSales(row.Kind) {
			kept = append(kept, row)
		}
	}
	rows = kept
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

	holdings, hnote, err := readHoldings()
	if err != nil {
		return nil, err
	}
	held := heldStock(holdings)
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
	// Sell-through over the lookback every command uses.
	var recent []Entry
	for _, e := range entries {
		if e.Time >= now.Add(-Lookback).Unix() {
			recent = append(recent, e)
		}
	}
	own7 := ownHistory(recent, names, now)

	p := RecipeParams{Src: src, Dst: dst, IntervalH: intervalH, WindowH: windowH}
	for _, row := range rows {
		k := strconv.Itoa(row.ItemID)
		pick, detail, drop := evalRecipe(row, p, own[k], own7[k].SellThrough(dst), held[[2]int{row.ItemID, dst}])
		if pick == nil {
			r.Dropped = append(r.Dropped, *drop)
			continue
		}
		r.Picks = append(r.Picks, pick)
		r.Details[pick.Key] = detail
	}
	sort.SliceStable(r.Picks, func(i, j int) bool { return r.Picks[i].ExpectedUnit > r.Picks[j].ExpectedUnit })
	heldWrits := writsHeld(holdings)
	var capped []Dropped
	r.Picks, capped = capWrits(r.Picks, r.Details, heldWrits)
	r.Dropped = append(r.Dropped, capped...)
	r.Notes = append(r.Notes, fmt.Sprintf("writs: at most %d held or listed at once; %d held now, %d picked", RecipeMaxWrits, heldWrits, countWrits(r.Picks, r.Details)))
	sort.SliceStable(r.Dropped, func(i, j int) bool { return r.Dropped[i].WindowBuys > r.Dropped[j].WindowBuys })
	r.Notes = append(r.Notes, fmt.Sprintf("sales: at most one per item per hour, over %s of 116 data", dur(time.Duration(windowH*float64(time.Hour)))))
	return r, nil
}

// heldListings is what the holdings snapshot shows listed or held, per
// (item, house): heldStock.
func heldListings() (map[[2]int]int, string, error) {
	holdings, hnote, err := readHoldings()
	if err != nil {
		return nil, "", err
	}
	return heldStock(holdings), hnote, nil
}

// writsHeld counts the Craftsman's Writs the bank alt holds or has listed:
// each is one more to relist by hand.
func writsHeld(holdings []Holding) int {
	n := 0
	for _, h := range holdings {
		if h.Name == nil || h.Count == nil || !strings.HasPrefix(*h.Name, "Craftsman's Writ") {
			continue
		}
		switch h.Location {
		case "auction":
			if h.Status == nil || *h.Status == "active" {
				n += *h.Count
			}
		case "bags", "bank", "mail":
			if sameCharacter(h.Character, BankAlt) {
				n += *h.Count
			}
		}
	}
	return n
}

func isWrit(p *Pick, details map[string]any) bool {
	d, ok := details[p.Key].(*RecipeDetail)
	return ok && d.Kind == "writ"
}

func countWrits(picks []*Pick, details map[string]any) int {
	n := 0
	for _, p := range picks {
		if isWrit(p, details) {
			n += p.Qty
		}
	}
	return n
}

// capWrits keeps the writ picks with the best expected profit per gold (the
// order plan spends in) until held + picked reaches RecipeMaxWrits, and drops
// the rest. Other picks pass unchanged, in their order.
func capWrits(picks []*Pick, details map[string]any, held int) ([]*Pick, []Dropped) {
	var writs []*Pick
	for _, p := range picks {
		if isWrit(p, details) {
			writs = append(writs, p)
		}
	}
	perGold := func(p *Pick) float64 {
		return float64(p.ExpectedUnit) / float64(max(p.Cost/int64(max(p.Qty, 1)), 1))
	}
	sort.SliceStable(writs, func(i, j int) bool { return perGold(writs[i]) > perGold(writs[j]) })
	room := max(RecipeMaxWrits-held, 0)
	over := map[*Pick]bool{}
	var dropped []Dropped
	for _, p := range writs {
		if p.Qty <= room {
			room -= p.Qty
			continue
		}
		over[p] = true
		d := details[p.Key].(*RecipeDetail)
		delete(details, p.Key)
		dropped = append(dropped, Dropped{ItemID: p.ItemID, Name: p.Name, WindowBuys: int64(d.Sales),
			Reason: fmt.Sprintf("writ cap: at most %d writs held or listed, %d held now", RecipeMaxWrits, held)})
	}
	out := []*Pick{}
	for _, p := range picks {
		if !over[p] {
			out = append(out, p)
		}
	}
	return out, dropped
}

// evalRecipe applies the rule to one row: one unit, bought at the source's
// cheapest copy and listed at the median sale. own (the recipe lookback, for
// what is listed and posts that never sold) may be nil; ost is the own
// sell-through on the destination over the shared lookback.
// recipeMinSales is the sale hours a kind needs on the destination: writs
// sell a few times a day each, so they need fewer than recipes.
func recipeMinSales(kind string) int {
	if kind == "writ" {
		return RecipeMinSalesWrit
	}
	return RecipeMinSales
}

func evalRecipe(r RecipeRow, p RecipeParams, own *OwnStats, ost OwnSellThrough, heldListed int) (*Pick, *RecipeDetail, *Dropped) {
	drop := func(reason string) (*Pick, *RecipeDetail, *Dropped) {
		return nil, nil, &Dropped{ItemID: r.ItemID, Name: r.Name, Reason: reason, WindowBuys: int64(r.Sales)}
	}
	c := cut(p.Dst)
	flags := []string{r.Kind}
	if r.Days < RecipeMinDays {
		return drop(fmt.Sprintf("sales on %d day only", r.Days))
	}
	scanned, collectorBuy := false, int64(-1)
	if len(r.SrcPrices) > 0 {
		collectorBuy = r.SrcPrices[0]
	}
	switch {
	case r.Scan != nil && r.Scan.Missing && r.Kind != "pet":
		return drop(fmt.Sprintf("not in the latest Auctionator scan of %d", p.Src))
	case r.Scan != nil && !r.Scan.Missing:
		// The scan is newer than the collector: its cheapest copy is the buy.
		r.SrcPrices = scanPrices(r.SrcPrices, r.Scan.Min)
		if len(r.SrcPrices) == 0 {
			return drop(fmt.Sprintf("the scan's cheapest %s is not in the collector's latest snapshot of %d (sold since, or listed within the hour)", money(r.Scan.Min), p.Src))
		}
		scanned = true
		flags = append(flags, "buy price from the Auctionator scan")
	case r.Scan != nil:
		flags = append(flags, "buy price unchecked (pets are keyed by species in the scan)")
	}
	if len(r.SrcPrices) == 0 {
		return drop(fmt.Sprintf("none on %d", p.Src))
	}
	buy := r.SrcPrices[0]
	if buy > RecipeMaxBuy {
		return drop(fmt.Sprintf("cheapest on %d is %s, over %s", p.Src, money(buy), money(RecipeMaxBuy)))
	}
	// Not bought into a reset on the source (carry's jump rule): Schematic:
	// Thorium Shells, 1g 60s-2g on 110 every day of Dec 2-6, was bought at
	// 5g 50s on 2026-12-08 after its floor tripled. Pets share one item id
	// across species, so their floor says nothing.
	if r.Kind != "pet" && r.SrcPriorDays > 0 && float64(buy) > float64(r.SrcPriorFloor)*JumpRatio {
		return drop(fmt.Sprintf("cheapest on %d, %s, is over %.2fx its earlier daily floor %s: bought into a reset", p.Src, money(buy), JumpRatio, money(r.SrcPriorFloor)))
	}
	if r.SaleMed == 0 {
		return drop(fmt.Sprintf("every sale looks like a repost (%d hours)", r.Sales))
	}
	list := r.SaleMed
	listNet := int64(math.Floor(float64(list) * (1 - c)))
	if scanned && r.VendorSell != nil {
		dep := depositFor(*r.VendorSell, p.Dst, p.IntervalH)
		// Said only when the collector's price would have passed; otherwise
		// the rules below say why it does not pay.
		if limit := recipeLimit(listNet, dep); buy > limit && collectorBuy >= 0 && collectorBuy <= limit {
			return drop(fmt.Sprintf("scan price %s over the buy limit %s", money(buy), money(limit)))
		}
	}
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
	if genuine := r.Sales - r.RepostLike; genuine < recipeMinSales(r.Kind) {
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
		for _, m := range []map[int]int{own.Expired, own.Cancelled} {
			for _, n := range m {
				failed += n
			}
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
	limit := recipeLimit(listNet, dep)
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
	pick := &Pick{
		Method: "recipes", ItemID: r.ItemID, Key: strconv.Itoa(r.ItemID), Name: r.Name,
		BuyHouse: p.Src, SellHouse: p.Dst, BuyLimit: limit, Qty: 1, Cost: buy,
		ListPrice: list, NetUnit: net, TotalNet: net, ROI: round3(float64(net) / float64(buy)),
		DepositUnit: dep, BreakEven: round3(breakEven(dep, net)), Flags: flags,
		ladder: []Level{{Price: buy, Qty: 1}}, cut: c,
		Evidence: Evidence{
			BuysPerInterval: round1(bpi), Buys: int64(r.Sales), Fills: r.Copies, FillHours: r.Sales,
			Days: float64(r.Days), FloorMin: r.SaleMin, FloorMax: r.SaleMax, Ahead: ahead, SrcAvail: avail,
			Cap: 1, Listed: listed,
		},
	}
	if r.DstMin != nil {
		pick.Evidence.FloorNow = *r.DstMin
	}
	// Buyers who paid at least the list price, shared with the copies at or
	// below it.
	var above int
	for _, x := range r.Prices {
		if x >= list {
			above++
		}
	}
	var atOrBelow int64
	for _, x := range r.DstPrices {
		if x <= list {
			atOrBelow++
		}
	}
	pick.PSell, pick.PSellSource = round2(auctionP(float64(above)*float64(p.IntervalH)/p.WindowH, atOrBelow)), "market"
	ownEvidence(pick, ost)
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

// writeRecipesScreen is plan's section on the recipe screen: every pick
// with its evidence, and what the rules dropped.
func writeRecipesScreen(w io.Writer, r *MethodReport) {
	fmt.Fprintf(w, "## Recipes screen\n\nBuy one copy on 110, list on 116 at the median of its cheapest-copy sales there. %d items with %d+ sale hours on 116 (%d+ for writs) since %s, %d picks.\n\n",
		r.Candidates, RecipeMinSales, RecipeMinSalesWrit, r.DataFrom, len(r.Picks))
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

// recipeLimit is the most to pay for one copy that still meets every rule:
// at most RecipeMaxBuy, net at least MinNetSale, deposit at most
// RecipeMaxDeposit of net.
func recipeLimit(listNet, dep int64) int64 {
	return min(RecipeMaxBuy, listNet-MinNetSale, listNet-int64(math.Ceil(float64(dep)/RecipeMaxDeposit)))
}

// scanPrices is the collector's copies as the scan leaves them: those under
// the scan's cheapest are gone. The scan removes copies but never adds one:
// Auctionator keeps one entry per item a day, so its cheapest may be a copy
// an earlier scan saw today that has sold since (Infiltrator Boots of the
// Monkey, 2026-12-05), and a copy the collector's latest snapshot doesn't
// show is not bought.
func scanPrices(prices []int64, scanMin int64) []int64 {
	var out []int64
	for _, x := range prices {
		if x >= scanMin {
			out = append(out, x)
		}
	}
	return out
}
