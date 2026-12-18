// The market chance a commodity unit sells in one listing, fitted each run
// on the user's own recent posts: p = a + b × ln(buys per interval ÷ (units
// ahead + ours)), the doc's "Allocation", Market p.
package main

import (
	"fmt"
	"math"
	"sort"
	"time"
)

// MarketFit is one house's fit. Without OK the capped ratio
// (pSellMarketRaw) stands in.
type MarketFit struct {
	OK    bool
	A, B  float64
	Units int     // resolved units the fit rests on
	Posts int     // posts the fit rests on
	Sold  float64 // their sell-through, sold ÷ (sold + expired)
}

// P is the chance a unit sells within one listing, given the interval's
// buys, the units priced under ours and our quantity.
func (f MarketFit) P(buysPerInterval float64, ahead int64, qty int) float64 {
	if !f.OK {
		return pSellMarketRaw(buysPerInterval, ahead, qty)
	}
	if qty <= 0 {
		return 0
	}
	return clamp(f.A+f.B*fitX(buysPerInterval, ahead, int64(qty)), FitPMin, MaxPSell)
}

// fitX is the ratio the fit takes: buys over the queue to sell through,
// on a log scale. No buys is taken as 0.01 a listing.
func fitX(buys float64, ahead, qty int64) float64 {
	return math.Log(math.Max(buys, 0.01) / float64(ahead+qty))
}

func clamp(x, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, x)) }

// pSellMarket is the fitted chance at a house, or the capped ratio where
// fits has none.
func pSellMarket(fits map[int]MarketFit, house int, buysPerInterval float64, ahead int64, qty int) (float64, string) {
	f := fits[house]
	if f.OK {
		return f.P(buysPerInterval, ahead, qty), "market fit"
	}
	return pSellMarketRaw(buysPerInterval, ahead, qty), "market"
}

// String says what the fit rests on, for the reports' notes.
func (f MarketFit) String() string {
	if !f.OK {
		return fmt.Sprintf("%d resolved units, under %d: the capped ratio stands in", f.Units, FitMinUnits)
	}
	return fmt.Sprintf("p = %.2f + %.3f × ln(buys per interval ÷ (ahead + ours)), on %d posts, %d resolved units, %.0f%% sold",
		f.A, f.B, f.Posts, f.Units, f.Sold*100)
}

// ownPost is one post of a commodity and what came of its units: sold and
// expired from the sale invoices and failures matched to it.
type ownPost struct {
	House, ItemID int
	Time          time.Time
	Price         int64 // unit price
	Qty           int64
	DurH          int
	Sold, Expired int64
	Cancelled     int64
	rem           int64
}

func (p *ownPost) end() time.Time { return p.Time.Add(time.Duration(p.DurH) * time.Hour) }

// matchPosts follows each post to its outcome. Journalator stamps sales and
// failures when the mail is read, not when they happened, so each is given
// to one post that could have made it, units at most the post's:
//   - a sale: the newest post at the same unit price whose listing (plus 2h)
//     covers the stamp, else the newest earlier one at that price;
//   - an expiry: the oldest post that had ended by the stamp (10 minutes'
//     slack), one with exactly the units left first;
//   - a cancel: the same, among posts up at the stamp, so its units come off.
//
// Only posts at a known house count. Measured on 116 from 2026-12-02 to
// 12-11, under 2% of units went unmatched.
func matchPosts(entries []Entry) []*ownPost {
	type event struct {
		t     time.Time
		kind  byte // 'S', 'E', 'C'
		item  int
		house int
		price int64
		qty   int64
	}
	byKey := map[[2]int][]*ownPost{}
	var posts []*ownPost
	var evs []event
	for _, e := range entries {
		if e.ItemID == nil || e.Count <= 0 {
			continue
		}
		t := time.Unix(e.Time, 0).UTC()
		switch e.Section {
		case "Posting":
			if e.House == nil {
				continue
			}
			d := e.DurationH
			if d == 0 {
				d = 8
			}
			p := &ownPost{House: *e.House, ItemID: *e.ItemID, Time: t, Price: e.Buyout, Qty: int64(e.Count), DurH: d, rem: int64(e.Count)}
			posts = append(posts, p)
			k := [2]int{p.House, p.ItemID}
			byKey[k] = append(byKey[k], p)
		case "Invoices":
			if e.InvoiceType != "seller" || e.Value <= 0 {
				continue
			}
			evs = append(evs, event{t, 'S', *e.ItemID, saleHouse(e), e.Value / int64(e.Count), int64(e.Count)})
		case "Failures":
			if e.House == nil {
				continue
			}
			k := byte('C')
			if e.FailedType == "expired" {
				k = 'E'
			}
			evs = append(evs, event{t, k, *e.ItemID, *e.House, 0, int64(e.Count)})
		}
	}
	sort.SliceStable(evs, func(i, j int) bool { return evs[i].t.Before(evs[j].t) })
	const reach = 3 * 24 * time.Hour
	for _, ev := range evs {
		cands := byKey[[2]int{ev.house, ev.item}]
		q := ev.qty
		for q > 0 {
			var best *ownPost
			switch ev.kind {
			case 'S':
				for _, p := range cands {
					if p.rem > 0 && p.Price == ev.price && !p.Time.After(ev.t) && !ev.t.After(p.end().Add(2*time.Hour)) &&
						(best == nil || p.Time.After(best.Time)) {
						best = p
					}
				}
				if best == nil {
					for _, p := range cands {
						if p.rem > 0 && p.Price == ev.price && !p.Time.After(ev.t) && !ev.t.After(p.Time.Add(reach)) &&
							(best == nil || p.Time.After(best.Time)) {
							best = p
						}
					}
				}
			default:
				for _, p := range cands {
					ok := p.rem > 0 && !ev.t.After(p.Time.Add(reach))
					if ev.kind == 'E' {
						ok = ok && !p.end().After(ev.t.Add(10*time.Minute))
					} else {
						ok = ok && !p.Time.After(ev.t)
					}
					if !ok {
						continue
					}
					exact, bestExact := p.rem == q, best != nil && best.rem == q
					if best == nil || (exact && !bestExact) || (exact == bestExact && p.Time.Before(best.Time)) {
						best = p
					}
				}
			}
			if best == nil {
				break
			}
			m := min(q, best.rem)
			best.rem -= m
			q -= m
			switch ev.kind {
			case 'S':
				best.Sold += m
			case 'E':
				best.Expired += m
			case 'C':
				best.Cancelled += m
			}
		}
	}
	return posts
}

