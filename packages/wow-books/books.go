package main

import (
	"fmt"
	"strings"
	"time"
)

// Line is a line of the statements. Each transaction's postings, as
// Beancount booked them, are sorted onto lines by account:
//   - balance sheet lines hold assets, liabilities and equity as positive
//     amounts (draws too, which the balance sheet subtracts);
//   - income statement lines are signed, income positive and expenses
//     negative;
//   - cash lines carry the gold a transaction moved, by what it was for.
type Line string

const (
	Gold        Line = "gold"
	Inventory   Line = "inventory"
	Deposits    Line = "deposits"
	OtherAssets Line = "other_assets"
	Liabilities Line = "liabilities"
	Opening     Line = "opening"
	Contributed Line = "contributed"
	Drawn       Line = "drawn"
	OtherEquity Line = "other_equity"
	OwnerStock  Line = "owner_stock" // stock moved by owner transfers, in (+) and out (-)

	Sales        Line = "sales"
	Cut          Line = "cut"
	Vendor       Line = "vendor"
	COGS         Line = "cogs"
	Fees         Line = "auction_fees" // feeLines together, for the drill-down
	DepLost      Line = "deposits_lost"
	DepUnrefund  Line = "deposits_unrefunded"
	Postage      Line = "postage"
	Travel       Line = "travel"
	SentAway     Line = "sent_away"
	OtherExpense Line = "other_expense"
	OtherIncome  Line = "other_income"

	CashSales     Line = "cash_sales"
	CashVendor    Line = "cash_vendor"
	CashPurchases Line = "cash_purchases"
	CashDeposits  Line = "cash_deposits"
	CashPostage   Line = "cash_postage"
	CashTravel    Line = "cash_travel"
	CashSent      Line = "cash_sent_away"
	CashReceipts  Line = "cash_other_receipts"
	CashPayments  Line = "cash_other_payments"
	CashOpening   Line = "cash_opening"
	CashContrib   Line = "cash_contributed"
	CashDrawn     Line = "cash_drawn"
)

// The ledger's accounts (packages/wow-trade/beancount.go writes them).
const (
	acctGold          = "Assets:Bankalt:Gold"
	acctInventory     = "Assets:Bankalt:Inventory"
	acctDeposits      = "Assets:Bankalt:Deposits"
	acctOpening       = "Equity:Opening-Balances"
	acctContributions = "Equity:Owner:Contributions"
	acctDraws         = "Equity:Owner:Draws"
)

// accountLines places accounts other than the balance sheet's own on
// income statement lines; the first prefix that matches wins.
var accountLines = []struct {
	prefix string
	line   Line
}{
	{"Income:AH", Sales},
	{"Income:Vendor", Vendor},
	{"Expenses:AH:Cut", Cut},
	{"Expenses:COGS", COGS},
	{"Expenses:Rounding", COGS},
	{"Expenses:Deposits:Lost", DepLost},
	{"Expenses:Deposits:NotRefunded", DepUnrefund},
	{"Expenses:Postage", Postage},
	{"Expenses:Travel", Travel},
	{"Expenses:SentToOthers", SentAway},
	{"Income", OtherIncome},
	{"Expenses", OtherExpense},
}

// cashRules classify the gold a transaction moved: the first rule with an
// account the transaction also touches wins.
var cashRules = []struct {
	prefix string
	line   Line
}{
	{acctOpening, CashOpening},
	{acctContributions, CashContrib},
	{acctDraws, CashDrawn},
	{"Income:AH", CashSales},
	{"Income:Vendor", CashVendor},
	{acctInventory, CashPurchases},
	{acctDeposits, CashDeposits},
	{"Expenses:Postage", CashPostage},
	{"Expenses:Travel", CashTravel},
	{"Expenses:SentToOthers", CashSent},
}

// feeLines make up the "Auction house fees" line.
var feeLines = []Line{Cut, DepLost, DepUnrefund}

// incomeLines add up to net income.
var incomeLines = []Line{Sales, Cut, Vendor, COGS, DepLost, DepUnrefund, Postage, Travel, SentAway, OtherExpense, OtherIncome}

func under(account, parent string) bool {
	return account == parent || strings.HasPrefix(account, parent+":")
}

