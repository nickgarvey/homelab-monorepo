//go:build replay

// Replay of the cancel advice's gain on every check since REPLAY_FROM
// (default 2026-12-09): each of the bank alt's commodity listings buried at a
// check (the units ahead take longer to buy than its time left, 2h+ left),
// rebuilt from its posts and the hourly snapshots, and followed for
// REPLAY_HORIZON (default 24h). The ones the user cancelled at the check
// are set against the same item at the same house and queue band left
// alone at other checks, next to what the gain before 2026-12-18 (each unit
// sold at the front counted against its vendor price) and the gain now
// (against what it expects relisted, laterFor) said. Run:
//
//	go test -tags replay -run TestReplayCancelGain -v
package main

import (
	"fmt"
	"math"
	"math/rand"
	"os"
	"sort"
	"testing"
	"time"
)

const replayCancelSQL = `
SET TimeZone = 'UTC';
CREATE TEMP TABLE p AS
  SELECT unnest(getvariable('idx')) AS idx, unnest(getvariable('items')) AS item,
         unnest(getvariable('houses')) AS house, unnest(getvariable('times')) AS t,
         unnest(getvariable('prices')) AS price, unnest(getvariable('qtys')) AS qty;
CREATE TEMP TABLE a AS
  SELECT house, snapshot_time, auction_id, item_id, quantity, unit_price AS price
  FROM read_parquet([getvariable('wowah_root') || '/listings/house=110/*/commodities-*.parquet',
                     getvariable('wowah_root') || '/listings/house=116/*/commodities-*.parquet'],
                    hive_partitioning = true, union_by_name = true)
  WHERE date >= getvariable('since')::DATE AND snapshot_time >= getvariable('since')
    AND item_id IN (SELECT DISTINCT item FROM p) AND unit_price > 0;
CREATE TEMP TABLE f AS
  SELECT house, auction_id, item_id, min(snapshot_time) AS first,
         arg_min(quantity, snapshot_time) AS q0, arg_min(price, snapshot_time) AS p0
  FROM a GROUP BY ALL;
CREATE TEMP TABLE c AS
  SELECT p.idx, f.auction_id, epoch(f.first)::BIGINT AS first, f.q0
  FROM p JOIN f ON f.house = p.house AND f.item_id = p.item AND f.p0 = p.price
   AND f.q0 <= p.qty AND f.first > to_timestamp(p.t) AND f.first <= to_timestamp(p.t) + INTERVAL 75 MINUTE;
CREATE TEMP TABLE ours AS SELECT DISTINCT auction_id FROM c;
CREATE TEMP TABLE m AS SELECT a.* FROM a JOIN ours USING (auction_id);
CREATE TEMP TABLE snaps AS SELECT DISTINCT house, snapshot_time FROM a;
CREATE TEMP TABLE pairs AS
  SELECT house, snapshot_time AS t0, lead(snapshot_time) OVER (PARTITION BY house ORDER BY snapshot_time) AS t1 FROM snaps;
-- candidates: post → auction id
SELECT 'c' AS r, idx, auction_id, first AS t, q0 AS qty, 0 AS house, 0 AS item, 0 AS price, 0 AS ahead, 0 AS cheapest FROM c
UNION ALL
-- our listings in each snapshot, with the queue ahead and the cheapest other seller
SELECT 'q', 0, m.auction_id, epoch(m.snapshot_time)::BIGINT, m.quantity, m.house, m.item_id, m.price,
       coalesce((SELECT sum(o.quantity) FROM a o
                 WHERE o.house = m.house AND o.snapshot_time = m.snapshot_time AND o.item_id = m.item_id
                   AND o.auction_id <> m.auction_id
                   AND (o.price < m.price OR (o.price = m.price AND o.auction_id > m.auction_id))), 0)::BIGINT,
       coalesce((SELECT min(o.price) FROM a o
                 WHERE o.house = m.house AND o.snapshot_time = m.snapshot_time AND o.item_id = m.item_id
                   AND o.auction_id NOT IN (SELECT auction_id FROM ours)), 0)
FROM m
UNION ALL
-- real buys: a listing whose quantity went down between two snapshots
SELECT 'f', 0, 0, epoch(x.snapshot_time)::BIGINT, sum(x.quantity - y.quantity)::BIGINT, x.house, x.item_id, 0, 0, 0
FROM a x JOIN pairs p ON p.house = x.house AND p.t0 = x.snapshot_time AND p.t1 IS NOT NULL
JOIN a y ON y.house = x.house AND y.snapshot_time = p.t1 AND y.auction_id = x.auction_id
WHERE y.quantity < x.quantity GROUP BY ALL
UNION ALL
SELECT 'h', 0, 0, epoch(snapshot_time)::BIGINT, 0, house, 0, 0, 0, 0 FROM snaps;
`

