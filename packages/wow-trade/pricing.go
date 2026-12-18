// `wow-trade pricing`: how the Selling tab's post-time prices do. The addon
// logs each auction posted with a post-time price (Advice.lua's LogPost,
// `wow-addons post-log`): the price it suggested, the best without the cost
// floor, the price the user posted, and the model's p and expected profit
// at each. Each logged post is matched to its Journalator post (same item,
// house and unit price, within PricingMatchWindow) and that post to its
// outcome: the seller invoice that sold it, or the failure (expired or
// cancelled) that ended it. The report sets the user's prices against the
// suggestions, the model's p against what sold, and says how often the cost
// floor bound (the doc's "In-game advice", Post-time price).
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
)

// PricingMatchWindow is how far apart in time a logged post and its
// Journalator post may be.
const PricingMatchWindow = 5 * 60 // seconds

// PostLog is one line of `wow-addons post-log`.
type PostLog struct {
	T           int64    `json:"t"`
	Character   *string  `json:"character"`
	Item        int      `json:"item"`
	Suffix      int      `json:"suffix"`
	House       int      `json:"house"`
	Hours       int      `json:"hours"`
	Qty         int      `json:"qty"`
	Posted      int64    `json:"posted"`
	PostedP     float64  `json:"posted_p"`
	PostedNet   int64    `json:"posted_net"`
	PostedEV    float64  `json:"posted_ev"`
	PostedAhead int      `json:"posted_ahead"`
	Advice      int64    `json:"advice"`
	Cost        int64    `json:"cost"`
	Deposit     int64    `json:"deposit"`
	Suggested   *int64   `json:"suggested"`
	SuggestedP  *float64 `json:"suggested_p"`
	SuggestedEV *float64 `json:"suggested_ev"`
	Free        *int64   `json:"free"`
	FreeP       *float64 `json:"free_p"`
	FreeEV      *float64 `json:"free_ev"`
	Asks        []int64  `json:"asks"`
}

// PricedPost is a logged post with its outcome.
type PricedPost struct {
	PostLog
	Name string `json:"name"`
	// Followed: posted at the suggested price.
	Followed bool `json:"followed"`
	// Outcome: sold, expired, cancelled, open (no outcome yet) or unmatched
	// (no Journalator post found for it).
	Outcome string `json:"outcome"`
	// HoursToSale is from the post to the seller invoice (sold only).
	HoursToSale float64 `json:"hours_to_sale,omitempty"`
	// Realised: sold, the price after the cut less what the copy cost;
	// expired or cancelled, minus the deposit. 0 while open.
	Realised int64 `json:"realised"`
}

// PricingGroup is the posts of one kind (followed or overridden).
type PricingGroup struct {
	Posts      int     `json:"posts"`
	Sold       int     `json:"sold"`
	Expired    int     `json:"expired"`
	Cancelled  int     `json:"cancelled"`
	Open       int     `json:"open"`
	MeanP      float64 `json:"mean_p"`       // the model's p at the posted price, over sold and expired
	SoldShare  float64 `json:"sold_share"`   // sold ÷ (sold + expired)
	Realised   int64   `json:"realised"`     // over sold, expired and cancelled
	PerResolve int64   `json:"per_resolved"` // Realised ÷ (sold + expired + cancelled)
}

// PricingBucket is the calibration of one band of the model's p.
type PricingBucket struct {
	Lo, Hi    float64
	Posts     int     `json:"posts"` // sold or expired
	MeanP     float64 `json:"mean_p"`
	SoldShare float64 `json:"sold_share"`
}

// PricingReport is the output of `wow-trade pricing`.
type PricingReport struct {
	Since      time.Time       `json:"since"`
	Posts      []PricedPost    `json:"posts"`
	Followed   PricingGroup    `json:"followed"`
	Overridden PricingGroup    `json:"overridden"`
	Buckets    []PricingBucket `json:"calibration"`
	// FloorBound: posts whose best price without the cost floor was another
	// price; FloorGap the expected profit the floor gave up over them.
	FloorBound int      `json:"floor_bound"`
	FloorGap   float64  `json:"floor_gap"`
	Unmatched  int      `json:"unmatched"`
	Notes      []string `json:"notes"`
}

