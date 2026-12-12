# Estimates gear sales without judging single listings: a copy that is not the cheapest of its item and suffix is not bought, so its hourly vanish rate is the cancel rate; the cheapest copy's vanish rate above that is the buy rate. Per house, quality and price band, against the sale counts of the strict rule.
"""Usage: python hazard.py WORK.duckdb

WORK.duckdb from gear-model/nn/dataset.py (tables auctions, snaps, snap_var,
vf). Only listings seen with LONG or VERY_LONG time left at a snapshot count
(they cannot expire before the next one), priced over 1.25x the vendor price
like strict sales (under it, bots buy to vendor). Per group:
  h_cheap  share of cheapest-copy sightings gone by the next snapshot
  h_other  the same for copies with a cheaper copy of their key listed
  buys     (h_cheap - h_other) x cheapest sightings: the estimated sales
  strict   strict sales (auctions.sql) in the group, for comparison
Assumes sellers cancel the cheapest copy as often as the others.
"""
import sys

import duckdb
import pandas as pd


def main():
    con = duckdb.connect(sys.argv[1], read_only=True)
    con.execute("SET TimeZone = 'UTC'")
    q = """
    WITH s AS (SELECT house, snapshot_time, nxt FROM snaps WHERE nxt IS NOT NULL),
    sight AS (
      -- each auction at each snapshot it was seen at, rebuilt from its life: seen from first_seen to
      -- last_seen; time left at that snapshot is approximated from the life's first and last
      SELECT a.house, a.auction_id, a.item_id, a.bonus, a.unit_price, a.vendor_price, s.snapshot_time,
             s.snapshot_time = a.last_seen AND a.vanished AS gone,
             CASE WHEN s.snapshot_time = a.last_seen THEN a.last_time_left ELSE a.first_time_left END AS tl
      FROM auctions a JOIN s ON s.house = a.house AND s.snapshot_time BETWEEN a.first_seen AND a.last_seen),
    x AS (
      SELECT g.*, g.unit_price <= v.min_price AS cheapest, f.quality,
             CASE WHEN g.unit_price < 10000 THEN '<1g' WHEN g.unit_price < 50000 THEN '1-5g'
                  WHEN g.unit_price < 200000 THEN '5-20g' ELSE '20g+' END AS band
      FROM sight g
      JOIN snap_var v ON v.house = g.house AND v.snapshot_time = g.snapshot_time AND v.item_id = g.item_id
                     AND v.bonus = g.bonus
      LEFT JOIN vf f ON f.item_id = g.item_id AND f.bonus = g.bonus
      WHERE g.tl IN ('LONG', 'VERY_LONG') AND (g.vendor_price IS NULL OR g.unit_price > 1.25 * g.vendor_price))
    SELECT house, quality, band,
           count(*) FILTER (cheapest) AS n_cheap, avg(gone::INT) FILTER (cheapest) AS h_cheap,
           count(*) FILTER (NOT cheapest) AS n_other, avg(gone::INT) FILTER (NOT cheapest) AS h_other
    FROM x GROUP BY ALL
    """
    h = con.sql(q).df()
    strict = con.sql("""
      SELECT a.house, f.quality,
             CASE WHEN a.unit_price < 10000 THEN '<1g' WHEN a.unit_price < 50000 THEN '1-5g'
                  WHEN a.unit_price < 200000 THEN '5-20g' ELSE '20g+' END AS band,
             count(*) FILTER (a.sale_strict) AS strict
      FROM auctions a LEFT JOIN vf f USING (item_id, bonus) GROUP BY ALL""").df()
    h = h.merge(strict, on=['house', 'quality', 'band'], how='left')
    h['buys'] = ((h.h_cheap - h.h_other).clip(lower=0) * h.n_cheap).round()
    h['sale_share_of_cheap_vanish'] = ((h.h_cheap - h.h_other) / h.h_cheap).round(3)
    h = h[h.n_cheap >= 2000].sort_values(['house', 'quality', 'band'])
    pd.set_option('display.width', 200)
    print(h.round(4).to_string(index=False))
    t = h.groupby('house')[['buys', 'strict']].sum()
    print('\ntotals (groups shown):')
    print(t.to_string())


if __name__ == '__main__':
    main()