type replayRow struct {
	R         string `json:"r"`
	Idx       int    `json:"idx"`
	AuctionID int64  `json:"auction_id"`
	T         int64  `json:"t"`
	Qty       int64  `json:"qty"`
	House     int    `json:"house"`
	Item      int    `json:"item"`
	Price     int64  `json:"price"`
	Ahead     int64  `json:"ahead"`
	Cheapest  int64  `json:"cheapest"`
}

// replayGroup is one item at one house at one check: our units there, the
// buried listings' units, what the user cancelled of them, and what sold
// over the horizon.
type replayGroup struct {
	item, house int
	check       int64
	band        string
	units       float64 // ours of the item at the house at the check
	buried      float64
	cancelled   float64
	sold        float64 // of ours of the item at the house, capped at units
	front       float64 // what the reposts would sell at the front
	pH          float64 // the market's chance a unit relisted sells in the horizon
	net         float64 // a unit's net over the vendor price at the repost price
	deposit     float64 // a unit's deposit at the interval
	oldGain     float64
	newGain     float64
	rule        bool // a buried listing the repost rule (CancelMinNetUnit, CancelMinQueueRatio) takes
}

// replayMatch is one cancelled group against its item's left-alone groups.
type replayMatch struct {
	item                       int
	check                      int64
	rule                       bool
	units, extra, gold         float64
	oldGain, newGain, newCalib float64
}

func queueBand(h float64) string {
	switch {
	case h < 8:
		return "a. 2-8h"
	case h < 24:
		return "b. 8-24h"
	case h < 96:
		return "c. 24-96h"
	}
	return "d. 96h+"
}

