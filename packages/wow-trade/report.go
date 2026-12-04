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

// CarryReport is the whole output of `wow-trade carry`.
type CarryReport struct {
	Generated   time.Time   `json:"generated"`
	IntervalH   int         `json:"interval_h"`
	WindowHours []int       `json:"window_hours_utc"`
	Directions  []Direction `json:"directions"`
	Budget      int64       `json:"budget"` // copper; 0: none
	BudgetNote  string      `json:"budget_note"`
	Picks       []*Pick     `json:"picks"`
	Tiers       []TierPlan  `json:"tiers"`
	Dropped     []Dropped   `json:"dropped"`
	Notes       []string    `json:"notes,omitempty"`
}

// Direction is the data behind one way of carrying.
type Direction struct {
	Src         int    `json:"src"`
	Dst         int    `json:"dst"`
	SrcSnapshot string `json:"src_snapshot"`
	DstSnapshot string `json:"dst_snapshot"`
	DataFrom    string `json:"data_from"`
	Candidates  int    `json:"candidates"`
	Picks       int    `json:"picks"`
}

var tierTitle = map[string]string{
	"high":         "High risk, high reward",
	"balanced":     "Balanced",
	"conservative": "Conservative",
}

func writeCarryMarkdown(w io.Writer, r *CarryReport) {
	now := r.Generated
	fmt.Fprintf(w, "## Carry plan, %dh listings\n\n", r.IntervalH)
	fmt.Fprintf(w, "Generated %s (%s Pacific). Demand counted over the listing window's hours, %02d:00-%02d:00 UTC, per day.\n\n",
		now.UTC().Format("2006-01-02 15:04 UTC"), now.In(pacific).Format("Jan 2, 3:04pm"),
		r.WindowHours[0], (r.WindowHours[len(r.WindowHours)-1]+1)%24)
	for _, d := range r.Directions {
		fmt.Fprintf(w, "- %d → %d: snapshots %s (%s old) and %s; data from %s; %d candidates, %d picks.\n",
			d.Src, d.Dst, d.SrcSnapshot, age(now, d.SrcSnapshot), d.DstSnapshot, d.DataFrom, d.Candidates, d.Picks)
	}
	if r.Budget > 0 {
		fmt.Fprintf(w, "- Budget: %s (%s).\n", money(r.Budget), r.BudgetNote)
	} else {
		fmt.Fprintf(w, "- Budget: none (%s); each table shows every qualifying pick at its full size.\n", r.BudgetNote)
	}
	for _, n := range r.Notes {
		fmt.Fprintf(w, "- %s\n", n)
	}
	fmt.Fprintln(w)
	writeTierTables(w, r.Tiers, r.IntervalH, "")
	writeCarryDropped(w, r.Dropped)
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
		fmt.Fprintln(w, "| Item | Route | Buy ≤ | Qty | Cost | List | Net/u | Total net | ROI | Deposit | Break-even | Evidence |")
		fmt.Fprintln(w, "|---|---|---|---|---|---|---|---|---|---|---|---|")
		for _, row := range t.Rows {
			p := row.pick
			fmt.Fprintf(w, "| %s (%d) | %d→%d | %s | %d | %s | %s | %s | %s | %s | %s | %s | %s |\n",
				p.Name, p.ItemID, p.BuyHouse, p.SellHouse, money(row.BuyLimit), row.Qty, money(row.Cost),
				money(p.ListPrice), money(row.TotalNet/int64(row.Qty)), money(row.TotalNet), pct(row.ROI),
				money(p.DepositUnit), pct(p.BreakEven), evidenceText(p, intervalH))
		}
		fmt.Fprintf(w, "| **Total** | | | | **%s** | | | **%s** | **%s** | | | investment incl. deposits%s |\n\n",
			money(t.Investment), money(t.TotalNet), pct(t.ROI), budgetSuffix(t))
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
		fmt.Sprintf("%.0f bought per %dh (%.1f days)", e.BuysPerInterval, intervalH, e.Days),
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
	parts = append(parts, fmt.Sprintf("p %s (%s)", pct(p.PSell), p.PSellSource))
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

func age(now time.Time, ts string) string {
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return "?"
	}
	return dur(now.Sub(t))
}
