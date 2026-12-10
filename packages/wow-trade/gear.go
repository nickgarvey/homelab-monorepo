// The gear screen: runs the gear demand model (packages/wow-ah/gear-model)
// on refreshed inputs, then applies the rules of the doc's "How gear picks
// are made": 35s net, the exact suffix checked against the latest Auctionator
// scan, sales that look like one seller's reposts thrown out, nothing the
// user already has listed.
package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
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

// gearDir holds the model's inputs and its last output (out/).
func gearDir() string {
	return envOr("WOW_TRADE_GEAR_DIR", filepath.Join(home(), ".cache", "wow-trade", "gear"))
}

// GearInput says where one of the model's inputs came from on this run.
type GearInput struct {
	File string `json:"file"`
	How  string `json:"how"` // regenerated, exported, kept (an earlier copy), copied (never regenerated)
	Note string `json:"note,omitempty"`
}

// GearCand is one row of the model's candidates_all.csv.
type GearCand struct {
	Route                              string // 110->116 or 110->110
	ItemID, Bonus                      int
	Name, Suffix, HistSource, TopSpec  string
	Req, Ilvl                          int
	Quality                            string // POOR … EPIC; "" unknown
	Buy, List, Net, Deposit            float64
	DepositEst                         bool
	PSell, BreakEven, ExpProfit, Emp8h float64
	StrictSales, Sales8h, NewListings  int
	SaleMin, SaleP25, SaleMed, SaleMax float64
	NNowDest                           int
	XgbP                               float64 // the XGBoost sell model's p per 8h listing at List
	XgbPMed, XgbMedPrice               float64 // its p at the median sale (XgbMedPrice, >= List)
	HasXgb                             bool    // the model ran with a sell model (--sell-model xgb or dnn); Xgb* hold its p
	PeerFair                           float64 // the sell house's peer price (0 when no group of similar gear prices it)
	PeerLevel, PeerNKey, PeerDropped   int     // 0 the item's other suffixes, 1-3 wider groups, -1 own sales alone; own sales counted and dropped as one-off
	NetFair                            float64 // the sell house's network price (gear-model/nn/pricenet.py; 0 when the model wrote none)
}

// ownCopyP turns the market's 8h sell chance of a gear copy into ours: the
// sale labels count an average seller's copy, and ours sell more often
// (GearOwnCopyFactor; doc "Own copies sell above the market"). The user's own
// sell-through of the key still overrides it when it counts.
func ownCopyP(p8 float64) float64 {
	return math.Min(GearOwnCopyCap, p8*GearOwnCopyFactor)
}

// xgbPAt is the XGBoost p at a list price: the model's p at its list price
// and at the median sale, interpolated in log price between them and held at
// the nearer end outside.
func xgbPAt(c GearCand, price float64) float64 {
	if c.XgbMedPrice <= c.List*1.0001 || price <= c.List {
		return c.XgbP
	}
	if price >= c.XgbMedPrice {
		return c.XgbPMed
	}
	t := math.Log(price/c.List) / math.Log(c.XgbMedPrice/c.List)
	return c.XgbP + t*(c.XgbPMed-c.XgbP)
}

// gearSellModel is where the gear screen's p per listing comes from: "dnn"
// (the deep sell model recalibrated on past candidates, gear-model
// --sell-model dnn; the default), "xgb" (the XGBoost one) or "market" (the
// key's own 8h sales ÷ new listings, capped). WOW_TRADE_GEAR_SELL overrides it.
func gearSellModel() string {
	switch m := envOr("WOW_TRADE_GEAR_SELL", "dnn"); m {
	case "market", "xgb":
		return m
	}
	return "dnn"
}

// GearSale is one row of sql/gear_sales.sql.
type GearSale struct {
	House        int    `json:"house"`
	ItemID       int    `json:"item_id"`
	Bonus        int    `json:"bonus"`
	AuctionID    int64  `json:"auction_id"`
	UnitPrice    int64  `json:"unit_price"`
	LastSeen     string `json:"last_seen"`
	CheaperNow   bool   `json:"cheaper_now"`
	CheaperAfter bool   `json:"cheaper_after"`
	SameSeller   bool   `json:"same_seller"`
}

func (s GearSale) genuine() bool { return !s.CheaperNow && !s.CheaperAfter && !s.SameSeller }

// GearDetail is what a gear pick rests on beyond the shared Evidence.
type GearDetail struct {
	Route        string   `json:"route"`
	Bonus        int      `json:"bonus"`
	Suffix       string   `json:"suffix"`
	ModelBuy     int64    `json:"model_buy"`
	ScanKey      string   `json:"scan_key,omitempty"`
	ScanPrice    *int64   `json:"scan_price,omitempty"`
	ModelPSell8h float64  `json:"model_p_sell_8h"`
	HistSource   string   `json:"hist_source"` // variant, or the item over its suffixes
	StrictSales  int      `json:"strict_sales"`
	Genuine      int      `json:"genuine_sales"`
	NotCheapest  int      `json:"not_cheapest"` // strict sales with a cheaper copy listed or soon after
	SameSeller   int      `json:"same_seller"`
	SaleMin      int64    `json:"sale_min"`
	SaleMed      int64    `json:"sale_med"`
	SaleMax      int64    `json:"sale_max"`
	ListedNow    int      `json:"listed_now"`
	TopSpec      string   `json:"top_spec"`
	Req          int      `json:"req"`
	DepositEst   bool     `json:"deposit_est"`
	Genuines     []string `json:"genuine_prices,omitempty"`
}

// suffixBonusIndex is Auctionator.Utilities.SuffixBonusIDs from its
// Data_Forever/Suffixes.lua: bonus id → index of the gr:<item>:<index> key.
// Other bonus ids are keyed by their suffix name, which the scan prints.
var suffixBonusIndex = map[int]int{
	12688: 1, 12689: 2, 12690: 3, 12691: 4, 12718: 5, 12719: 6, 12721: 51, 12722: 7, 12723: 8,
	12724: 9, 12725: 10, 12726: 11, 12727: 12, 12728: 13, 12729: 14, 12730: 15, 12731: 16,
	12732: 17, 12733: 18, 12734: 19, 12735: 20, 12736: 21, 12737: 22, 12738: 23, 12739: 24,
	12740: 25, 12741: 26, 12742: 27, 12743: 28, 12744: 29, 12745: 30, 12746: 31, 12747: 32,
	12748: 33, 12749: 52, 12750: 34, 12751: 35, 12752: 36, 12753: 37, 12754: 38, 12755: 39,
	12756: 40, 12757: 41, 12758: 42, 12759: 43, 12760: 44, 12761: 45, 12963: 46, 12986: 48,
	12987: 49, 12988: 50, 12989: 47,
}