// readPostLog runs `wow-addons post-log`.
func readPostLog() ([]PostLog, error) {
	cmd := exec.Command("wow-addons", "post-log")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("wow-addons post-log: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return parsePostLog(&stdout)
}

func parsePostLog(r io.Reader) ([]PostLog, error) {
	var out []PostLog
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var p PostLog
		if err := json.Unmarshal(line, &p); err != nil {
			return nil, fmt.Errorf("wow-addons post-log: %v", err)
		}
		out = append(out, p)
	}
	return out, sc.Err()
}

// keyHasSuffix is whether a journal key ("<id>" or "<id>:<bonus ids>") is
// of the suffix (0: any key of the item).
func keyHasSuffix(key string, suffix int) bool {
	if suffix == 0 {
		return true
	}
	_, b, _ := strings.Cut(normKey(key), ":")
	for _, f := range strings.FieldsFunc(b, func(r rune) bool { return r == ',' || r == ';' }) {
		if n, err := strconv.Atoi(f); err == nil && n == suffix {
			return true
		}
	}
	return false
}

// jpost is a Journalator post of one auction, and what became of it.
type jpost struct {
	item, house int
	key         string
	name        string
	t           int64
	unit        int64
	durationH   int
	outcome     string // "" while open
	outcomeT    int64
	claimed     bool // by a logged post
}

// matchOutcomes gives each Journalator post of an auction its outcome:
// each seller invoice, in time order, the earliest open post of the item at
// the house before it at the invoice's unit price, else the earliest open
// post; each expiry the earliest open post whose listing had run out by
// then (an hour's slack), else the earliest; each cancel the earliest open
// post. Pure.
func matchOutcomes(es []Entry) []*jpost {
	var posts []*jpost
	type event struct {
		e    Entry
		kind string
	}
	var evs []event
	for _, e := range es {
		if e.ItemID == nil || e.House == nil {
			continue
		}
		switch {
		case e.Section == "Posting" && e.Buyout > 0:
			for i := 0; i < max(e.Count, 1); i++ {
				posts = append(posts, &jpost{item: *e.ItemID, house: *e.House, key: e.Key, name: e.ItemName, t: e.Time, unit: e.Buyout, durationH: e.DurationH})
			}
		case e.Section == "Invoices" && e.InvoiceType == "seller":
			evs = append(evs, event{e, "sold"})
		case e.Section == "Failures" && (e.FailedType == "expired" || e.FailedType == "cancelled"):
			evs = append(evs, event{e, e.FailedType})
		}
	}
	sort.SliceStable(posts, func(i, j int) bool { return posts[i].t < posts[j].t })
	sort.SliceStable(evs, func(i, j int) bool { return evs[i].e.Time < evs[j].e.Time })
	for _, ev := range evs {
		e := ev.e
		var unit int64
		if ev.kind == "sold" && e.Count > 0 {
			unit = e.Value / int64(e.Count)
		}
		for n := 0; n < max(e.Count, 1); n++ {
			var first, best *jpost
			for _, p := range posts {
				if p.outcome != "" || p.item != *e.ItemID || p.house != *e.House || p.t > e.Time ||
					(e.Key != "" && normKey(p.key) != normKey(e.Key) && strings.Contains(normKey(e.Key), ":")) {
					continue
				}
				if first == nil {
					first = p
				}
				if best == nil && ((ev.kind == "sold" && p.unit == unit) ||
					(ev.kind == "expired" && p.durationH > 0 && p.t+int64(p.durationH)*3600 <= e.Time+3600)) {
					best = p
				}
			}
			if best == nil {
				best = first
			}
			if best == nil {
				break
			}
			best.outcome, best.outcomeT = ev.kind, e.Time
		}
	}
	return posts
}

