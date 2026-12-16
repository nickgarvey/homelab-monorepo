package main

import "fmt"

// Key ratios: profitability, returns and how fast stock turns, per period.
// None shows the auction house's cut alone, which would say where sales are made.

func avg(a, b int64) float64 { return float64(a+b) / 2 }

func div(n, d float64) (float64, bool) {
	if d == 0 {
		return 0, false
	}
	return n / d, true
}

func pctOf(n, d func(Period) int64) func(Period) (float64, bool) {
	return func(p Period) (float64, bool) { return div(100*float64(n(p)), float64(d(p))) }
}

func pctOfAll(n, d func(Period) int64) func([]Period) (float64, bool) {
	return func(ps []Period) (float64, bool) {
		var tn, td int64
		for _, p := range ps {
			tn, td = tn+n(p), td+d(p)
		}
		return div(100*float64(tn), float64(td))
	}
}

func sumFlow(ps []Period, f func(Period) int64) int64 {
	var s int64
	for _, p := range ps {
		s += f(p)
	}
	return s
}

func ratiosSpec() []rowSpec {
	equity := func(t Totals) int64 { return t.equity() }
	assets := func(t Totals) int64 { return t.assets() }
	cogs := func(p Period) int64 { return -p.Flow[COGS] }
	days := func(p Period) int64 { return int64(p.Days) }
	// Returns on the average of the period's opening and closing balance;
	// for all periods, on the first opening and the last closing.
	onAverage := func(bal func(Totals) int64) (func(Period) (float64, bool), func([]Period) (float64, bool)) {
		per := func(p Period) (float64, bool) {
			a := avg(bal(p.Open), bal(p.Close))
			if a <= 0 {
				return 0, false
			}
			return div(100*float64(netIncome(p)), a)
		}
		all := func(ps []Period) (float64, bool) {
			a := avg(bal(earliest(ps).Open), bal(latest(ps).Close))
			if a <= 0 {
				return 0, false
			}
			return div(100*float64(sumFlow(ps, netIncome)), a)
		}
		return per, all
	}
	roe, roeAll := onAverage(equity)
	roa, roaAll := onAverage(assets)
	invAvg := func(p Period) float64 { return avg(p.Open[Inventory], p.Close[Inventory]) }
	invAvgAll := func(ps []Period) float64 { return avg(earliest(ps).Open[Inventory], latest(ps).Close[Inventory]) }
	turns := func(p Period) (float64, bool) { return div(float64(cogs(p)), invAvg(p)) }
	turnsAll := func(ps []Period) (float64, bool) { return div(float64(sumFlow(ps, cogs)), invAvgAll(ps)) }
	held := func(p Period) (float64, bool) { return div(invAvg(p)*float64(p.Days), float64(cogs(p))) }
	heldAll := func(ps []Period) (float64, bool) {
		return div(invAvgAll(ps)*float64(sumFlow(ps, days)), float64(sumFlow(ps, cogs)))
	}
	goldShare := func(p Period) (float64, bool) { return div(100*float64(p.Close[Gold]), float64(p.Close.assets())) }
	drawn := func(p Period) int64 { return p.Flow[Drawn] }
	return []rowSpec{
		{label: "Profitability", kind: "head"},
		{label: "Gross margin", kind: "ratio", unit: "%", ratio: pctOf(gross, revenue), ratioTotal: pctOfAll(gross, revenue)},
		{label: "Operating margin", kind: "ratio", unit: "%", ratio: pctOf(operating, revenue), ratioTotal: pctOfAll(operating, revenue)},
		{label: "Net margin", kind: "ratio", unit: "%", ratio: pctOf(netIncome, revenue), ratioTotal: pctOfAll(netIncome, revenue)},
		{label: "Returns (for the period, not annualised)", kind: "head"},
		{label: "Return on average owner's equity", kind: "ratio", unit: "%", ratio: roe, ratioTotal: roeAll, traded: true},
		{label: "Return on average total assets", kind: "ratio", unit: "%", ratio: roa, ratioTotal: roaAll, traded: true},
		{label: "Inventory", kind: "head"},
		{label: "Inventory turnover", kind: "ratio", unit: "x", ratio: turns, ratioTotal: turnsAll, traded: true},
		{label: "Days of inventory on hand", kind: "ratio", unit: "days", ratio: held, ratioTotal: heldAll},
		{label: "Liquidity and distributions", kind: "head"},
		{label: "Gold as a share of total assets, at the end", kind: "ratio", unit: "%", ratio: goldShare,
			ratioTotal: func(ps []Period) (float64, bool) { return goldShare(latest(ps)) }},
		// Only against a profit: a share of a loss means nothing.
		{label: "Owner draws as a share of net income", kind: "ratio", unit: "%",
			ratio: func(p Period) (float64, bool) {
				if netIncome(p) <= 0 {
					return 0, false
				}
				return pctOf(drawn, netIncome)(p)
			},
			ratioTotal: func(ps []Period) (float64, bool) {
				if sumFlow(ps, netIncome) <= 0 {
					return 0, false
				}
				return pctOfAll(drawn, netIncome)(ps)
			}},
	}
}

// ratioText formats a ratio; no figure is a dash.
func ratioText(v float64, ok bool, unit string) string {
	if !ok {
		return "–"
	}
	switch unit {
	case "%":
		if v < 0 {
			return fmt.Sprintf("(%.1f%%)", -v)
		}
		return fmt.Sprintf("%.1f%%", v)
	case "x":
		return fmt.Sprintf("%.1f×", v)
	case "days":
		return fmt.Sprintf("%.1f", v)
	}
	return fmt.Sprintf("%.2f", v)
}
