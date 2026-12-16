package main

import (
	"fmt"
	"math/big"
	"net/url"
	"strings"
)

// Statement is one statement as the page lays it out.
type Statement struct {
	ID, Title, Basis string
	Units            string // "Amounts in gold", or what the ratios are in
	Columns          []Period
	ShowTotal        bool
	Rows             []Row
}

// Row is a line of a statement. Kind: line, head, sub, total, pct, memo.
type Row struct {
	Label string
	Kind  string
	Cells []Cell
	Total Cell
}

// Cell is a formatted amount, linked to the transactions behind it.
type Cell struct {
	Text string
	Href string
	Neg  bool
}

// rowSpec says how to compute a row for each period.
type rowSpec struct {
	label string
	kind  string // default "line"
	v     func(p Period) int64
	line  Line                 // drill-down, when the row is one line's flow
	of    func(p Period) int64 // pct rows: v / of
	// Balance rows have no total column; pick sets a total that is not the
	// sum of the periods.
	noTotal bool
	pick    func(ps []Period) int64
	// optional rows are left out when zero in every period.
	optional bool
	// ratio rows: the value for a period and for all of them together (ok
	// false: no figure), shown with unit "%", "x" or "days".
	ratio      func(p Period) (float64, bool)
	ratioTotal func(ps []Period) (float64, bool)
	unit       string
	// traded: a ratio of trading (returns, turnover), shown only for periods
	// with revenue or cost of goods sold; a quiet period gets a dash, not 0.
	traded bool
}

func flow(ls ...Line) func(Period) int64 { return func(p Period) int64 { return p.Flow.sum(ls...) } }
func closing(ls ...Line) func(Period) int64 {
	return func(p Period) int64 { return p.Close.sum(ls...) }
}

var (
	revenue   = flow(Sales, Vendor)
	gross     = flow(Sales, Vendor, COGS)
	opex      = flow(Cut, DepLost, DepUnrefund, Postage, Travel, SentAway, OtherExpense)
	operating = flow(Sales, Cut, Vendor, COGS, DepLost, DepUnrefund, Postage, Travel, SentAway, OtherExpense)
	netIncome = flow(incomeLines...)
	cashOps   = flow(CashSales, CashVendor, CashPurchases, CashDeposits, CashPostage, CashTravel, CashSent, CashReceipts, CashPayments)
	cashFin   = flow(CashOpening, CashContrib, CashDrawn)
)

func incomeSpec() []rowSpec {
	return []rowSpec{
		{label: "Revenue", kind: "head"},
		{label: "Auction sales", v: flow(Sales), line: Sales},
		{label: "Vendor sales", v: flow(Vendor), line: Vendor},
		{label: "Total revenue", kind: "sub", v: revenue},
		{label: "Cost of goods sold", v: flow(COGS), line: COGS},
		{label: "Gross profit", kind: "sub", v: gross},
		{label: "Gross margin", kind: "pct", v: gross, of: revenue},
		{label: "Operating expenses", kind: "head"},
		// The house's cut with the deposits not returned, in one line: the cut
		// alone (5% on a faction house, 15% on Blackwater) would state plainly
		// where the sales were made.
		{label: "Auction house fees", v: flow(feeLines...), line: Fees},
		{label: "Postage", v: flow(Postage), line: Postage},
		{label: "Travel and repairs", v: flow(Travel), line: Travel},
		{label: "Sent to other players", v: flow(SentAway), line: SentAway},
		{label: "Other expenses", v: flow(OtherExpense), line: OtherExpense, optional: true},
		{label: "Total operating expenses", kind: "sub", v: opex},
		{label: "Operating income", kind: "sub", v: operating},
		{label: "Other income", v: flow(OtherIncome), line: OtherIncome, optional: true},
		{label: "Net income", kind: "total", v: netIncome},
		{label: "Net margin", kind: "pct", v: netIncome, of: revenue},
	}
}

func balanceSpec() []rowSpec {
	return []rowSpec{
		{label: "Assets", kind: "head"},
		{label: "Gold", v: closing(Gold), line: Gold, noTotal: true},
		{label: "Inventory, at cost", v: closing(Inventory), line: Inventory, noTotal: true},
		{label: "Auction deposits", v: closing(Deposits), line: Deposits, noTotal: true},
		{label: "Other assets", v: closing(OtherAssets), line: OtherAssets, noTotal: true, optional: true},
		{label: "Total assets", kind: "total", v: closing(Gold, Inventory, Deposits, OtherAssets), noTotal: true},
		{label: "Liabilities", kind: "head", optional: true, v: closing(Liabilities)},
		{label: "Total liabilities", kind: "sub", v: closing(Liabilities), line: Liabilities, noTotal: true, optional: true},
		{label: "Owner's equity", kind: "head"},
		{label: "Opening capital", v: closing(Opening), line: Opening, noTotal: true},
		{label: "Owner contributions", v: closing(Contributed), line: Contributed, noTotal: true},
		{label: "Owner draws", v: func(p Period) int64 { return -p.Close[Drawn] }, line: Drawn, noTotal: true},
		{label: "Other equity", v: closing(OtherEquity), line: OtherEquity, noTotal: true, optional: true},
		{label: "Retained earnings", v: func(p Period) int64 { return p.Close.netIncome() }, noTotal: true},
		{label: "Total owner's equity", kind: "sub", v: func(p Period) int64 { return p.Close.equity() }, noTotal: true},
		{label: "Total liabilities and owner's equity", kind: "total",
			v: func(p Period) int64 { return p.Close[Liabilities] + p.Close.equity() }, noTotal: true},
		{label: "Memo: inventory at market value", kind: "memo", v: func(p Period) int64 { return p.Market }, noTotal: true},
	}
}