// GearOptions are how plan runs the gear screen.
type GearOptions struct {
	IntervalH int
	Reuse     bool // use the last model output instead of running it
}

func runGear(now time.Time, o GearOptions) (map[string]*MethodReport, error) {
	r := &MethodReport{Method: "gear", Generated: now.UTC(), IntervalH: o.IntervalH,
		Picks: []*Pick{}, Details: map[string]any{}, Dropped: []Dropped{}}
	g := gearDir()
	out := filepath.Join(g, "out")
	cands := filepath.Join(out, "candidates_all.csv")
	if o.Reuse {
		st, err := os.Stat(cands)
		if err != nil {
			return nil, fmt.Errorf("no earlier model output to reuse (%v)", err)
		}
		r.Notes = append(r.Notes, fmt.Sprintf("model output reused from %s (%s old)", st.ModTime().UTC().Format(time.RFC3339), dur(now.Sub(st.ModTime()))))
	} else {
		inputs, note, err := refreshGearModel(now)
		r.Inputs = inputs
		if err != nil {
			return nil, err
		}
		r.Notes = append(r.Notes, note)
	}
	cs, err := readCandidates(cands)
	if err != nil {
		return nil, err
	}
	r.Candidates = len(cs)
	r.SrcSnapshot = newestSnapshot(wowahRoot(), HouseAlliance).UTC().Format(time.RFC3339)
	r.DstSnapshot = newestSnapshot(wowahRoot(), HouseBlackwater).UTC().Format(time.RFC3339)
	if len(cs) == 0 {
		r.Notes = append(r.Notes, "the model found no candidates")
		return splitGear(r, nil), nil
	}

	ids := []int{}
	seen := map[int]bool{}
	for _, c := range cs {
		if !seen[c.ItemID] {
			seen[c.ItemID] = true
			ids = append(ids, c.ItemID)
		}
	}
	sort.Ints(ids)
	var sales []GearSale
	if err := runSQLOnDB(filepath.Join(out, "work.duckdb"), "gear_sales.sql", map[string]any{
		"items": ids, "repost_h": GearRepostH, "ending": GearRepostEnding,
	}, &sales); err != nil {
		return nil, err
	}
	// Buy prices: the Auctionator scan of the house each route buys on.
	scans := map[int][]ScanPrice{}
	infos := map[int]*ScanInfo{}
	for _, h := range []int{HouseAlliance, HouseBlackwater} {
		scan, info, serr := readScan(scanRealm(h), ids)
		if serr != nil {
			r.Notes = append(r.Notes, fmt.Sprintf("Auctionator scan of %d unreadable (%s); buy prices on %d unchecked", h, serr.Error(), h))
			continue
		}
		if h == HouseBlackwater {
			// Booty Bay is bought at the end of the loop, on the list's caps; its
			// scan is used only when fresh (doc: "How gear picks are made").
			if c := scanCheckHouse(now, info.Saved, info, h); !c.OK {
				r.Notes = append(r.Notes, fmt.Sprintf("buy prices on %d from the collector (%s): the \"(Booty Bay)\" list's caps hold the buys to the limits", h, c.Detail))
				continue
			}
		}
		scans[h], infos[h] = scan, info
		if h == HouseAlliance {
			r.Scan = info
		}
		r.Notes = append(r.Notes, fmt.Sprintf("buy prices on %d checked against Auctionator's %s scan of %s (file saved %s, %s ago)",
			h, info.Realm, info.NewestDate, info.Saved.In(pacific).Format("Jan 2 3:04pm"), dur(now.Sub(info.Saved).Round(time.Minute))))
	}

	live, lerr := readLiveCopies(now, ids)
	if lerr != nil {
		r.Notes = append(r.Notes, "collector's latest listings unreadable ("+lerr.Error()+"); picks not checked against them")
		live = nil
	} else {
		r.Notes = append(r.Notes, fmt.Sprintf("each pick checked against the collector's latest listings (110 %s, 116 %s): Auctionator keeps one entry per item a day, so a copy seen earlier today may have sold",
			orNone(live.Snapshot[HouseAlliance]), orNone(live.Snapshot[HouseBlackwater])))
	}

	held, hnote, err := heldListings()
	if err != nil {
		return nil, err
	}
	if hnote != "" {
		r.Notes = append(r.Notes, hnote+"; listed units come from Journalator only")
	}
	entries, jerr := readJournal(now.Add(-Lookback))
	if jerr != nil {
		r.Notes = append(r.Notes, "no Journalator data ("+jerr.Error()+"); own history and listed units unknown")
	}
	names := map[string]int{}
	for _, c := range cs {
		names[strings.ToLower(c.Name)] = c.ItemID
	}
	own := ownHistory(entries, names, now)
	if o.IntervalH != 8 {
		r.Notes = append(r.Notes, fmt.Sprintf("the model's sell chance is per 8h listing; deposits are at %dh", o.IntervalH))
	}

	best := map[int]*Pick{}
	var dropMethod []string // the method of each entry of r.Dropped, in order
	for _, c := range cs {
		buyHouse, sellHouse := gearRoute(c.Route)
		var mine []GearSale
		for _, s := range sales {
			if s.House == sellHouse && s.ItemID == c.ItemID && (c.HistSource != "variant" || s.Bonus == c.Bonus) {
				mine = append(mine, s)
			}
		}
		listed := max(listedItem(own, c.ItemID, sellHouse), held[[2]int{c.ItemID, sellHouse}])
		key := strconv.Itoa(c.ItemID)
		if c.Bonus != 0 {
			key += ":" + strconv.Itoa(c.Bonus)
		}
		pick, detail, drop := evalGear(c, gearParams{buyHouse, sellHouse, o.IntervalH}, mine, scans[buyHouse], infos[buyHouse], own[key].SellThrough(sellHouse), listed)
		if pick != nil {
			if why := liveDrop(live, buyHouse, key, pick.BuyLimit); why != "" {
				name := c.Name
				if c.Bonus != 0 {
					name += " " + c.Suffix
				}
				pick, drop = nil, &Dropped{ItemID: c.ItemID, Name: name + " (" + c.Route + ")", Reason: why, WindowBuys: int64(c.StrictSales)}
			}
		}
		if pick == nil {
			r.Dropped = append(r.Dropped, *drop)
			dropMethod = append(dropMethod, gearMethod(c))
			continue
		}
		if b := best[c.ItemID]; b != nil && b.ExpectedUnit >= pick.ExpectedUnit {
			continue
		}
		best[c.ItemID] = pick
		r.Details[pick.Key] = detail
	}
	for _, p := range best {
		r.Picks = append(r.Picks, p)
	}
	for k := range r.Details {
		keep := false
		for _, p := range r.Picks {
			keep = keep || p.Key == k
		}
		if !keep {
			delete(r.Details, k)
		}
	}
	sort.SliceStable(r.Picks, func(i, j int) bool { return r.Picks[i].ExpectedUnit > r.Picks[j].ExpectedUnit })
	res := splitGear(r, dropMethod)
	for _, m := range res {
		m.Candidates = 0
	}
	for _, c := range cs {
		res[gearMethod(c)].Candidates++
	}
	return res, nil
}