// lines is what a transaction does to each line.
func lines(t Txn) map[Line]int64 {
	m := map[Line]int64{}
	add := func(l Line, v int64) {
		if v != 0 {
			m[l] += v
		}
	}
	var gold, inventory int64
	owner := false
	for _, p := range t.Postings {
		a := p.Account
		switch {
		case a == acctGold:
			add(Gold, p.Amount)
			gold += p.Amount
		case a == acctInventory:
			add(Inventory, p.Amount)
			inventory += p.Amount
		case a == acctDeposits:
			add(Deposits, p.Amount)
		case under(a, "Assets"):
			add(OtherAssets, p.Amount)
		case under(a, "Liabilities"):
			add(Liabilities, -p.Amount)
		case a == acctOpening:
			add(Opening, -p.Amount)
		case a == acctContributions:
			add(Contributed, -p.Amount)
			owner = true
		case a == acctDraws:
			add(Drawn, p.Amount)
			owner = true
		case under(a, "Equity"):
			add(OtherEquity, -p.Amount)
		default:
			for _, al := range accountLines {
				if under(a, al.prefix) {
					add(al.line, -p.Amount)
					break
				}
			}
		}
	}
	if owner {
		add(OwnerStock, inventory)
	}
	if gold != 0 {
		line := CashReceipts
		if gold < 0 {
			line = CashPayments
		}
	rules:
		for _, r := range cashRules {
			for _, p := range t.Postings {
				if p.Account != acctGold && under(p.Account, r.prefix) {
					line = r.line
					break rules
				}
			}
		}
		add(line, gold)
	}
	return m
}

// Totals are amounts by line.
type Totals map[Line]int64

func (t Totals) add(m map[Line]int64) {
	for l, v := range m {
		t[l] += v
	}
}

func (t Totals) sum(ls ...Line) int64 {
	var s int64
	for _, l := range ls {
		s += t[l]
	}
	return s
}

func (t Totals) netIncome() int64 { return t.sum(incomeLines...) }
func (t Totals) assets() int64    { return t.sum(Gold, Inventory, Deposits, OtherAssets) }
func (t Totals) equity() int64 {
	return t[Opening] + t[Contributed] - t[Drawn] + t[OtherEquity] + t.netIncome()
}

func clone(t Totals) Totals {
	c := make(Totals, len(t))
	for k, v := range t {
		c[k] = v
	}
	return c
}

// Books are the ledger with each transaction's lines, ready to report on.
type Books struct {
	*Ledger
	lines []map[Line]int64 // per Txns index
}

// newBooks sorts every transaction onto lines and checks the balance sheet
// balances, which it does when every transaction balances.
func newBooks(l *Ledger) (*Books, error) {
	b := &Books{Ledger: l}
	total := Totals{}
	for _, t := range l.Txns {
		m := lines(t)
		b.lines = append(b.lines, m)
		total.add(m)
	}
	if d := total.assets() - total[Liabilities] - total.equity(); d > 10_000 || d < -10_000 {
		return nil, fmt.Errorf("the books do not balance: assets less liabilities and equity is %s", amount(d))
	}
	return b, nil
}

// Interval is how periods are cut.
type Interval string

const (
	Daily   Interval = "day"
	Weekly  Interval = "week"
	Monthly Interval = "month"
)

// start is the first day of the period holding d; weeks begin on weekStart.
func (iv Interval) start(d time.Time, weekStart time.Weekday) time.Time {
	y, m, day := d.Date()
	t := time.Date(y, m, day, 0, 0, 0, 0, time.UTC)
	switch iv {
	case Weekly:
		return t.AddDate(0, 0, -((int(t.Weekday()) - int(weekStart) + 7) % 7))
	case Monthly:
		return time.Date(y, m, 1, 0, 0, 0, 0, time.UTC)
	}
	return t
}

func (iv Interval) next(t time.Time) time.Time {
	switch iv {
	case Weekly:
		return t.AddDate(0, 0, 7)
	case Monthly:
		return t.AddDate(0, 1, 0)
	}
	return t.AddDate(0, 0, 1)
}

func (iv Interval) label(b, e time.Time) string {
	last := e.AddDate(0, 0, -1)
	switch iv {
	case Weekly:
		if b.Month() == last.Month() {
			return b.Format("Jan 2") + "–" + last.Format("2")
		}
		return b.Format("Jan 2") + "–" + last.Format("Jan 2")
	case Monthly:
		return b.Format("Jan 2006")
	}
	return b.Format("Mon Jan 2")
}

// Period is one column: the lines' movements within [Begin, End) and the
// balances at its start and end.
type Period struct {
	Begin, End  time.Time
	Label, Sub  string
	Flow        Totals
	Open, Close Totals
	Days        int   // days of the period the books cover, up to today
	Market      int64 // stock held at the end, at the day's prices
	MarketCost  bool  // some of it had no price and is at cost
}

// MaxColumns is the most periods a statement shows; the latest are kept.
const MaxColumns = 40

// Range is the books' first and last day.
func (b *Books) Range() (time.Time, time.Time) {
	return b.Txns[0].Date, b.Txns[len(b.Txns)-1].Date
}