// postFeature is the market a post met, from the collector: buys per
// interval of its length over the lookback before it, the units priced
// under it when it went up, and the snapshot pairs those buys rest on.
type postFeature struct {
	Idx   int     `json:"idx"`
	Buys  float64 `json:"buys"`
	Ahead int64   `json:"ahead"`
	Pairs int     `json:"pairs"`
}

// fitMarket fits, per house, the posts made over the last FitWindow whose
// units have resolved (sold or expired), weighted by those units: least
// squares of the share sold on fitX.
func fitMarket(posts []*ownPost, feats map[int]postFeature, now time.Time) map[int]MarketFit {
	type acc struct {
		w, wx, wy, wxx, wxy, sold float64
		posts                     int
	}
	accs := map[int]*acc{}
	for i, p := range posts {
		f, ok := feats[i]
		res := p.Sold + p.Expired
		if !ok || res == 0 || f.Pairs < FitMinPairs || p.Time.Before(now.Add(-FitWindow)) || p.end().Add(time.Hour).After(now) {
			continue
		}
		a := accs[p.House]
		if a == nil {
			a = &acc{}
			accs[p.House] = a
		}
		w, x, y := float64(res), fitX(f.Buys, f.Ahead, p.Qty), float64(p.Sold)/float64(res)
		a.w += w
		a.wx += w * x
		a.wy += w * y
		a.wxx += w * x * x
		a.wxy += w * x * y
		a.sold += float64(p.Sold)
		a.posts++
	}
	out := map[int]MarketFit{}
	for h, a := range accs {
		f := MarketFit{Units: int(a.w), Posts: a.posts, Sold: a.sold / a.w}
		if f.Units >= FitMinUnits {
			mx, my := a.wx/a.w, a.wy/a.w
			if v := a.wxx/a.w - mx*mx; v > 0 {
				f.B = (a.wxy/a.w - mx*my) / v
			}
			// A falling slope says the ratio carries no signal there: the
			// house's sell-through stands for every item.
			f.B = math.Max(0, f.B)
			f.A, f.OK = my-f.B*mx, true
		}
		out[h] = f
	}
	return out
}

// marketFits reads the market each post met and fits every house. The
// houses with too few resolved units come back without OK.
func marketFits(entries []Entry, now time.Time) (map[int]MarketFit, error) {
	all := matchPosts(entries)
	var houses, items, durs []int
	var times, prices []int64
	var idx []int
	for i, p := range all {
		if p.Time.Before(now.Add(-FitWindow)) || p.Sold+p.Expired == 0 {
			continue
		}
		idx = append(idx, i)
		houses = append(houses, p.House)
		items = append(items, p.ItemID)
		times = append(times, p.Time.Unix())
		prices = append(prices, p.Price)
		durs = append(durs, p.DurH)
	}
	if len(idx) == 0 {
		return map[int]MarketFit{}, nil
	}
	var rows []postFeature
	err := runSQL("market_fit.sql", map[string]any{
		"wowah_root": wowahRoot(), "lookback": now.Add(-FitWindow - Lookback),
		"idx": idx, "houses": houses, "items": items, "times": times, "prices": prices, "durs": durs,
	}, &rows)
	if err != nil {
		return nil, err
	}
	feats := map[int]postFeature{}
	for _, r := range rows {
		feats[r.Idx] = r
	}
	return fitMarket(all, feats, now), nil
}

// fitNotes are the reports' lines on the fits.
func fitNotes(fits map[int]MarketFit, err error, houses ...int) []string {
	if err != nil {
		return []string{"market p fit failed (" + err.Error() + "): the capped ratio stands in"}
	}
	var out []string
	for _, h := range houses {
		f, ok := fits[h]
		if !ok {
			out = append(out, fmt.Sprintf("market p on %d: no resolved posts in the last %s: the capped ratio stands in", h, FitWindow))
			continue
		}
		out = append(out, fmt.Sprintf("market p on %d: %s", h, f))
	}
	return out
}