// isHighEnd: every epic, and rares or items of unknown quality requiring
// level HighEndReq or more (engineering items, with no required level, by
// item level HighEndIlvl). Pre-raid and end-game gear, bought by players
// filling end-game slots rather than levelling; its stakes are larger, so
// it is its own method (doc: "Gear demand", high-end gear).
func isHighEnd(c GearCand) bool {
	switch c.Quality {
	case "EPIC", "LEGENDARY":
		return true
	case "RARE", "":
		if c.Req > 0 {
			return c.Req >= HighEndReq
		}
		return c.Ilvl >= HighEndIlvl
	}
	return false
}

// gearMethod is the method a gear candidate belongs to.
func gearMethod(c GearCand) string {
	if isHighEnd(c) {
		return "highend"
	}
	return "gear"
}

// splitGear turns the screen's one report into one per method: picks by
// their Method, drops by dropMethod (one per r.Dropped entry; nil: none).
func splitGear(r *MethodReport, dropMethod []string) map[string]*MethodReport {
	out := map[string]*MethodReport{}
	for _, m := range []string{"gear", "highend"} {
		cp := *r
		cp.Method = m
		cp.Picks, cp.Dropped, cp.Details = []*Pick{}, []Dropped{}, map[string]any{}
		for _, p := range r.Picks {
			if p.Method == m {
				cp.Picks = append(cp.Picks, p)
				if d, ok := r.Details[p.Key]; ok {
					cp.Details[p.Key] = d
				}
			}
		}
		for i, d := range r.Dropped {
			if i < len(dropMethod) && dropMethod[i] == m {
				cp.Dropped = append(cp.Dropped, d)
			}
		}
		sort.SliceStable(cp.Dropped, func(i, j int) bool { return cp.Dropped[i].WindowBuys > cp.Dropped[j].WindowBuys })
		out[m] = &cp
	}
	return out
}

type gearParams struct {
	Buy, Sell, IntervalH int
}