// pricePosts matches each logged post to its Journalator post and outcome.
// Pure.
func pricePosts(logs []PostLog, posts []*jpost) []PricedPost {
	out := make([]PricedPost, 0, len(logs))
	for _, l := range logs {
		pp := PricedPost{PostLog: l, Outcome: "unmatched"}
		pp.Followed = l.Suggested != nil && *l.Suggested == l.Posted
		var match *jpost
		for _, p := range posts {
			if p.claimed || p.item != l.Item || p.house != l.House || p.unit != l.Posted ||
				!keyHasSuffix(p.key, l.Suffix) || abs64(p.t-l.T) > PricingMatchWindow {
				continue
			}
			if match == nil || abs64(p.t-l.T) < abs64(match.t-l.T) {
				match = p
			}
		}
		if match != nil {
			match.claimed = true
			pp.Name = match.name
			pp.Outcome = match.outcome
			if pp.Outcome == "" {
				pp.Outcome = "open"
			}
			switch pp.Outcome {
			case "sold":
				pp.HoursToSale = round1(float64(match.outcomeT-match.t) / 3600)
				pp.Realised = int64(math.Floor(float64(l.Posted)*(1-cut(l.House)))) - l.Cost
			case "expired", "cancelled":
				pp.Realised = -l.Deposit
			}
		}
		out = append(out, pp)
	}
	return out
}

func abs64(x int64) int64 {
	if x < 0 {
		return -x
	}
	return x
}

// pricingBands are the calibration's bands of p (AuctionMaxP caps it).
var pricingBands = [][2]float64{{0, 0.1}, {0.1, 0.2}, {0.2, 0.3}, {0.3, 0.45}, {0.45, AuctionMaxP + 0.01}}

// summarisePricing fills the report's groups, calibration and floor counts.
// Pure.
func summarisePricing(r *PricingReport) {
	group := func(g *PricingGroup, p PricedPost) {
		g.Posts++
		switch p.Outcome {
		case "sold":
			g.Sold++
		case "expired":
			g.Expired++
		case "cancelled":
			g.Cancelled++
		case "open":
			g.Open++
		}
		if p.Outcome == "sold" || p.Outcome == "expired" {
			g.MeanP += p.PostedP
		}
		if p.Outcome == "sold" || p.Outcome == "expired" || p.Outcome == "cancelled" {
			g.Realised += p.Realised
		}
	}
	bs := make([]PricingBucket, len(pricingBands))
	for i, b := range pricingBands {
		bs[i].Lo, bs[i].Hi = b[0], b[1]
	}
	for _, p := range r.Posts {
		if p.Outcome == "unmatched" {
			r.Unmatched++
			continue
		}
		if p.Followed {
			group(&r.Followed, p)
		} else {
			group(&r.Overridden, p)
		}
		if p.Free != nil && (p.Suggested == nil || *p.Free != *p.Suggested) {
			r.FloorBound++
			if p.FreeEV != nil {
				sug := 0.0
				if p.SuggestedEV != nil {
					sug = *p.SuggestedEV
				}
				r.FloorGap += *p.FreeEV - sug
			}
		}
		if p.Outcome == "sold" || p.Outcome == "expired" {
			for i := range bs {
				if p.PostedP >= bs[i].Lo && p.PostedP < bs[i].Hi {
					bs[i].Posts++
					bs[i].MeanP += p.PostedP
					if p.Outcome == "sold" {
						bs[i].SoldShare++
					}
				}
			}
		}
	}
	for _, g := range []*PricingGroup{&r.Followed, &r.Overridden} {
		if n := g.Sold + g.Expired; n > 0 {
			g.MeanP = round2(g.MeanP / float64(n))
			g.SoldShare = round2(float64(g.Sold) / float64(n))
		}
		if n := g.Sold + g.Expired + g.Cancelled; n > 0 {
			g.PerResolve = g.Realised / int64(n)
		}
	}
	for i := range bs {
		if bs[i].Posts > 0 {
			bs[i].MeanP = round2(bs[i].MeanP / float64(bs[i].Posts))
			bs[i].SoldShare = round2(bs[i].SoldShare / float64(bs[i].Posts))
		}
	}
	r.Buckets = bs
	r.FloorGap = math.Round(r.FloorGap)
}