func cashSpec() []rowSpec {
	dInventory := func(p Period) int64 { return -((p.Close[Inventory] - p.Open[Inventory]) - p.Flow[OwnerStock]) }
	dDeposits := func(p Period) int64 { return -(p.Close[Deposits] - p.Open[Deposits]) }
	dOther := func(p Period) int64 {
		return -(p.Close[OtherAssets] - p.Open[OtherAssets]) + (p.Close[Liabilities] - p.Open[Liabilities])
	}
	return []rowSpec{
		{label: "Operating activities", kind: "head"},
		{label: "Collected from auction sales", v: flow(CashSales), line: CashSales},
		{label: "Vendor sales", v: flow(CashVendor), line: CashVendor},
		{label: "Purchases of inventory", v: flow(CashPurchases), line: CashPurchases},
		{label: "Auction deposits paid", v: flow(CashDeposits), line: CashDeposits},
		{label: "Postage", v: flow(CashPostage), line: CashPostage},
		{label: "Travel and repairs", v: flow(CashTravel), line: CashTravel},
		{label: "Sent to other players", v: flow(CashSent), line: CashSent, optional: true},
		{label: "Other receipts", v: flow(CashReceipts), line: CashReceipts, optional: true},
		{label: "Other payments", v: flow(CashPayments), line: CashPayments, optional: true},
		{label: "Net cash from operating activities", kind: "sub", v: cashOps},
		{label: "Financing activities", kind: "head"},
		{label: "Opening capital", v: flow(CashOpening), line: CashOpening},
		{label: "Owner contributions", v: flow(CashContrib), line: CashContrib},
		{label: "Owner draws", v: flow(CashDrawn), line: CashDrawn},
		{label: "Net cash from financing activities", kind: "sub", v: cashFin},
		{label: "Net change in gold", kind: "sub", v: func(p Period) int64 { return cashOps(p) + cashFin(p) }},
		{label: "Gold, beginning of period", v: func(p Period) int64 { return p.Open[Gold] },
			pick: func(ps []Period) int64 { return earliest(ps).Open[Gold] }},
		{label: "Gold, end of period", kind: "total", v: func(p Period) int64 { return p.Close[Gold] },
			pick: func(ps []Period) int64 { return latest(ps).Close[Gold] }},
		{label: "Reconciliation of net income to operating cash", kind: "head"},
		{label: "Net income", v: netIncome},
		{label: "(Increase) decrease in inventory", v: dInventory},
		{label: "(Increase) decrease in auction deposits", v: dDeposits},
		{label: "Other changes in assets and liabilities", v: dOther, optional: true},
		{label: "Net cash from operating activities", kind: "sub",
			v: func(p Period) int64 { return netIncome(p) + dInventory(p) + dDeposits(p) + dOther(p) }},
	}
}

// earliest and latest are the first and last periods by date, whichever
// order the columns are in.
func earliest(ps []Period) Period {
	e := ps[0]
	for _, p := range ps {
		if p.Begin.Before(e.Begin) {
			e = p
		}
	}
	return e
}

func latest(ps []Period) Period {
	l := ps[0]
	for _, p := range ps {
		if p.Begin.After(l.Begin) {
			l = p
		}
	}
	return l
}

// statements builds the statements over the periods, in the order given.
func statements(ps []Period, link func(Line, Period) string) []Statement {
	multi := len(ps) > 1
	return []Statement{
		{ID: "income", Title: "Income Statement", Basis: "For each period", Units: "Amounts in gold", Columns: ps, ShowTotal: multi, Rows: rows(incomeSpec(), ps, link)},
		{ID: "balance", Title: "Balance Sheet", Basis: "As at the end of each period", Units: "Amounts in gold", Columns: ps, Rows: rows(balanceSpec(), ps, link)},
		{ID: "cash", Title: "Statement of Cash Flows", Basis: "For each period", Units: "Amounts in gold", Columns: ps, ShowTotal: multi, Rows: rows(cashSpec(), ps, link)},
		{ID: "ratios", Title: "Key Ratios", Basis: "For each period", Units: "Percentages, times and days", Columns: ps, ShowTotal: multi, Rows: rows(ratiosSpec(), ps, nil)},
	}
}

