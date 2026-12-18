// The bank alt's books as a Beancount ledger, for the wow-books service:
// journalator's ledger events as transactions, each item a commodity held
// in lots at cost, and the daily floors as prices.
package main

import (
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Amounts are written in units of 1e-8 gold (1 copper = 1e4 of them), so
// every posting is exact and each transaction balances to zero: a lot's
// unit cost is rounded to 1e-8 gold once, and the rounding of a buy goes to
// Expenses:Rounding.
const (
	beanCurrency = "GOLD"
	e8PerCopper  = 10000
)

var beanAccounts = []string{
	"Assets:Bankalt:Gold", "Assets:Bankalt:Inventory", "Assets:Bankalt:Deposits",
	// Gold spent (or received) that the logs may still explain (gaps.go).
	"Assets:Bankalt:InTransit",
	"Income:AH:Sales", "Income:Vendor", "Income:Other",
	// Gold the logs don't explain (gaps.go), in or out.
	"Income:Unreconciled",
	"Expenses:AH:Cut", "Expenses:COGS", "Expenses:Deposits:Lost", "Expenses:Deposits:NotRefunded",
	"Expenses:Postage", "Expenses:Travel", "Expenses:SentToOthers", "Expenses:Rounding",
	"Equity:Opening-Balances", "Equity:Owner:Contributions", "Equity:Owner:Draws",
}

var nonCommodity = regexp.MustCompile(`[^A-Z0-9]+`)

// beanCommodity is an item key as a Beancount commodity: "I2589", or
// "I15215.12906" for suffixed gear; an item known only by name is "N" and
// its name.
func beanCommodity(key *string, name string) string {
	var c string
	if key != nil && *key != "" {
		c = "I" + strings.NewReplacer(":", ".", ",", ".").Replace(strings.TrimSuffix(*key, ":"))
	} else {
		c = "N" + strings.Trim(nonCommodity.ReplaceAllString(strings.ToUpper(name), "-"), "-")
	}
	if len(c) > 24 {
		c = strings.TrimRight(c[:24], ".-")
	}
	if len(c) < 2 {
		c = "NUNKNOWN"
	}
	return c
}

// fmtE8 is an amount of 1e-8 gold as a decimal.
func fmtE8(v int64) string {
	sign := ""
	if v < 0 {
		sign, v = "-", -v
	}
	s := fmt.Sprintf("%s%d.%08d", sign, v/1e8, v%1e8)
	s = strings.TrimRight(s, "0")
	if strings.HasSuffix(s, ".") {
		s += "00"
	} else if i := strings.IndexByte(s, '.'); len(s)-i-1 < 2 {
		s += "0"
	}
	return s
}

type beanLeg struct {
	account string
	e8      int64 // gold, or with units the weight at cost
	units   int64
	comm    string
	cost    string // the cost spec, braces included
}

type beanWriter struct {
	w     io.Writer
	lots  map[int]BookLot
	unit  map[int]int64 // lot id: unit cost in 1e-8 gold
	loc   *time.Location
	err   error
	label func(id int) string
}

func (bw *beanWriter) txn(t int64, payee, narration string, legs []beanLeg) {
	if bw.err != nil {
		return
	}
	var sum int64
	for _, l := range legs {
		sum += l.e8
	}
	if sum != 0 {
		bw.err = fmt.Errorf("beancount: %s %q at %d does not balance by %d", payee, narration, t, sum)
		return
	}
	at := time.Unix(t, 0).In(bw.loc)
	fmt.Fprintf(bw.w, "%s * %q %q\n  time: %q\n", at.Format("2006-01-02"), payee, narration, at.Format("15:04:05"))
	for _, l := range legs {
		if l.units != 0 {
			fmt.Fprintf(bw.w, "  %s  %d %s %s\n", l.account, l.units, l.comm, l.cost)
		} else {
			fmt.Fprintf(bw.w, "  %s  %s %s\n", l.account, fmtE8(l.e8), beanCurrency)
		}
	}
	fmt.Fprintln(bw.w)
}

// in is legs adding pieces to inventory as new lots; out takes them away.
func (bw *beanWriter) in(ps []BookPiece) ([]beanLeg, int64) {
	var legs []beanLeg
	var total int64
	for _, p := range ps {
		l := bw.lots[p.Lot]
		u := bw.unit[p.Lot]
		v := u * p.Units
		total += v
		legs = append(legs, beanLeg{"Assets:Bankalt:Inventory", v, p.Units, beanCommodity(l.Key, l.Item),
			fmt.Sprintf("{%s %s, %q}", fmtE8(u), beanCurrency, bw.label(p.Lot))})
	}
	return legs, total
}

// piecesNarration names the items in pieces, in order, with a count when
// there is more than one of an item: "Staff of Jordan, Swiftstrike Steak x5".
func (bw *beanWriter) piecesNarration(ps []BookPiece) string {
	var names []string
	units := map[string]int64{}
	for _, p := range ps {
		n := bw.lots[p.Lot].Item
		if _, ok := units[n]; !ok {
			names = append(names, n)
		}
		units[n] += p.Units
	}
	parts := make([]string, len(names))
	for i, n := range names {
		parts[i] = n
		if units[n] > 1 {
			parts[i] = fmt.Sprintf("%s x%d", n, units[n])
		}
	}
	return strings.Join(parts, ", ")
}

func (bw *beanWriter) out(ps []BookPiece) ([]beanLeg, int64) {
	var legs []beanLeg
	var total int64
	for _, p := range ps {
		l := bw.lots[p.Lot]
		v := bw.unit[p.Lot] * p.Units
		total += v
		legs = append(legs, beanLeg{"Assets:Bankalt:Inventory", -v, -p.Units, beanCommodity(l.Key, l.Item),
			fmt.Sprintf("{%q}", bw.label(p.Lot))})
	}
	return legs, total
}

func goldLeg(acct string, copper int64) beanLeg {
	return beanLeg{account: acct, e8: copper * e8PerCopper}
}

func itemNarration(e BookEvent) string {
	item := ""
	if e.Item != nil {
		item = *e.Item
	}
	if e.Units > 1 && item != "" {
		return fmt.Sprintf("%s x%d", item, e.Units)
	}
	return item
}

// writeBeancount writes the ledger: options, accounts, commodities, the
// opening gold, one transaction per event, then the daily floors as prices.
// bookInfo is what the ledger's header says about it.
type bookInfo struct {
	generated, snapshot time.Time
	unvalued            []string
}

func writeBeancount(w io.Writer, lots []BookLot, events []BookEvent, vals map[int]float64, floors Floors, opening int64, info bookInfo, loc *time.Location) error {
	if len(events) == 0 {
		return fmt.Errorf("no ledger events for %s", BankAlt)
	}
	bw := &beanWriter{w: w, lots: map[int]BookLot{}, unit: map[int]int64{}, loc: loc,
		label: func(id int) string { return fmt.Sprintf("lot-%d", id) }}
	for _, l := range lots {
		bw.lots[l.ID] = l
		bw.unit[l.ID] = int64(math.Round(vals[l.ID] * e8PerCopper))
	}
	first := time.Unix(events[0].Time, 0).In(loc)
	open := first.Format("2006-01-02")

	fmt.Fprintf(w, "; %s's books, written by wow-trade books from journalator ledger --events.\n", BankAlt)
	fmt.Fprintf(w, "; Stock is held in lots at cost; prices are each item's daily floor (the lower house).\n")
	fmt.Fprintf(w, "; generated: %s\n", info.generated.Format(time.RFC3339))
	fmt.Fprintf(w, "; snapshot: %s\n", info.snapshot.Format(time.RFC3339))
	if len(info.unvalued) > 0 {
		fmt.Fprintf(w, "; unvalued: %s\n", strings.Join(info.unvalued, ", "))
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "option \"title\" %q\n", BankAlt)
	fmt.Fprintf(w, "option \"operating_currency\" %q\n", beanCurrency)
	fmt.Fprintf(w, "option \"display_precision\" \"%s:0.01\"\n", beanCurrency)
	fmt.Fprintln(w)
	fmt.Fprintf(w, "%s commodity %s\n  name: \"Gold\"\n\n", open, beanCurrency)
	for _, a := range beanAccounts {
		cur := " " + beanCurrency
		if a == "Assets:Bankalt:Inventory" {
			cur = ""
		}
		fmt.Fprintf(w, "%s open %s%s\n", open, a, cur)
	}
	fmt.Fprintln(w)

	names := map[string]string{}
	for _, l := range lots {
		c := beanCommodity(l.Key, l.Item)
		if _, ok := names[c]; !ok {
			names[c] = l.Item
		}
	}
	comms := make([]string, 0, len(names))
	for c := range names {
		comms = append(comms, c)
	}
	sort.Strings(comms)
	for _, c := range comms {
		fmt.Fprintf(w, "%s commodity %s\n  name: %q\n", open, c, names[c])
	}
	fmt.Fprintln(w)

	bw.txn(events[0].Time, "Opening", "Gold before the first event", []beanLeg{
		goldLeg("Assets:Bankalt:Gold", opening), goldLeg("Equity:Opening-Balances", -opening),
	})
	for _, e := range events {
		var legs []beanLeg
		payee := strings.ReplaceAll(e.Kind, "_", " ")
		narr := itemNarration(e)
		switch e.Kind {
		case "buy", "vendor_buy":
			in, v := bw.in(e.Pieces)
			legs = append(in, goldLeg("Assets:Bankalt:Gold", e.Gold))
			if r := -e.Gold*e8PerCopper - v; r != 0 {
				legs = append(legs, beanLeg{account: "Expenses:Rounding", e8: r})
			}
		case "own_stock", "mail_in":
			in, v := bw.in(e.Pieces)
			legs = in
			if e.Gold != 0 {
				legs = append(legs, goldLeg("Assets:Bankalt:Gold", e.Gold))
			}
			legs = append(legs, beanLeg{account: "Equity:Owner:Contributions", e8: -v - e.Gold*e8PerCopper})
			if e.Kind == "mail_in" && len(e.Pieces) > 0 {
				narr = bw.piecesNarration(e.Pieces)
			}
		case "post":
			if e.Gold == 0 {
				continue
			}
			legs = []beanLeg{goldLeg("Assets:Bankalt:Gold", e.Gold), goldLeg("Assets:Bankalt:Deposits", e.Deposit)}
		case "sale":
			out, v := bw.out(e.Pieces)
			legs = append(out, beanLeg{account: "Expenses:COGS", e8: v},
				goldLeg("Assets:Bankalt:Gold", e.Gold), goldLeg("Income:AH:Sales", -e.Gross), goldLeg("Expenses:AH:Cut", e.Cut))
			if e.Deposit != 0 {
				legs = append(legs, goldLeg("Assets:Bankalt:Deposits", e.Deposit))
			}
			if e.DepositGain != 0 {
				legs = append(legs, goldLeg("Expenses:Deposits:NotRefunded", -e.DepositGain))
			}
		case "failure":
			if e.Deposit == 0 {
				continue
			}
			legs = []beanLeg{goldLeg("Assets:Bankalt:Deposits", e.Deposit), goldLeg("Expenses:Deposits:Lost", -e.Deposit)}
		case "vendor_sale":
			out, v := bw.out(e.Pieces)
			legs = append(out, goldLeg("Assets:Bankalt:Gold", e.Gold), goldLeg("Income:Vendor", -e.Gold))
			if v != 0 {
				legs = append(legs, beanLeg{account: "Expenses:COGS", e8: v})
			}
		case "mail_out":
			out, v := bw.out(e.Pieces)
			legs = out
			if e.Gold != 0 {
				legs = append(legs, goldLeg("Assets:Bankalt:Gold", e.Gold))
			}
			acct := "Expenses:SentToOthers"
			if e.Own {
				acct = "Equity:Owner:Draws"
			}
			legs = append(legs, beanLeg{account: acct, e8: v - e.Gold*e8PerCopper})
			if len(e.Pieces) > 0 {
				narr = bw.piecesNarration(e.Pieces)
			}
		default:
			acct := "Income:Other"
			switch {
			case e.Kind == "in_transit":
				acct = "Assets:Bankalt:InTransit"
			case e.Kind == "unreconciled":
				acct = "Income:Unreconciled"
			case e.Kind == "postage":
				acct = "Expenses:Postage"
			case e.Kind == "taxi" || e.Kind == "repair" || e.Kind == "training":
				acct = "Expenses:Travel"
			case e.Kind == "trade" && e.Own && e.Gold > 0:
				acct = "Equity:Owner:Contributions"
			case e.Kind == "trade" && e.Own:
				acct = "Equity:Owner:Draws"
			case e.Gold < 0:
				acct = "Expenses:SentToOthers"
			}
			legs = []beanLeg{goldLeg("Assets:Bankalt:Gold", e.Gold), goldLeg(acct, -e.Gold)}
		}
		bw.txn(e.Time, payee, narr, legs)
	}
	if bw.err != nil {
		return bw.err
	}

	// Prices: each commodity's floor on each day the collector saw it.
	keyComm := map[string]string{}
	for _, l := range lots {
		if l.Key != nil {
			keyComm[strings.TrimSuffix(*l.Key, ":")] = beanCommodity(l.Key, l.Item)
		}
	}
	keys := make([]string, 0, len(floors))
	for k := range floors {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		c, ok := keyComm[k]
		if !ok {
			continue
		}
		days := make([]string, 0, len(floors[k]))
		for d := range floors[k] {
			days = append(days, d)
		}
		sort.Strings(days)
		for _, d := range days {
			fmt.Fprintf(w, "%s price %s %s %s\n", d, c, fmtE8(floors[k][d]*e8PerCopper), beanCurrency)
		}
	}
	return nil
}
