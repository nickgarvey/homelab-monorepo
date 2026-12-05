// Markdown output: the wow-trading skill's report tables.
package main

import (
	"fmt"
	"io"
	"math"
	"strings"
	"time"
)

// money formats copper as the game does: "1g 44s", "14s 5c", "7c".
func money(c int64) string {
	neg := c < 0
	if neg {
		c = -c
	}
	g, s, cc := c/10000, c/100%100, c%100
	var parts []string
	if g > 0 {
		parts = append(parts, fmt.Sprintf("%dg", g))
	}
	if s > 0 {
		parts = append(parts, fmt.Sprintf("%ds", s))
	}
	if cc > 0 || len(parts) == 0 {
		parts = append(parts, fmt.Sprintf("%dc", cc))
	}
	out := strings.Join(parts, " ")
	if neg {
		out = "-" + out
	}
	return out
}

func dur(d time.Duration) string {
	if d >= time.Hour {
		h := d.Hours()
		if h == math.Trunc(h) {
			return fmt.Sprintf("%dh", int(h))
		}
		return fmt.Sprintf("%.1fh", h)
	}
	return fmt.Sprintf("%dm", int(d.Minutes()))
}

func pct(f float64) string { return fmt.Sprintf("%.0f%%", f*100) }

var pacific = func() *time.Location {
	l, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		return time.UTC
	}
	return l
}()

var tierTitle = map[string]string{
	"high":         "High risk, high reward",
	"balanced":     "Balanced",
	"conservative": "Conservative",
}

// writeTierTables prints the three carry tables; mark names the table a
// plan was made from.
func writeTierTables(w io.Writer, tiers []TierPlan, intervalH int, mark string) {
	for _, t := range tiers {
		title := tierTitle[t.Tier]
		if t.Tier == mark {
			title += " (the plan's carry picks come from this table)"
		}
		fmt.Fprintf(w, "### %s\n\n", title)
		if len(t.Rows) == 0 {
			fmt.Fprintf(w, "Nothing qualifies.\n\n")
			continue
		}
		fmt.Fprintln(w, "| Item | Route | Buy ≤ | Qty | Cost | List | Net/u | Total net | ROI | Expected | Deposit | Break-even | Evidence |")
		fmt.Fprintln(w, "|---|---|---|---|---|---|---|---|---|---|---|---|---|")
		for _, row := range t.Rows {
			p := row.pick
			fmt.Fprintf(w, "| %s (%d) | %d→%d | %s | %d | %s | %s | %s | %s | %s | %s | %s | %s | %s |\n",
				p.Name, p.ItemID, p.BuyHouse, p.SellHouse, money(row.BuyLimit), row.Qty, money(row.Cost),
				money(p.ListPrice), money(row.TotalNet/int64(row.Qty)), money(row.TotalNet), pct(row.ROI),
				money(row.Expected), money(p.DepositUnit), pct(p.BreakEven), evidenceText(p, intervalH))
		}
		fmt.Fprintf(w, "| **Total** | | | | **%s** | | | **%s** | **%s** | **%s** (%s) | | | investment incl. deposits%s |\n\n",
			money(t.Investment), money(t.TotalNet), pct(t.ROI), money(t.Expected), pct(t.ExpectedROI), budgetSuffix(t))
	}
}

func writeCarryDropped(w io.Writer, dropped []Dropped) {
	if len(dropped) > 0 {
		fmt.Fprintln(w, "### Dropped (most demand first)")
		fmt.Fprintln(w)
		n := 0
		for _, d := range dropped {
			if d.WindowBuys == 0 {
				continue
			}
			fmt.Fprintf(w, "- %s (%d): %s\n", d.Name, d.ItemID, d.Reason)
			if n++; n >= 25 {
				break
			}
		}
		fmt.Fprintln(w)
	}
}

func budgetSuffix(t TierPlan) string {
	if t.Budget == 0 {
		return ""
	}
	return " of " + money(t.Budget)
}

func evidenceText(p *Pick, intervalH int) string {
	e := p.Evidence
	parts := []string{
		boughtText(p, intervalH),
		fmt.Sprintf("%d fills in %d h", e.Fills, e.FillHours),
		fmt.Sprintf("floor %s-%s", money(e.FloorMin), money(e.FloorMax)),
	}
	if e.PriorFloor > 0 {
		parts = append(parts, "before "+money(e.PriorFloor))
	}
	if e.Ahead > 0 {
		parts = append(parts, fmt.Sprintf("%d below list", e.Ahead))
	}
	if e.Listed > 0 {
		parts = append(parts, fmt.Sprintf("%d of cap %d listed", e.Listed, e.Cap))
	}
	if e.OwnResolved > 0 {
		parts = append(parts, fmt.Sprintf("own %d/%d sold", e.OwnSold, e.OwnResolved))
	}
	parts = append(parts, "p "+pSellText(p.PSell, p.PSellSource, p.PSellHorizon, p.Listings))
	for _, f := range p.Flags {
		parts = append(parts, f)
	}
	if len(e.Vendors) > 0 {
		v := e.Vendors
		if len(v) > 2 {
			v = append(v[:2:2], fmt.Sprintf("+%d", len(e.Vendors)-2))
		}
		parts = append(parts, "vendors: "+strings.Join(v, ", "))
	}
	return strings.Join(parts, "; ")
}

// boughtText is the demand a pick rests on: buys per listing, and for a
// carry the buys over its selling horizon, which its size is 30% of.
func boughtText(p *Pick, intervalH int) string {
	e := p.Evidence
	s := fmt.Sprintf("%.0f bought per %dh", e.BuysPerInterval, intervalH)
	if p.Listings > 1 {
		s += fmt.Sprintf(", %.0f per %dh", e.BuysPerHorizon, p.Listings*intervalH)
	}
	return s + fmt.Sprintf(" (%.1f days)", e.Days)
}