// evalGear applies the rules to one model candidate. sales are the model's
// strict sales behind its history; scan is nil when there was none.
func evalGear(c GearCand, p gearParams, sales []GearSale, scan []ScanPrice, info *ScanInfo, ost OwnSellThrough, listed int) (*Pick, *GearDetail, *Dropped) {
	name := c.Name
	if c.Bonus != 0 {
		name += " " + c.Suffix
	}
	drop := func(reason string) (*Pick, *GearDetail, *Dropped) {
		return nil, nil, &Dropped{ItemID: c.ItemID, Name: name + " (" + c.Route + ")", Reason: reason, WindowBuys: int64(c.StrictSales)}
	}
	ct := cut(p.Sell)
	flags := []string{}
	if c.HistSource != "variant" {
		flags = append(flags, "history pooled over the item's suffixes")
	}
	if why := lowQualityGear(c.Quality); why != "" {
		return drop(why)
	}
	if listed > 0 {
		return drop(fmt.Sprintf("already listed (%d)", listed))
	}

	// Sales: drop the ones that look like cancels.
	d := &GearDetail{Route: c.Route, Bonus: c.Bonus, Suffix: c.Suffix, ModelBuy: int64(c.Buy), ModelPSell8h: round2(c.PSell),
		HistSource: c.HistSource, StrictSales: c.StrictSales, TopSpec: c.TopSpec, Req: c.Req, DepositEst: c.DepositEst,
		ListedNow: c.NNowDest, SaleMin: int64(c.SaleMin), SaleMed: int64(c.SaleMed), SaleMax: int64(c.SaleMax)}
	var genuine []int64
	for _, s := range sales {
		if s.CheaperNow || s.CheaperAfter {
			d.NotCheapest++
		}
		if s.SameSeller {
			d.SameSeller++
		}
		if s.genuine() {
			genuine = append(genuine, s.UnitPrice)
		}
	}
	d.Genuine = len(genuine)
	for _, x := range genuine {
		d.Genuines = append(d.Genuines, money(x))
	}
	minGenuine := GearMinGenuine116
	if p.Sell == HouseAlliance {
		minGenuine = GearMinGenuine110
	}
	if len(sales) > 0 && d.Genuine < minGenuine {
		why := fmt.Sprintf("%d of %d sales look real", d.Genuine, len(sales))
		if d.SameSeller > 0 {
			why += fmt.Sprintf(" (%d match one seller's other copies at the same price ending)", d.SameSeller)
		}
		if d.NotCheapest > 0 {
			why += fmt.Sprintf(" (%d had a cheaper copy listed or soon after)", d.NotCheapest)
		}
		return drop(why)
	}
	if d.SameSeller > 0 {
		flags = append(flags, fmt.Sprintf("%d sales match one seller's reposts", d.SameSeller))
	}
	list := int64(math.Round(c.List))
	if c.HistSource == "variant" && len(genuine) > 0 {
		// Price only from the real sales.
		sort.Slice(genuine, func(i, j int) bool { return genuine[i] < genuine[j] })
		d.SaleMin, d.SaleMax = genuine[0], genuine[len(genuine)-1]
		d.SaleMed = genuine[len(genuine)/2]
		if len(genuine)%2 == 0 {
			d.SaleMed = (genuine[len(genuine)/2-1] + genuine[len(genuine)/2]) / 2
		}
		if list > d.SaleMax {
			list = d.SaleMax
			flags = append(flags, "list capped at the highest real sale")
		}
	}

	buy := int64(math.Round(c.Buy))
	netAt := func(l int64) int64 { return int64(math.Floor(float64(l)*(1-ct))) - buy }
	if netAt(list) < MinNetSale && d.SaleMed > list && d.SaleMed <= d.SaleMax && netAt(d.SaleMed) >= MinNetSale {
		list = d.SaleMed
		flags = append(flags, "listed at the median sale")
	}
	if c.PeerFair > 0 {
		if float64(list) > GearMaxOverPeer*c.PeerFair {
			return drop(fmt.Sprintf("list %s is over %g× the peer price %s (%s)", money(list), GearMaxOverPeer, money(int64(c.PeerFair)), peerLevelName(c.PeerLevel)))
		}
		flags = append(flags, fmt.Sprintf("peer price %s (%s)", money(int64(c.PeerFair)), peerLevelName(c.PeerLevel)))
		if c.PeerDropped > 0 {
			flags = append(flags, fmt.Sprintf("%d one-off sales far above similar gear left out", c.PeerDropped))
		}
	}
	if c.NetFair > 0 {
		if float64(list) > GearMaxOverNet*c.NetFair {
			return drop(fmt.Sprintf("list %s is over %g× the network price %s", money(list), GearMaxOverNet, money(int64(c.NetFair))))
		}
		flags = append(flags, fmt.Sprintf("network price %s", money(int64(c.NetFair))))
	}
	net := netAt(list)
	if net < MinNetSale {
		return drop(fmt.Sprintf("net %s under %s (buy %s, list %s)", money(net), money(MinNetSale), money(buy), money(list)))
	}
	vendor := int64(math.Round(c.Deposit / depositRate(p.Sell, 8)))
	dep := depositFor(vendor, p.Sell, p.IntervalH)
	if c.DepositEst {
		flags = append(flags, "deposit estimated")
	}
	be := breakEven(dep, net)
	n := listingsIn(max(HorizonH, p.IntervalH), p.IntervalH)
	if float64(int64(n)*dep) > GearMaxDeposits*float64(net) {
		return drop(fmt.Sprintf("%d deposits of %s over the %dh horizon are over %s of the net %s", n, money(dep), max(HorizonH, p.IntervalH), pct(GearMaxDeposits), money(net)))
	}

	// The chance to sell in one listing: the XGBoost sell model's p at the
	// list price, recalibrated on past candidates, or with
	// WOW_TRADE_GEAR_SELL=market the key's own record at the destination (8h
	// sales ÷ new listings over the model's window) scaled by the share of
	// its sales that look real, capped; then scaled to the interval. The user's own sell-through overrides either when it counts.
	pMkt, src := c.Emp8h, "market"
	if c.HasXgb {
		pMkt, src = xgbPAt(c, float64(list)), gearSellModel()
		if float64(list) > c.XgbMedPrice*1.01 {
			flags = append(flags, fmt.Sprintf("%s p is at %s at most, listed higher", src, money(int64(c.XgbMedPrice))))
		}
	} else {
		if len(sales) > 0 {
			pMkt *= float64(d.Genuine) / float64(len(sales))
		}
		pMkt = math.Min(pMkt, GearMaxPSell)
	}
	pMkt = 1 - math.Pow(1-ownCopyP(pMkt), float64(p.IntervalH)/8)
	probe := &Pick{PSell: round2(pMkt), PSellSource: src}
	ownEvidence(probe, ost)
	ps := probe.PSell
	pSold, _ := horizonOutcome(ps, n)

	listNet := int64(math.Floor(float64(list) * (1 - ct)))
	limit := gearBuyLimit(listNet, dep, ps, n)
	if limit < buy {
		return drop(fmt.Sprintf("buy %s over the limit %s (sell chance %s per listing, %s within %d)", money(buy), money(max(limit, 0)), pct(ps), pct(pSold), n))
	}

	// The exact suffix in the latest scan of the buy house.
	cost := buy
	if info != nil {
		sp := scanMatch(scan, c)
		switch {
		case sp == nil || sp.LastMin == nil:
			return drop("not in the Auctionator scan")
		case sp.LastSeenDay < info.NewestDay:
			return drop(fmt.Sprintf("not seen in the latest scan (%s); last seen %s", info.NewestDate, sp.LastSeenDate))
		case *sp.LastMin > limit:
			return drop(fmt.Sprintf("scan price %s over the buy limit %s (model bought at %s)", money(*sp.LastMin), money(limit), money(buy)))
		}
		d.ScanKey, d.ScanPrice = sp.Key, sp.LastMin
		cost = *sp.LastMin
		net = listNet - cost
		be = breakEven(dep, net)
	} else if p.Buy == HouseBlackwater {
		flags = append(flags, "bought at Booty Bay at the end of the loop, on the cap; listed on 110 the next loop")
	} else {
		flags = append(flags, "buy price unchecked")
	}

	key := strconv.Itoa(c.ItemID)
	if c.Bonus != 0 {
		key += ":" + strconv.Itoa(c.Bonus)
	}
	pick := &Pick{
		Method: gearMethod(c), ItemID: c.ItemID, Key: key, Name: name,
		BuyHouse: p.Buy, SellHouse: p.Sell, BuyLimit: limit, Qty: 1, Cost: cost,
		ListPrice: list, NetUnit: net, TotalNet: net, ROI: round3(float64(net) / float64(cost)),
		DepositUnit: dep, BreakEven: round3(be), Flags: flags,
		ladder: []Level{{Price: cost, Qty: 1}}, cut: ct,
		Evidence: Evidence{
			Buys: int64(d.Genuine), Fills: c.StrictSales, FloorMin: d.SaleMin, FloorMax: d.SaleMax,
			Cap: 1, Listed: listed,
		},
	}
	pick.PSell, pick.PSellSource = round2(pMkt), src
	ownEvidence(pick, ost)
	if p.Buy == HouseBlackwater {
		pick.WaitH = p.IntervalH // held until the next loop reaches Stormwind
	}
	pick.Listings = n
	pSold, _ = horizonOutcome(pick.PSell, n)
	pick.PSellHorizon = round2(pSold)
	pick.ExpectedUnit = int64(math.Round(expectedUnit(pick.PSell, n, net, dep)))
	if e := float64(pick.ExpectedUnit) / float64(cost+dep); e < GearMinExpected {
		return drop(fmt.Sprintf("expected %s over %d listings is %s of the %s at stake, under %s", money(pick.ExpectedUnit), n, pct(e), money(cost+dep), pct(GearMinExpected)))
	}
	switch {
	case c.HistSource == "variant" && d.Genuine >= 5 && be <= 0.10 && d.SameSeller == 0 && info != nil &&
		(!ost.Enough() || ost.Rate() >= 0.25) && !c.DepositEst:
		pick.Tier = "balanced"
	default:
		pick.Tier = "high"
	}
	return pick, d, nil
}

