package main

import (
	"log"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const dateLayout = "2006-01-02"

type pageBase struct {
	Entity    string
	Currency  string
	Generated string
	Snapshot  string
	LoadError string
	Loaded    bool
}

type statementsPage struct {
	pageBase
	Settings   SettingsView
	Range      string
	Statements []Statement
	Truncated  bool
	MarketCost bool
	Unvalued   string
}

type detailPage struct {
	pageBase
	Line  string
	Range string
	Count string
	Back  string
	Rows  []detailView
	Total Cell
	// Owner is set for the owner's lines, which move items and gold: each
	// item has a row with the price it was valued at.
	Owner                 bool
	Contributed           bool
	OwnerRows             []ownerView
	GoldTotal, ItemsTotal Cell
}

type ownerView struct {
	Date, Time, What, Item, Units, Price string
	Items, Gold                          Cell
}

type detailView struct {
	Date, Time, Payee, Narration string
	Amount                       Cell
}

func (s *server) base(b *Books) pageBase {
	p := pageBase{Entity: "Financial statements", Currency: "gold", LoadError: s.lastError()}
	if b == nil {
		return p
	}
	p.Loaded = true
	p.Entity = b.Title
	if !b.Generated.IsZero() {
		p.Generated = b.Generated.In(s.loc).Format("Jan 2, 3:04 PM")
	}
	if !b.Snapshot.IsZero() {
		p.Snapshot = b.Snapshot.In(s.loc).Format("Jan 2, 3:04 PM")
	}
	return p
}

func (s *server) render(w http.ResponseWriter, status int, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := s.tmpl.ExecuteTemplate(w, name, data); err != nil {
		log.Printf("render %s: %v", name, err)
	}
}

// today is the date in the server's zone, at midnight UTC like the
// ledger's dates.
func (s *server) today() time.Time {
	y, m, d := s.now().In(s.loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func (s *server) handleStatements(w http.ResponseWriter, r *http.Request) {
	b := s.books.Load()
	page := statementsPage{pageBase: s.base(b)}
	if b == nil {
		s.render(w, http.StatusServiceUnavailable, "statements.html", page)
		return
	}
	today := s.today()
	first, last := b.Range()
	set := parseSettings(r.URL.Query(), first, last, today)
	ps, truncated := b.Periods(set.Interval, set.WeekStart, set.From, set.To, today)
	if set.Oldest {
		for l, r := 0, len(ps)-1; l < r; l, r = l+1, r-1 {
			ps[l], ps[r] = ps[r], ps[l]
		}
	}
	if today.After(last) {
		last = today
	}
	page.Settings = set.view(first, last)
	page.Range = set.From.Format("January 2, 2006") + " to " + set.To.Format("January 2, 2006")
	page.Statements = statements(ps, detailHref)
	page.Truncated = truncated
	page.Unvalued = b.Unvalued
	for _, p := range ps {
		page.MarketCost = page.MarketCost || p.MarketCost
	}
	s.render(w, http.StatusOK, "statements.html", page)
}

func (s *server) handleDetail(w http.ResponseWriter, r *http.Request) {
	b := s.books.Load()
	page := detailPage{pageBase: s.base(b)}
	if b == nil {
		s.render(w, http.StatusServiceUnavailable, "detail.html", page)
		return
	}
	q := r.URL.Query()
	line := Line(q.Get("line"))
	label, ok := lineLabels[line]
	from, err1 := time.Parse(dateLayout, q.Get("from"))
	to, err2 := time.Parse(dateLayout, q.Get("to"))
	if !ok || err1 != nil || err2 != nil || to.Before(from) {
		http.Error(w, "want line, from and to (YYYY-MM-DD)", http.StatusBadRequest)
		return
	}
	page.Line = label
	page.Range = from.Format("Monday, January 2, 2006")
	if !to.Equal(from) {
		page.Range += " to " + to.Format("Monday, January 2, 2006")
	}
	page.Back = "./"
	if ref, err := url.Parse(r.Header.Get("Referer")); err == nil && ref.Path == "/" && ref.RawQuery != "" {
		page.Back = "./?" + ref.RawQuery
	}
	page.Owner = line == Contributed || line == Drawn
	page.Contributed = line == Contributed
	cell := func(v int64) Cell { return Cell{Text: amount(v), Neg: v < 0} }
	var total, gold int64
	for _, d := range b.Detail(line, from, to) {
		page.Rows = append(page.Rows, detailView{
			Date: d.Date.Format("Mon Jan 2"), Time: d.Time, Payee: d.Payee, Narration: d.Narration,
			Amount: cell(d.Amount),
		})
		total += d.Amount
		gold += d.Gold
	}
	page.Total = cell(total)
	page.GoldTotal, page.ItemsTotal = cell(gold), cell(total-gold)
	if page.Owner {
		for _, o := range b.OwnerDetail(line, from, to) {
			v := ownerView{Date: o.Date.Format("Mon Jan 2"), Time: o.Time, What: transferLabel(o.Payee, o.Item != ""), Items: cell(0), Gold: cell(0)}
			if o.Item == "" {
				v.Gold = cell(o.Value)
			} else {
				v.Item, v.Units, v.Price, v.Items = o.Item, strconv.FormatInt(o.Units, 10), price(o.Price), cell(o.Value)
			}
			page.OwnerRows = append(page.OwnerRows, v)
		}
	}
	page.Count = count(len(page.Rows))
	s.render(w, http.StatusOK, "detail.html", page)
}

// transferLabel says what an owner's transfer was, from the ledger's payee.
func transferLabel(payee string, item bool) string {
	what := "Gold"
	if item {
		what = "Item"
	}
	switch payee {
	case "mail in":
		return what + " mailed in"
	case "mail out":
		return what + " mailed out"
	case "own stock":
		return "Item already held"
	}
	return what + ", " + payee
}

// count formats a number of transactions.
func count(n int) string {
	if n == 1 {
		return "1 transaction"
	}
	return strconv.Itoa(n) + " transactions"
}