func TestReplayCancelGain(t *testing.T) {
	horizon := 24 * time.Hour
	if h, err := time.ParseDuration(os.Getenv("REPLAY_HORIZON")); err == nil {
		horizon = h
	}
	from := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	if v, err := time.Parse("2006-01-02", os.Getenv("REPLAY_FROM")); err == nil {
		from = v
	}
	now := time.Now().UTC()

	entries, err := readJournal(from.Add(-4 * 24 * time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	var mine []Entry
	var lastJournal int64
	for _, e := range entries {
		if sameCharacter(e.Source.Character, BankAlt) {
			mine = append(mine, e)
			lastJournal = max(lastJournal, e.Time)
		}
	}
	posts := matchPosts(mine)
	// Checks: the bank alt's posting at a house, 45 minutes or more apart.
	type check struct {
		house      int
		start, end int64
	}
	var checks []check
	byHouse := map[int][]int64{}
	for _, e := range mine {
		if e.Section == "Posting" && e.House != nil && e.Time >= from.Unix() {
			byHouse[*e.House] = append(byHouse[*e.House], e.Time)
		}
	}
	for h, ts := range byHouse {
		sort.Slice(ts, func(i, j int) bool { return ts[i] < ts[j] })
		c := check{h, ts[0], ts[0]}
		for _, x := range ts[1:] {
			if x-c.end > 45*60 {
				checks = append(checks, c)
				c = check{h, x, x}
			}
			c.end = x
		}
		checks = append(checks, c)
	}

	var idx, items, houses []int
	var times, prices, qtys []int64
	for i, p := range posts {
		if p.Time.Before(from.Add(-3 * 24 * time.Hour)) {
			continue
		}
		idx = append(idx, i)
		items = append(items, p.ItemID)
		houses = append(houses, p.House)
		times = append(times, p.Time.Unix())
		prices = append(prices, p.Price)
		qtys = append(qtys, p.Qty)
	}
	var rows []replayRow
	if err := runSQLText("replay cancel", []byte(replayCancelSQL), map[string]any{
		"wowah_root": wowahRoot(), "since": from.Add(-Lookback),
		"idx": idx, "items": items, "houses": houses, "times": times, "prices": prices, "qtys": qtys,
	}, &rows); err != nil {
		t.Fatal(err)
	}

	type obs struct {
		t, q, price, ahead, cheapest int64
	}
	traj := map[int64][]obs{}
	snaps := map[int][]int64{}
	type cand struct{ auction, first, q0 int64 }
	cands := map[int][]cand{}
	fills := map[[2]int][]obs{} // house/item → (snapshot pair start, units)
	for _, r := range rows {
		switch r.R {
		case "c":
			cands[r.Idx] = append(cands[r.Idx], cand{r.AuctionID, r.T, r.Qty})
		case "q":
			traj[r.AuctionID] = append(traj[r.AuctionID], obs{r.T, r.Qty, r.Price, r.Ahead, r.Cheapest})
		case "f":
			fills[[2]int{r.House, r.Item}] = append(fills[[2]int{r.House, r.Item}], obs{t: r.T, q: r.Qty})
		case "h":
			snaps[r.House] = append(snaps[r.House], r.T)
		}
	}
	end := time.Unix(lastJournal, 0).UTC()
	for h, s := range snaps {
		sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
		snaps[h] = s
		if ls := time.Unix(s[len(s)-1], 0); ls.Before(end) {
			end = ls
		}
	}
	postOf := map[int64]*ownPost{}
	used := map[int64]bool{}
	for _, i := range idx {
		cs := cands[i]
		sort.SliceStable(cs, func(a, b int) bool {
			ea, eb := cs[a].q0 == posts[i].Qty, cs[b].q0 == posts[i].Qty
			if ea != eb {
				return ea
			}
			return cs[a].first < cs[b].first
		})
		for _, c := range cs {
			if !used[c.auction] {
				used[c.auction] = true
				postOf[c.auction] = posts[i]
				break
			}
		}
	}
	t.Logf("from %s, data to %s: %d posts, %d commodity posts matched to an auction id, %d checks",
		from.Format("2006-01-02"), end.Format(time.RFC3339), len(idx), len(postOf), len(checks))

	// Sales of ours, and when each cancelled listing went.
	type sale struct{ t, q int64 }
	sales := map[[2]int][]sale{}
	goneAt := map[int64]int64{} // cancelled listing → the first snapshot without it
	for id, os := range traj {
		sort.Slice(os, func(i, j int) bool { return os[i].t < os[j].t })
		p := postOf[id]
		if p == nil {
			continue
		}
		k := [2]int{p.House, p.ItemID}
		for i := 1; i < len(os); i++ {
			if d := os[i-1].q - os[i].q; d > 0 {
				sales[k] = append(sales[k], sale{os[i].t, d})
			}
		}
		last := os[len(os)-1]
		next := int64(0)
		for _, s := range snaps[p.House] {
			if s > last.t {
				next = s
				break
			}
		}
		if next == 0 {
			continue
		}
		early := time.Unix(next, 0).Before(p.end().Add(-30 * time.Minute))
		switch {
		case early && p.Cancelled > 0:
			goneAt[id] = next
		case early || p.Sold > 0 && p.Expired == 0:
			sales[k] = append(sales[k], sale{next, last.q})
		}
	}
	buysH := func(k [2]int, at int64) float64 {
		var u int64
		for _, f := range fills[k] {
			if f.t < at && f.t >= at-int64(Lookback.Seconds()) {
				u += f.q
			}
		}
		var pairs int
		for _, s := range snaps[k[0]] {
			if s < at && s >= at-int64(Lookback.Seconds()) {
				pairs++
			}
		}
		if pairs == 0 {
			return 0
		}
		return float64(u) / float64(pairs) // snapshots are hourly
	}

	// What a unit relisted expects comes from today's outlook, not the
	// check's: the market p moves slowly.
	recs, err := readPlanRecords(plansDir())
	if err != nil {
		t.Fatal(err)
	}
	intervalH := adviceInterval(recs)
	_, flagItems, _, err := runFlagsWith(now, intervalH)
	if err != nil {
		t.Fatal(err)
	}
	byItem := map[int]FlagItem{}
	for _, it := range flagItems {
		if _, ok := byItem[it.ItemID]; !ok || normKey(it.Key) == fmt.Sprint(it.ItemID) {
			byItem[it.ItemID] = it
		}
	}

	var groups []*replayGroup
	noItem := 0
	for _, c := range checks {
		if time.Unix(c.start, 0).Add(horizon).After(end) {
			continue
		}
		var s int64 // the latest snapshot at or before the check
		for _, x := range snaps[c.house] {
			if x <= c.start {
				s = x
			}
		}
		if s == 0 {
			continue
		}
		byKey := map[int]*replayGroup{}
		for id, os := range traj {
			p := postOf[id]
			if p == nil || p.House != c.house {
				continue
			}
			var o *obs
			for i := range os {
				if os[i].t == s {
					o = &os[i]
				}
			}
			if o == nil || o.q <= 0 {
				continue
			}
			g := byKey[p.ItemID]
			if g == nil {
				g = &replayGroup{item: p.ItemID, house: c.house, check: s}
				byKey[p.ItemID] = g
			}
			g.units += float64(o.q)
			leftH := p.end().Sub(time.Unix(c.start, 0)).Hours()
			bh := buysH([2]int{c.house, p.ItemID}, s)
			if leftH < CancelMinLeftCommodityH || bh <= 0 || o.ahead == 0 {
				continue
			}
			qh := float64(o.ahead) / bh
			if qh <= leftH {
				continue
			}
			it, ok := byItem[p.ItemID]
			if !ok {
				noItem++
				continue
			}
			target := o.price
			if o.cheapest > 0 && o.cheapest < o.price {
				target = o.cheapest
			}
			if band := queueBand(qh); g.band == "" || band > g.band {
				g.band = band
			}
			later := laterFor(it, c.house, intervalH)
			pH, _ := horizonOutcome(outlook(it, c.house, intervalH).PSell, listingsIn(int(horizon.Hours()), intervalH))
			front := math.Min(float64(o.q), CancelFrontH*bh)
			net := float64(netUnit(target, c.house, it.vendorValue()))
			g.buried += float64(o.q)
			g.front += front
			g.pH, g.net, g.deposit = pH, net, float64(later.Deposit)
			if qh >= CancelMinQueueRatio*leftH && net >= float64(CancelMinNetUnit) {
				g.rule = true
			}
			g.oldGain += front * net
			g.newGain += front*(net-float64(later.Unit)) - (float64(o.q)-front)*float64(later.Deposit)
			if at, ok := goneAt[id]; ok && at > s && at <= c.end+3600 {
				g.cancelled += float64(o.q)
			}
		}
		for _, g := range byKey {
			if g.buried == 0 {
				continue
			}
			var sold int64
			for _, x := range sales[[2]int{g.house, g.item}] {
				if x.t > s && x.t <= s+int64(horizon.Seconds()) {
					sold += x.q
				}
			}
			g.sold = math.Min(g.units, float64(sold))
			groups = append(groups, g)
		}
	}

	// Left alone: nothing cancelled; cancelled: half the buried units or more.
	type cell struct{ c, l []*replayGroup }
	cells := map[string]*cell{}
	var allC, allL []*replayGroup
	mixed := 0
	for _, g := range groups {
		k := fmt.Sprintf("%d/%d/%s", g.house, g.item, g.band)
		if cells[k] == nil {
			cells[k] = &cell{}
		}
		switch {
		case g.cancelled == 0:
			cells[k].l = append(cells[k].l, g)
			allL = append(allL, g)
		case g.cancelled >= g.buried/2:
			cells[k].c = append(cells[k].c, g)
			allC = append(allC, g)
		default:
			mixed++
		}
	}
	share := func(gs []*replayGroup) (u, s, ph, f float64) {
		for _, g := range gs {
			u += g.units
			s += g.sold
			ph += g.units * g.pH
			f += g.front
		}
		return
	}
	line := func(name string, gs []*replayGroup) {
		u, s, ph, f := share(gs)
		var og, ng float64
		for _, g := range gs {
			og += g.oldGain
			ng += g.newGain
		}
		if u == 0 {
			t.Logf("%-24s none", name)
			return
		}
		t.Logf("%-24s %4d checks, %6.0f units: sold %4.1f%% (relisting predicts %4.1f%%); front %4.1f%%; gain then %s, now %s",
			name, len(gs), u, 100*s/u, 100*ph/u, 100*f/u, money(int64(og)), money(int64(ng)))
	}
	t.Logf("interval %dh, horizon %s; %d groups, %d mixed left out, %d listings with no item outlook", intervalH, horizon, len(groups), mixed, noItem)
	line("cancelled", allC)
	line("left alone", allL)
	for _, b := range []string{"a. 2-8h", "b. 8-24h", "c. 24-96h", "d. 96h+"} {
		var c, l []*replayGroup
		for _, g := range allC {
			if g.band == b {
				c = append(c, g)
			}
		}
		for _, g := range allL {
			if g.band == b {
				l = append(l, g)
			}
		}
		line(b+" cancelled", c)
		line(b+" left alone", l)
	}

	// Matched by item, house and band: what the cancelled sold over the
	// same cell left alone, in units and in gold (net over the vendor price,
	// less the repost's deposits on what the front doesn't sell), against
	// what each gain said of the same checks.
	calib := 1.0
	if _, s, ph, _ := share(allL); ph > 0 {
		calib = s / ph
	}
	var ms []replayMatch
	for _, ce := range cells {
		if len(ce.c) == 0 || len(ce.l) == 0 {
			continue
		}
		lu, ls, _, _ := share(ce.l)
		for _, g := range ce.c {
			extra := g.sold - g.units*ls/lu
			// the new gain with the relist chance scaled to what left-alone
			// listings really sold
			pc := math.Min(1, g.pH*calib)
			ms = append(ms, replayMatch{g.item, g.check, g.rule, g.units, extra,
				extra*g.net - (g.buried-g.front)*g.deposit, g.oldGain, g.newGain,
				g.front*g.net*(1-pc) - (g.buried-g.front)*g.deposit})
		}
	}
	sum := func(ms []replayMatch) (m replayMatch) {
		for _, x := range ms {
			m.units += x.units
			m.extra += x.extra
			m.gold += x.gold
			m.oldGain += x.oldGain
			m.newGain += x.newGain
			m.newCalib += x.newCalib
		}
		return
	}
	tot := sum(ms)
	t.Logf("relisting calibration: left alone sold %.2fx what the market p predicts", calib)
	t.Logf("matched cancels: %d checks, %.0f units, %+.1f units sold over the same item left alone (%+.1f%%); realised %s; gain then %s, now %s, now calibrated %s",
		len(ms), tot.units, tot.extra, 100*tot.extra/math.Max(tot.units, 1), money(int64(tot.gold)),
		money(int64(tot.oldGain)), money(int64(tot.newGain)), money(int64(tot.newCalib)))
	byIt := map[int][]replayMatch{}
	var its []int
	for _, m := range ms {
		if byIt[m.item] == nil {
			its = append(its, m.item)
		}
		byIt[m.item] = append(byIt[m.item], m)
	}
	if len(its) > 1 {
		r := rand.New(rand.NewSource(1))
		var bs []float64
		for i := 0; i < 2000; i++ {
			var g float64
			for range its {
				for _, m := range byIt[its[r.Intn(len(its))]] {
					g += m.gold
				}
			}
			bs = append(bs, g)
		}
		sort.Float64s(bs)
		t.Logf("realised 90%% interval resampling items (%d items): %s to %s", len(its), money(int64(bs[100])), money(int64(bs[1900])))
	}
	mid := from.Add(end.Sub(from) / 2).Unix()
	var h1, h2 []replayMatch
	for _, m := range ms {
		if m.check < mid {
			h1 = append(h1, m)
		} else {
			h2 = append(h2, m)
		}
	}
	for i, h := range [][]replayMatch{h1, h2} {
		s := sum(h)
		t.Logf("half %d: %d checks, realised %s; gain then %s, now %s, now calibrated %s",
			i+1, len(h), money(int64(s.gold)), money(int64(s.oldGain)), money(int64(s.newGain)), money(int64(s.newCalib)))
	}
	for _, rule := range []bool{true, false} {
		var sel []replayMatch
		for _, m := range ms {
			if m.rule == rule {
				sel = append(sel, m)
			}
		}
		s := sum(sel)
		t.Logf("repost rule %-5v %3d checks, %5.0f units, %+6.1f units sold more; realised %s; gain then %s, now %s",
			rule, len(sel), s.units, s.extra, money(int64(s.gold)), money(int64(s.oldGain)), money(int64(s.newGain)))
	}
	for _, b := range []struct {
		name   string
		lo, hi float64
	}{{"gain now ≥ 35s", float64(MinCancelGain), math.Inf(1)}, {"gain now 0-35s", 0, float64(MinCancelGain)}, {"gain now < 0", math.Inf(-1), 0}} {
		var sel []replayMatch
		for _, m := range ms {
			if m.newGain >= b.lo && m.newGain < b.hi {
				sel = append(sel, m)
			}
		}
		s := sum(sel)
		t.Logf("%-15s %3d checks, %5.0f units, %+6.1f units sold more; realised %s; gain then %s, now %s",
			b.name, len(sel), s.units, s.extra, money(int64(s.gold)), money(int64(s.oldGain)), money(int64(s.newGain)))
	}
}