// gearBuyLimit is the most to pay for one gear unit that nets listNet after
// the cut if sold, with deposit dep per listing and chance p of selling in
// each of n listings: the net still MinNetSale and the n deposits at most
// GearMaxDeposits of it, ROI MinROI, and the expected profit over the
// listings still GearMinExpected of the gold at stake (buy + deposit).
func gearBuyLimit(listNet, dep int64, p float64, n int) int64 {
	pSold, fails := horizonOutcome(p, n)
	needNet := math.Max(float64(MinNetSale), float64(int64(n)*dep)/GearMaxDeposits)
	limit := min(listNet-int64(math.Ceil(needNet)), int64(math.Floor(float64(listNet)/(1+MinROI))))
	if pSold > 0 {
		e := (pSold*float64(listNet) - fails*float64(dep) - GearMinExpected*float64(dep)) / (pSold + GearMinExpected)
		limit = min(limit, int64(math.Floor(e)))
	}
	return limit
}

// scanMatch finds a candidate's exact item and suffix among the scan's lines:
// by suffix name (how Auctionator keys a listing it sees), else by the bonus
// id's index. Some names have two indices ("of Intellect" is 1 and 14), and
// Auctionator picks one per session, so both keys hold the suffix: take the
// one seen last, then the bonus id's own index, then the higher price.
func scanMatch(scan []ScanPrice, c GearCand) *ScanPrice {
	var hit *ScanPrice
	own := suffixBonusIndex[c.Bonus]
	price := func(s *ScanPrice) int64 {
		if s.LastMin == nil {
			return -1
		}
		return *s.LastMin
	}
	better := func(s *ScanPrice) {
		switch {
		case hit == nil || s.LastSeenDay > hit.LastSeenDay:
			hit = s
		case s.LastSeenDay < hit.LastSeenDay:
		case (s.SuffixIndex == own) != (hit.SuffixIndex == own):
			if s.SuffixIndex == own {
				hit = s
			}
		case price(s) > price(hit):
			hit = s
		}
	}
	for i := range scan {
		s := &scan[i]
		if s.ItemID != c.ItemID {
			continue
		}
		if c.Bonus == 0 {
			if s.Key == strconv.Itoa(c.ItemID) {
				better(s)
			}
			continue
		}
		if s.Suffix != "" && s.Suffix == c.Suffix {
			better(s)
		}
	}
	if hit != nil || c.Bonus == 0 {
		return hit
	}
	if idx, ok := suffixBonusIndex[c.Bonus]; ok {
		for i := range scan {
			if scan[i].ItemID == c.ItemID && scan[i].SuffixIndex == idx {
				better(&scan[i])
			}
		}
	}
	return hit
}

// refreshGearModel refreshes the gear model's inputs and runs it into
// <gearDir>/out over the GearWindow before now.
func refreshGearModel(now time.Time) ([]GearInput, string, error) {
	g := gearDir()
	inputs, err := prepareGearInputs(g)
	if err != nil {
		return inputs, "", err
	}
	since := now.Add(-GearWindow).UTC().Truncate(time.Hour)
	split := since.Add(time.Duration(float64(now.Sub(since)) * GearSplitShare)).Truncate(time.Hour)
	if err := runGearModel(g, filepath.Join(g, "out"), since, split); err != nil {
		return inputs, "", err
	}
	note := fmt.Sprintf("gear model on data since %s, trained before %s",
		since.Format("2006-01-02 15:04"), split.Format("2006-01-02 15:04"))
	if t := trainingNote(filepath.Join(g, "out", "training.json")); t != "" {
		note += "; " + t
	}
	return inputs, note, nil
}

// trainingNote says how the gear model's networks were trained, from its
// training.json (name -> mode warm|fresh, why, start): "networks warm-started
// from <time>", with any trained fresh and why. "" when the file is missing.
func trainingNote(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var rep map[string]struct {
		Mode  string `json:"mode"`
		Why   string `json:"why"`
		Start string `json:"start"`
	}
	if json.Unmarshal(b, &rep) != nil || len(rep) == 0 {
		return ""
	}
	names := make([]string, 0, len(rep))
	for n := range rep {
		names = append(names, n)
	}
	sort.Strings(names)
	var warm, fresh []string
	starts := map[string]bool{}
	for _, n := range names {
		e := rep[n]
		if e.Mode == "warm" {
			warm = append(warm, n)
			if t, err := time.Parse("2006-01-02 15:04:05-07:00", e.Start); err == nil {
				starts[t.UTC().Format("2006-01-02 15:04")+" UTC"] = true
			} else {
				starts[e.Start] = true
			}
		} else {
			fresh = append(fresh, fmt.Sprintf("%s (%s)", n, e.Why))
		}
	}
	var parts []string
	if len(warm) > 0 {
		from := make([]string, 0, len(starts))
		for s := range starts {
			from = append(from, s)
		}
		sort.Strings(from)
		parts = append(parts, fmt.Sprintf("%d networks warm-started from %s", len(warm), strings.Join(from, ", ")))
	}
	if len(fresh) > 0 {
		parts = append(parts, "trained fresh: "+strings.Join(fresh, ", "))
	}
	return strings.Join(parts, "; ")
}