func rows(spec []rowSpec, ps []Period, link func(Line, Period) string) []Row {
	var out []Row
	for _, s := range spec {
		kind := s.kind
		if kind == "" {
			kind = "line"
		}
		if s.optional && s.v != nil {
			zero := true
			for _, p := range ps {
				zero = zero && s.v(p) == 0
			}
			if zero {
				continue
			}
		}
		r := Row{Label: s.label, Kind: kind}
		if kind == "head" {
			out = append(out, r)
			continue
		}
		if kind == "ratio" {
			for _, p := range ps {
				v, ok := s.ratio(p)
				if s.traded && revenue(p) == 0 && p.Flow[COGS] == 0 {
					ok = false
				}
				r.Cells = append(r.Cells, Cell{Text: ratioText(v, ok, s.unit), Neg: ok && v < 0})
			}
			if s.ratioTotal != nil && len(ps) > 0 {
				v, ok := s.ratioTotal(ps)
				r.Total = Cell{Text: ratioText(v, ok, s.unit), Neg: ok && v < 0}
			}
			out = append(out, r)
			continue
		}
		if kind == "pct" {
			var tn, td int64
			for _, p := range ps {
				n, d := s.v(p), s.of(p)
				tn, td = tn+n, td+d
				r.Cells = append(r.Cells, Cell{Text: percent(n, d)})
			}
			r.Total = Cell{Text: percent(tn, td)}
			out = append(out, r)
			continue
		}
		var total int64
		for _, p := range ps {
			v := s.v(p)
			total += v
			c := Cell{Text: amount(v), Neg: v < 0}
			if s.line != "" && v != 0 && link != nil {
				c.Href = link(s.line, p)
			}
			r.Cells = append(r.Cells, c)
		}
		if s.pick != nil && len(ps) > 0 {
			total = s.pick(ps)
		}
		if !s.noTotal {
			r.Total = Cell{Text: amount(total), Neg: total < 0}
		}
		out = append(out, r)
	}
	return out
}

// amount is 1e-8 gold as gold to the copper (two decimals, rounded half
// away from zero) with thousands separators, negatives in parentheses,
// zero as a dash.
func amount(v int64) string {
	if v == 0 {
		return "–"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	r := new(big.Rat).SetFrac64(v, e8PerUnit)
	s := r.FloatString(2)
	whole, frac, _ := strings.Cut(s, ".")
	var b strings.Builder
	for i := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteByte(whole[i])
	}
	s = b.String() + "." + frac
	if neg {
		return "(" + s + ")"
	}
	return s
}

// price is a unit price in gold to the copper: four decimals.
func price(v int64) string {
	return new(big.Rat).SetFrac64(v, e8PerUnit).FloatString(4)
}

func percent(n, d int64) string {
	if d == 0 {
		return ""
	}
	return fmt.Sprintf("%.1f%%", float64(n)/float64(d)*100)
}

// detailHref is the drill-down page for a line over a period.
func detailHref(l Line, p Period) string {
	q := url.Values{}
	q.Set("line", string(l))
	q.Set("from", p.Begin.Format(dateLayout))
	q.Set("to", p.End.AddDate(0, 0, -1).Format(dateLayout))
	return "detail?" + q.Encode()
}

// lineLabels name the lines on the drill-down page.
var lineLabels = map[Line]string{
	Gold: "Gold", Inventory: "Inventory, at cost", Deposits: "Auction deposits", OtherAssets: "Other assets",
	Liabilities: "Liabilities", Opening: "Opening capital", Contributed: "Owner contributions",
	Drawn: "Owner draws", OtherEquity: "Other equity",
	Sales: "Auction house sales", Cut: "Auction house cut", Vendor: "Vendor sales", COGS: "Cost of goods sold",
	Fees: "Auction house fees", DepLost: "Auction deposits forfeited", DepUnrefund: "Deposits not refunded on sale", Postage: "Postage",
	Travel: "Travel and repairs", SentAway: "Sent to other players", OtherExpense: "Other expenses",
	OtherIncome: "Other income",
	CashSales:   "Collected from auction sales", CashVendor: "Vendor sales (cash)",
	CashPurchases: "Purchases of inventory", CashDeposits: "Auction deposits paid",
	CashPostage: "Postage (cash)", CashTravel: "Travel and repairs (cash)",
	CashSent: "Sent to other players (cash)", CashReceipts: "Other receipts", CashPayments: "Other payments",
	CashOpening: "Opening capital (cash)", CashContrib: "Owner contributions (cash)", CashDrawn: "Owner draws (cash)",
}