// runPricing is `wow-trade pricing`.
func runPricing(now time.Time, since time.Duration) (*PricingReport, error) {
	r := &PricingReport{Since: now.Add(-since).UTC()}
	logs, err := readPostLog()
	if err != nil {
		return nil, err
	}
	var kept []PostLog
	for _, l := range logs {
		if l.T >= r.Since.Unix() {
			kept = append(kept, l)
		}
	}
	// Posts from a day before the window, so a logged post's Journalator
	// post is there; outcomes up to now.
	es, err := readJournal(r.Since.Add(-24 * time.Hour))
	if err != nil {
		return nil, err
	}
	r.Posts = pricePosts(kept, matchOutcomes(es))
	summarisePricing(r)
	if len(kept) == 0 {
		r.Notes = append(r.Notes, "no posts logged in the window: the Selling tab logs an auction posted after its live search gave a post-time price; the log is saved at /reload or logout")
	}
	return r, nil
}

func writePricingMarkdown(w io.Writer, r *PricingReport) {
	fmt.Fprintf(w, "## Post-time prices since %s\n\n", r.Since.Format("2006-01-02 15:04 UTC"))
	for _, n := range r.Notes {
		fmt.Fprintf(w, "- %s\n", n)
	}
	fmt.Fprintf(w, "- %d posts logged; %d without a Journalator post (logs older than the post log, or not yet saved: /reload).\n", len(r.Posts), r.Unmatched)
	fmt.Fprintf(w, "- The cost floor (nets at least %s) changed the price of %d posts; the model's expected profit given up: %s.\n\n",
		money(MinNetSale), r.FloorBound, money(int64(r.FloorGap)))
	fmt.Fprintln(w, "Realised per post: a sale nets the price after the cut less what the copy cost; an expiry or cancel loses its deposit. Sold share and mean p are over posts that sold or expired.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| Posted at | Posts | Sold | Expired | Cancelled | Open | Mean p | Sold share | Realised | Per resolved |")
	fmt.Fprintln(w, "|---|---|---|---|---|---|---|---|---|---|")
	for _, x := range []struct {
		name string
		g    PricingGroup
	}{{"the suggestion", r.Followed}, {"another price", r.Overridden}} {
		fmt.Fprintf(w, "| %s | %d | %d | %d | %d | %d | %.2f | %.2f | %s | %s |\n", x.name, x.g.Posts, x.g.Sold, x.g.Expired,
			x.g.Cancelled, x.g.Open, x.g.MeanP, x.g.SoldShare, money(x.g.Realised), money(x.g.PerResolve))
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Calibration: the model's p at the posted price against the share that sold within the listing.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| p band | Posts | Mean p | Sold share |")
	fmt.Fprintln(w, "|---|---|---|---|")
	for _, b := range r.Buckets {
		fmt.Fprintf(w, "| %.2f-%.2f | %d | %.2f | %.2f |\n", b.Lo, math.Min(b.Hi, AuctionMaxP), b.Posts, b.MeanP, b.SoldShare)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| Posted (UTC) | Item | House | Advice | Suggested | Without floor | Posted | p | Ahead | Outcome | Hours | Realised |")
	fmt.Fprintln(w, "|---|---|---|---|---|---|---|---|---|---|---|---|")
	cell := func(v *int64) string {
		if v == nil {
			return "-"
		}
		return money(*v)
	}
	for i := len(r.Posts) - 1; i >= 0; i-- {
		p := r.Posts[i]
		name := p.Name
		if name == "" {
			name = strconv.Itoa(p.Item)
		}
		hours := "-"
		if p.Outcome == "sold" {
			hours = strconv.FormatFloat(p.HoursToSale, 'f', 1, 64)
		}
		fmt.Fprintf(w, "| %s | %s | %d | %s | %s | %s | %s | %.2f | %d | %s | %s | %s |\n",
			time.Unix(p.T, 0).UTC().Format("01-02 15:04"), name, p.House, money(p.Advice), cell(p.Suggested), cell(p.Free),
			money(p.Posted), p.PostedP, p.PostedAhead, p.Outcome, hours, money(p.Realised))
	}
	fmt.Fprintln(w)
}