// gearOutputReusable: the gear model's file in <gearDir>/out is younger than
// maxAge and came from the sell model in use (a missing record is "market").
func gearOutputReusable(now time.Time, file string, maxAge time.Duration) bool {
	st, err := os.Stat(filepath.Join(gearDir(), "out", file))
	if err != nil || now.Sub(st.ModTime()) >= maxAge {
		return false
	}
	m := "market"
	if b, rerr := os.ReadFile(filepath.Join(gearDir(), "out", "sell_model.txt")); rerr == nil {
		m = strings.TrimSpace(string(b))
	}
	return m == gearSellModel()
}

// prepareGearInputs refreshes what can be refreshed and checks the rest.
//
//	regenerated each run: cheapupgrades-weights.json and gq_item_stats.jsonl,
//	  gq_item_rolls.jsonl (from the installed CheapUpgrades and GearQuest
//	  addons), gear_items, gear_sources and gq_item_rolls Parquet (inputs.sql
//	  on ~/wow-ah and ~/wow-gamedata)
//	exported each run: itemdata/ (wow-addons item-data export)
//	copied, never regenerated: suffix_stats.parquet (built from Wowhead
//	  tooltips; gear-model README, "Random suffixes")
//
// A refresh that fails keeps the earlier file, with a note; a missing file
// that can't be made is an error.
func prepareGearInputs(g string) ([]GearInput, error) {
	if err := os.MkdirAll(g, 0o755); err != nil {
		return nil, err
	}
	var ins []GearInput
	addons := filepath.Join(wowDir(), "Interface", "AddOns")
	refresh := func(how string, files []string, run func(tmp []string) error) error {
		tmp := make([]string, len(files))
		for i, f := range files {
			tmp[i] = filepath.Join(g, f+".new")
		}
		err := run(tmp)
		if err == nil {
			for i, f := range files {
				if st, serr := os.Stat(tmp[i]); serr == nil && st.IsDir() {
					os.RemoveAll(filepath.Join(g, f)) // rename does not replace a directory
				}
				if err = os.Rename(tmp[i], filepath.Join(g, f)); err != nil {
					break
				}
			}
		}
		for i, f := range files {
			os.RemoveAll(tmp[i])
			in := GearInput{File: f, How: how}
			if err != nil {
				if _, serr := os.Stat(filepath.Join(g, f)); serr != nil {
					return fmt.Errorf("gear input %s: could not make it (%v) and there is no earlier copy in %s", f, err, g)
				}
				in.How, in.Note = "kept", "refresh failed: "+err.Error()
			}
			ins = append(ins, in)
		}
		return nil
	}
	if err := refresh("regenerated", []string{"cheapupgrades-weights.json"}, func(t []string) error {
		return runTool("gear-model-cheapupgrades", filepath.Join(addons, "CheapUpgrades"), t[0])
	}); err != nil {
		return ins, err
	}
	if err := refresh("regenerated", []string{"gq_item_stats.jsonl", "gq_item_rolls.jsonl"}, func(t []string) error {
		return runTool("gear-model-gearquest", filepath.Join(addons, "GearQuestForever_ItemStats", "Data.ItemStats.generated.lua"), t[0], t[1])
	}); err != nil {
		return ins, err
	}
	if err := refresh("exported", []string{"itemdata"}, func(t []string) error {
		return runTool("wow-addons", "item-data", "export", t[0])
	}); err != nil {
		return ins, err
	}
	// inputs.sql writes into the directory it is given; give it a scratch one.
	pq := []string{"gear_items.parquet", "gear_sources.parquet", "gq_item_rolls.parquet"}
	if err := refresh("regenerated", pq, func(t []string) error {
		dir, err := os.MkdirTemp(g, "inputs-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		for _, f := range []string{"gq_item_stats.jsonl", "gq_item_rolls.jsonl"} {
			if err := os.Symlink(filepath.Join(g, f), filepath.Join(dir, f)); err != nil {
				return err
			}
		}
		if err := runTool("gear-model-inputs", dir); err != nil {
			return err
		}
		for i, f := range pq {
			if err := os.Rename(filepath.Join(dir, f), t[i]); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return ins, err
	}
	f := "suffix_stats.parquet"
	st, err := os.Stat(filepath.Join(g, f))
	if err != nil {
		return ins, fmt.Errorf("gear input %s is missing from %s: it is built from Wowhead tooltips and never regenerated here; "+
			"copy it from an earlier gear directory or rebuild it (packages/wow-ah/gear-model/README.md, \"Random suffixes\")", f, g)
	}
	ins = append(ins, GearInput{File: f, How: "copied", Note: "built " + st.ModTime().UTC().Format("2006-01-02") + "; rebuild after a patch (gear-model README, \"Random suffixes\")"})
	return ins, nil
}

// runTool runs a command, its output to stderr; the error carries its last
// line of output.
func runTool(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Env = append(os.Environ(), "WOWAH_ROOT="+wowahRoot(), "WOWGD_ROOT="+wowgdRoot())
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	if err := cmd.Run(); err != nil {
		lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
		return fmt.Errorf("%s: %v: %s", name, err, lines[len(lines)-1])
	}
	return nil
}

func runGearModel(g, out string, since, split time.Time) error {
	if err := os.RemoveAll(out); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "running the gear model (about a minute) into %s\n", out)
	args := []string{"--gear-dir", g, "--out", out,
		"--wowah-root", wowahRoot(), "--wowgd-root", wowgdRoot(),
		"--since", since.Format("2006-01-02 15:04:05+00"), "--split", split.Format("2006-01-02 15:04:05+00"),
		"--sell-model", gearSellModel()}
	if GearFresh {
		args = append(args, "--fresh")
	}
	cmd := exec.Command("gear-model", args...)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("gear model: %v", err)
	}
	return nil
}