// Periods cuts the days [from, to] into periods of the interval (weeks
// beginning on weekStart), the latest first; truncated says earlier ones
// were left out.
func (b *Books) Periods(iv Interval, weekStart time.Weekday, from, to, today time.Time) (ps []Period, truncated bool) {
	if to.Before(from) {
		return nil, false
	}
	end := to.AddDate(0, 0, 1)
	for p := iv.start(from, weekStart); p.Before(end); p = iv.next(p) {
		e := iv.next(p)
		col := Period{Begin: p, End: e, Label: iv.label(p, e), Flow: Totals{}}
		from, to := p, e
		if first := b.Txns[0].Date; from.Before(first) {
			from = first
		}
		if t := today.AddDate(0, 0, 1); to.After(t) {
			to = t
		}
		col.Days = max(int(to.Sub(from).Hours()/24), 0)
		if e.After(today.AddDate(0, 0, 1)) {
			col.Sub = "to date"
		}
		ps = append(ps, col)
	}
	if len(ps) > MaxColumns {
		ps, truncated = ps[len(ps)-MaxColumns:], true
	}

	bal := Totals{}
	units := map[string]int64{} // inventory held, by commodity
	cost := map[string]int64{}  // and its cost
	i := 0
	apply := func(i int) {
		bal.add(b.lines[i])
		for _, p := range b.Txns[i].Postings {
			if p.Account == acctInventory {
				units[p.Commodity] += p.Units
				cost[p.Commodity] += p.Amount
			}
		}
	}
	for pi := range ps {
		p := &ps[pi]
		for ; i < len(b.Txns) && b.Txns[i].Date.Before(p.Begin); i++ {
			apply(i)
		}
		p.Open = clone(bal)
		for ; i < len(b.Txns) && b.Txns[i].Date.Before(p.End); i++ {
			apply(i)
			p.Flow.add(b.lines[i])
		}
		p.Close = clone(bal)
		day := p.End.AddDate(0, 0, -1)
		for c, n := range units {
			if n == 0 {
				continue
			}
			if price, ok := b.priceOn(c, day); ok {
				p.Market += price * n
			} else {
				p.Market += cost[c]
				p.MarketCost = true
			}
		}
	}
	for l, r := 0, len(ps)-1; l < r; l, r = l+1, r-1 {
		ps[l], ps[r] = ps[r], ps[l]
	}
	return ps, truncated
}

// DetailRow is a transaction that moved a line, and by how much.
type DetailRow struct {
	Txn
	Amount int64
	Gold   int64 // the part of Amount that was gold; the rest was items
}

// OwnerRow is one thing an owner's transfer moved: an item, or gold.
type OwnerRow struct {
	Txn
	Item  string // "" for gold
	Units int64
	Price int64 // what each unit was valued at
	Value int64 // the items' value, or the gold
}

// OwnerDetail is what each transaction of Detail for an owner's line
// (Contributed or Drawn) moved, item by item, with the gold apart.
func (b *Books) OwnerDetail(l Line, from, to time.Time) []OwnerRow {
	type key struct {
		commodity string
		price     int64
	}
	var out []OwnerRow
	sign := int64(1)
	if l == Drawn {
		sign = -1
	}
	for _, d := range b.Detail(l, from, to) {
		at := map[key]int{} // the same item at the same price is one row
		for _, p := range d.Postings {
			if p.Account != acctInventory || p.Units == 0 {
				continue
			}
			k := key{p.Commodity, p.Amount / p.Units}
			i, ok := at[k]
			if !ok {
				name := b.Names[p.Commodity]
				if name == "" {
					name = p.Commodity
				}
				i = len(out)
				at[k] = i
				out = append(out, OwnerRow{Txn: d.Txn, Item: name, Price: k.price})
			}
			out[i].Units += sign * p.Units
			out[i].Value += sign * p.Amount
		}
		if d.Gold != 0 {
			out = append(out, OwnerRow{Txn: d.Txn, Value: d.Gold})
		}
	}
	return out
}

// Detail is the transactions in the days [from, to] that moved the line.
func (b *Books) Detail(l Line, from, to time.Time) []DetailRow {
	var out []DetailRow
	for i, t := range b.Txns {
		if t.Date.Before(from) || t.Date.After(to) {
			continue
		}
		v := b.lines[i][l]
		if l == Fees {
			v = Totals(b.lines[i]).sum(feeLines...)
		}
		if v != 0 {
			var gold int64
			for _, p := range t.Postings {
				if p.Account == acctGold {
					gold += p.Amount
				}
			}
			// Gold leaves the bank alt for a draw and arrives for a contribution.
			if l == Drawn {
				gold = -gold
			}
			out = append(out, DetailRow{t, v, gold})
		}
	}
	return out
}
