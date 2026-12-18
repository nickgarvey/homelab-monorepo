//go:build replay

// Replay of the flags' commodity p: the own record from 3 units (today)
// against the market fit unless the own record is poor over 10+ units
// (carry's threshold). Run: go test -tags replay -run TestReplayFlagP -v
package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

type brier struct {
	units, sold, sumP, b float64
	posts                int
}

func (a *brier) add(p *ownPost, q float64) {
	s, e := float64(p.Sold), float64(p.Expired)
	a.units += s + e
	a.sold += s
	a.sumP += q * (s + e)
	a.b += s*(1-q)*(1-q) + e*q*q
	a.posts++
}

func (a brier) String() string {
	if a.units == 0 {
		return "none"
	}
	return fmt.Sprintf("%d posts, %.0f units, sold %.1f%%, mean p %.1f%%, Brier %.4f",
		a.posts, a.units, 100*a.sold/a.units, 100*a.sumP/a.units, a.b/a.units)
}

func TestReplayFlagP(t *testing.T) {
	start := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	entries, err := readJournal(start.Add(-FitWindow - Lookback - PostMaxAge))
	if err != nil {
		t.Fatal(err)
	}
	all := matchPosts(entries)
	var idx, houses, items, durs []int
	var times, prices []int64
	earliest := start.Add(-FitWindow - Lookback)
	for i, p := range all {
		if p.Time.Before(earliest) || p.Sold+p.Expired == 0 {
			continue
		}
		idx = append(idx, i)
		houses = append(houses, p.House)
		items = append(items, p.ItemID)
		times = append(times, p.Time.Unix())
		prices = append(prices, p.Price)
		durs = append(durs, p.DurH)
	}
	var rows []postFeature
	if err := runSQL("market_fit.sql", map[string]any{
		"wowah_root": wowahRoot(), "lookback": earliest.Add(-Lookback),
		"idx": idx, "houses": houses, "items": items, "times": times, "prices": prices, "durs": durs,
	}, &rows); err != nil {
		t.Fatal(err)
	}
	feats := map[int]postFeature{}
	for _, r := range rows {
		feats[r.Idx] = r
	}
	byKey := map[[2]int][]*ownPost{}
	for _, p := range all {
		k := [2]int{p.House, p.ItemID}
		byKey[k] = append(byKey[k], p)
	}
	// own is the record at t: posts of the item at the house made in the
	// Lookback before t, their units resolved when the post had ended by t.
	own := func(p *ownPost) OwnSellThrough {
		var s OwnSellThrough
		for _, q := range byKey[[2]int{p.House, p.ItemID}] {
			if !q.Time.Before(p.Time) || q.Time.Before(p.Time.Add(-Lookback)) {
				continue
			}
			s.Listings++
			if !q.end().After(p.Time) {
				s.Sold += int(q.Sold)
				s.Expired += int(q.Expired)
			}
		}
		return s
	}
	type groups struct{ fit, cur, prop brier }
	res := map[string]*groups{}
	g := func(k string) *groups {
		if res[k] == nil {
			res[k] = &groups{}
		}
		return res[k]
	}
	csv := []string{"house,item,t,price,qty,sold,expired,dur,fitp,own_res,own_rate,grp"}
	for day := start; day.Before(end); day = day.Add(24 * time.Hour) {
		fits := fitMarket(all, feats, day)
		for i, p := range all {
			f, ok := feats[i]
			if !ok || f.Pairs < FitMinPairs || p.Sold+p.Expired == 0 || p.Time.Before(day) || !p.Time.Before(day.Add(24*time.Hour)) {
				continue
			}
			fp := fits[p.House].P(f.Buys, f.Ahead, int(p.Qty))
			s := own(p)
			cur, prop := fp, fp
			if s.Enough() {
				cur = s.Rate()
			}
			if s.Poor() {
				prop = s.Rate()
			}
			grp := "none"
			switch {
			case s.Poor():
				grp = "poor"
			case s.Enough():
				grp = "kept"
			}
			csv = append(csv, fmt.Sprintf("%d,%d,%d,%d,%d,%d,%d,%d,%.4f,%d,%.4f,%s", p.House, p.ItemID, p.Time.Unix(), p.Price, p.Qty, p.Sold, p.Expired, p.DurH, fp, s.Resolved(), s.Rate(), grp))
			keys := []string{fmt.Sprintf("%d all", p.House)}
			if s.Poor() {
				keys = append(keys, fmt.Sprintf("%d poor (own under 35%% on 10+ units)", p.House))
			}
			if s.Enough() && !s.Poor() {
				keys = append(keys, fmt.Sprintf("%d differ (own 3-9 units, or 10+ at 35%%+)", p.House))
				if s.Rate() < OwnPoor {
					keys = append(keys, fmt.Sprintf("%d differ, own under 35%% (3-9 units)", p.House))
				} else if s.Resolved() < OwnMinUnits {
					keys = append(keys, fmt.Sprintf("%d differ, own 35%%+ on 3-9 units", p.House))
				} else {
					keys = append(keys, fmt.Sprintf("%d differ, own 35%%+ on 10+ units", p.House))
				}
			}
			for _, k := range keys {
				gr := g(k)
				gr.fit.add(p, fp)
				gr.cur.add(p, cur)
				gr.prop.add(p, prop)
			}
		}
	}
	if path := os.Getenv("REPLAY_CSV"); path != "" {
		if err := os.WriteFile(path, []byte(strings.Join(csv, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, h := range []int{116, 110} {
		for _, k := range []string{"all", "differ (own 3-9 units, or 10+ at 35%+)", "differ, own under 35% (3-9 units)", "differ, own 35%+ on 3-9 units", "differ, own 35%+ on 10+ units", "poor (own under 35% on 10+ units)"} {
			gr := res[fmt.Sprintf("%d %s", h, k)]
			if gr == nil {
				continue
			}
			t.Logf("%d %s\n  fit only:        %s\n  current (own@3): %s\n  proposed (a):    %s", h, k, gr.fit, gr.cur, gr.prop)
		}
	}
}