func readCandidates(path string) ([]GearCand, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return parseCandidates(f)
}

func parseCandidates(r io.Reader) ([]GearCand, error) {
	cr := csv.NewReader(r)
	head, err := cr.Read()
	if errors.Is(err, io.EOF) {
		return nil, nil // the model writes nothing when there are no candidates
	}
	if err != nil {
		return nil, err
	}
	col := map[string]int{}
	for i, h := range head {
		col[h] = i
	}
	for _, need := range []string{"route", "item_id", "bonus", "name", "buy", "list_price", "deposit", "p_sell_8h", "strict_sales", "hist_source"} {
		if _, ok := col[need]; !ok {
			return nil, fmt.Errorf("candidates_all.csv: no column %q", need)
		}
	}
	var out []GearCand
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
		in := func(k string) int { return int(fl(k)) }
		out = append(out, GearCand{
			Route: s("route"), ItemID: in("item_id"), Bonus: in("bonus"), Name: s("name"), Suffix: s("suffix"),
			HistSource: s("hist_source"), TopSpec: s("top_spec"), Req: in("req"), Ilvl: in("ilvl"),
			Quality: strings.ToUpper(strings.TrimSpace(s("quality"))),
			Buy:     fl("buy"), List: fl("list_price"), Net: fl("net"), Deposit: fl("deposit"),
			DepositEst: strings.EqualFold(s("deposit_est"), "true"),
			PSell:      fl("p_sell_8h"), BreakEven: fl("break_even"), ExpProfit: fl("exp_profit"), Emp8h: fl("emp_8h"),
			StrictSales: in("strict_sales"), Sales8h: in("sales_8h"), NewListings: in("new_listings"),
			SaleMin: fl("sale_min"), SaleP25: fl("sale_p25"), SaleMed: fl("sale_med"), SaleMax: fl("sale_max"),
			NNowDest: in("n_now_dest"),
		})
		if s("peer_fair") != "" {
			last := &out[len(out)-1]
			last.PeerFair, last.PeerLevel, last.PeerNKey, last.PeerDropped = fl("peer_fair"), in("peer_level"), in("peer_n_key"), in("peer_dropped")
		}
		if s("net_fair") != "" {
			out[len(out)-1].NetFair = fl("net_fair")
		}
		if _, ok := col["xgb_p_sell_8h"]; ok {
			out[len(out)-1].XgbP, out[len(out)-1].HasXgb = fl("xgb_p_sell_8h"), true
			out[len(out)-1].XgbPMed, out[len(out)-1].XgbMedPrice = fl("xgb_p_sell_8h_med"), fl("xgb_med_price")
		}
	}
	return out, nil
}

// runSQLOnDB is runSQL with a database file attached read-only as w.
func runSQLOnDB(db, file string, vars map[string]any, out any) error {
	body, err := sqlFiles.ReadFile("sql/" + file)
	if err != nil {
		return err
	}
	var script bytes.Buffer
	fmt.Fprintf(&script, "ATTACH %s AS w (READ_ONLY);\n", sqlValue(db))
	names := make([]string, 0, len(vars))
	for k := range vars {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		fmt.Fprintf(&script, "SET VARIABLE %s = %s;\n", k, sqlValue(vars[k]))
	}
	script.Write(body)
	cmd := exec.Command("duckdb", "-json", "-bail", ":memory:")
	cmd.Stdin = &script
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("duckdb %s: %v: %s", file, err, strings.TrimSpace(stderr.String()))
	}
	raw := bytes.TrimSpace(stdout.Bytes())
	if len(raw) == 0 {
		raw = []byte("[]")
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("duckdb %s: decoding output: %v", file, err)
	}
	return nil
}

// writeGearScreen is plan's section on the gear screen: every pick with its
// evidence, and what the rules dropped.
func writeGearScreen(w io.Writer, r *MethodReport) {
	title, what := "Gear screen", "levelling and other gear"
	if r.Method == "highend" {
		title, what = "High-end gear screen", "epics, and rares from level 45"
	}
	src := "the deep sell model at the list price"
	switch gearSellModel() {
	case "market":
		src = "the item's own sales on the destination"
	case "xgb":
		src = "the XGBoost sell model at the list price"
	}
	fmt.Fprintf(w, "## %s\n\nOne unit per item (%s); p per listing from %s, expected profit over the %dh horizon. %d model candidates, %d picks.\n\n",
		title, what, src, max(HorizonH, r.IntervalH), r.Candidates, len(r.Picks))
	inputs := 0
	for _, in := range r.Inputs {
		if in.How == "kept" || in.How == "copied" {
			fmt.Fprintf(w, "- Input %s: %s (%s)\n", in.File, in.How, in.Note)
			inputs++
		}
	}
	if inputs > 0 {
		fmt.Fprintln(w)
	}
	if len(r.Picks) == 0 {
		fmt.Fprintln(w, "Nothing qualifies.")
		fmt.Fprintln(w)
	} else {
		fmt.Fprintln(w, "| Item | Route | Tier | Buy ≤ | Buy now | List | Net if sold | ROI if sold | Deposit | p sell | Break-even | Exp. profit | Exp. ROI | Evidence |")
		fmt.Fprintln(w, "|---|---|---|---|---|---|---|---|---|---|---|---|---|---|")
		var cost, net, exp int64
		for _, p := range r.Picks {
			d := r.Details[p.Key].(*GearDetail)
			now := money(p.Cost)
			if d.ScanPrice == nil {
				now += " (model)"
			}
			fmt.Fprintf(w, "| %s (%s) | %d→%d | %s | %s | %s | %s | %s | %s | %s | %s (%s) | %s | %s | %s | %s |\n",
				p.Name, p.Key, p.BuyHouse, p.SellHouse, p.Tier, money(p.BuyLimit), now, money(p.ListPrice), money(p.NetUnit),
				pct(p.ROI), money(p.DepositUnit), pct(p.PSell), p.PSellSource, pct(p.BreakEven), money(p.ExpectedUnit),
				pct(float64(p.ExpectedUnit)/float64(p.Cost)), gearEvidence(p, d))
			cost += p.Cost
			net += p.NetUnit
			exp += p.ExpectedUnit
		}
		fmt.Fprintf(w, "| **Total** | | | | **%s** | | **%s** | **%s** | | | | **%s** | **%s** | |\n\n",
			money(cost), money(net), pct(float64(net)/float64(max(cost, 1))), money(exp), pct(float64(exp)/float64(max(cost, 1))))
	}
	writeDropped(w, r.Dropped, "model sales")
}

func gearEvidence(p *Pick, d *GearDetail) string {
	parts := []string{fmt.Sprintf("%d of %d sales real", d.Genuine, d.StrictSales)}
	if d.HistSource != "variant" {
		parts[0] += " (" + d.HistSource + ")"
	}
	parts = append(parts, fmt.Sprintf("sold %s / %s / %s", money(d.SaleMin), money(d.SaleMed), money(d.SaleMax)),
		fmt.Sprintf("%d listed now", d.ListedNow), fmt.Sprintf("model p %s", pct(d.ModelPSell8h)))
	if p.Evidence.OwnResolved > 0 {
		parts = append(parts, fmt.Sprintf("own %d/%d sold", p.Evidence.OwnSold, p.Evidence.OwnResolved))
	}
	if d.TopSpec != "" {
		parts = append(parts, "for "+d.TopSpec)
	}
	parts = append(parts, p.Flags...)
	return strings.Join(parts, "; ")
}

// gearRoute is a candidate route's buy and sell houses: 110->116 (the
// default), 110->110 (resale) or 116->110 (bought at Booty Bay).
func gearRoute(route string) (buy, sell int) {
	switch route {
	case "110->110":
		return HouseAlliance, HouseAlliance
	case "116->110":
		return HouseBlackwater, HouseAlliance
	}
	return HouseAlliance, HouseBlackwater
}

// LiveCopies is the cheapest copy per house and item key ("<id>" for an
// item with no bonus ids, "<id>:<bonus>" for each bonus id it carries) on
// each house's latest collector snapshot, with that snapshot's time.
type LiveCopies struct {
	Price    map[int]map[string]int64
	Snapshot map[int]string
}

// readLiveCopies runs sql/live_copies.sql for the item ids.
func readLiveCopies(now time.Time, ids []int) (*LiveCopies, error) {
	var rows []struct {
		House      int    `json:"house"`
		ItemID     int    `json:"item_id"`
		BonusLists []int  `json:"bonus_lists"`
		Price      int64  `json:"price"`
		Snapshot   string `json:"snapshot"`
	}
	if err := runSQL("live_copies.sql", map[string]any{
		"wowah_root": wowahRoot(), "ids": ids, "since": now.Add(-FreshCollector),
	}, &rows); err != nil {
		return nil, err
	}
	lc := &LiveCopies{Price: map[int]map[string]int64{}, Snapshot: map[int]string{}}
	for _, r := range rows {
		if lc.Price[r.House] == nil {
			lc.Price[r.House] = map[string]int64{}
		}
		lc.Snapshot[r.House] = r.Snapshot
		if r.ItemID == 0 {
			continue // the house's snapshot line
		}
		keys := []string{strconv.Itoa(r.ItemID)}
		if len(r.BonusLists) > 0 {
			keys = keys[:0]
			for _, b := range r.BonusLists {
				keys = append(keys, strconv.Itoa(r.ItemID)+":"+strconv.Itoa(b))
			}
		}
		for _, k := range keys {
			if p, ok := lc.Price[r.House][k]; !ok || r.Price < p {
				lc.Price[r.House][k] = r.Price
			}
		}
	}
	return lc, nil
}

// liveDrop is why a one-copy pick bought on house is dropped by the
// collector's latest snapshot, "" when it stays: the exact copy must still
// be listed there at or under the buy limit. Auctionator keeps one entry
// per item a day, so a copy an earlier scan saw today stays in the scan
// after it sold (Infiltrator Boots of the Monkey, 2026-12-05).
func liveDrop(lc *LiveCopies, house int, key string, limit int64) string {
	if lc == nil || lc.Snapshot[house] == "" {
		return "" // no snapshot of the house to check against
	}
	p, ok := lc.Price[house][key]
	switch {
	case !ok:
		return fmt.Sprintf("not in the collector's latest snapshot of %d%s (sold since the scan that saw it)", house, lc.at(house))
	case p > limit:
		return fmt.Sprintf("cheapest copy in the collector's latest snapshot of %d%s is %s, over the buy limit %s", house, lc.at(house), money(p), money(limit))
	}
	return ""
}

func (lc *LiveCopies) at(house int) string {
	if s := lc.Snapshot[house]; s != "" {
		return " (" + s + ")"
	}
	return ""
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// peerLevelName says which gear set a candidate's peer price.
func peerLevelName(l int) string {
	switch l {
	case 0:
		return "the item's suffixes"
	case 1:
		return "same slot, type, quality, level and suffix"
	case 2:
		return "same slot, type, quality and level"
	case 3:
		return "same slot, quality and level band"
	}
	return "own sales only"
}

// lowQualityGear is why the gear screen and the bargain table skip a grey
// or white item, "" for any other. Grey gear is vendor trash and starter
// gear (the user's rule, 2026-12-06): its few sales are one-offs, not
// demand. White gear is mostly merchant stock, so its price can't hold over
// the vendor's, and stock from the other faction's merchants is carried
// over through Booty Bay by any reseller (the user's rule, 2026-12-08):
// Buckled Harness, 14s 22c at two Horde vendors, walked down on 110 from
// 100g to 2g 89s in five days, its vanishes mostly reposts, and the screen
// picked it at 4g. White gear had made about 51s over 3 lots against 139g
// for green.
func lowQualityGear(quality string) string {
	switch quality {
	case "POOR":
		return "poor quality"
	case "COMMON":
		return "common (white) quality"
	}
	return ""
}
