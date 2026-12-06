# The XGBoost sell model behind wow-trade's gear p: trains on every labelled gear listing with leak-free item history, recalibrates on the gear screen's own candidates of the last day, and scores gear_model.py's candidates at their list price, as gear_model.py --sell-model xgb.
import math

import numpy as np
import pandas as pd
from sklearn.linear_model import LogisticRegression

import bakeoff as bo
import candreplay

RECAL_ROUTES = ('110->110', '110->116', '116->110')
RECAL_MIN = 500  # replayed candidates needed to fit the recalibration


def recal_x(p, route, lr):
    """The recalibration's inputs: logit of the listing model's p, the route, and log(list / median sale)."""
    p = np.clip(np.asarray(p, dtype=float), 1e-4, 1 - 1e-4)
    route = np.asarray(route)
    cols = [np.log(p / (1 - p))] + [(route == r).astype(float) for r in RECAL_ROUTES]
    cols.append(np.nan_to_num(np.asarray(lr, dtype=float)))
    return np.column_stack(cols)

# History of each listing as of its first sighting: 8h sales and new listings of its key (item+suffix)
# and item, over everything and the last 72h, counting only listings first seen 10h+ before it.
HIST = """
CREATE OR REPLACE TABLE hist AS
WITH a AS (
  SELECT house, auction_id, item_id, bonus, first_seen, unit_price,
         is_new::INT AS n, sale_8h::INT AS s8,
         CASE WHEN sale_8h THEN ln(unit_price) END AS lps
  FROM auctions)
SELECT house, auction_id,
  sum(n) OVER wk AS k_new, sum(s8) OVER wk AS k_s8, sum(lps) OVER wk AS k_lps,
  sum(n) OVER wk3 AS k_new72, sum(s8) OVER wk3 AS k_s872,
  sum(n) OVER wi AS i_new, sum(s8) OVER wi AS i_s8, sum(lps) OVER wi AS i_lps,
  sum(n) OVER wi3 AS i_new72, sum(s8) OVER wi3 AS i_s872
FROM a
WINDOW
  wk  AS (PARTITION BY house, item_id, bonus ORDER BY first_seen
          RANGE BETWEEN UNBOUNDED PRECEDING AND INTERVAL 10 HOUR PRECEDING),
  wk3 AS (PARTITION BY house, item_id, bonus ORDER BY first_seen
          RANGE BETWEEN INTERVAL 82 HOUR PRECEDING AND INTERVAL 10 HOUR PRECEDING),
  wi  AS (PARTITION BY house, item_id ORDER BY first_seen
          RANGE BETWEEN UNBOUNDED PRECEDING AND INTERVAL 10 HOUR PRECEDING),
  wi3 AS (PARTITION BY house, item_id ORDER BY first_seen
          RANGE BETWEEN INTERVAL 82 HOUR PRECEDING AND INTERVAL 10 HOUR PRECEDING)
"""

# The same item's record on the other house, as of the listing.
OTHER = """
CREATE OR REPLACE TABLE hist_other AS
SELECT x.house, x.auction_id,
       count(*) FILTER (o.is_new) AS o_new, count(*) FILTER (o.sale_8h) AS o_s8,
       avg(ln(o.unit_price)) FILTER (o.sale_8h) AS o_lps_mean
FROM auctions x
JOIN auctions o ON o.house <> x.house AND o.item_id = x.item_id
               AND o.first_seen <= x.first_seen - INTERVAL 10 HOUR
WHERE x.is_new
GROUP BY ALL
"""

# The same history as of now (each house's latest snapshot), per key, per item, and per item on
# the other house.
NOW = """
WITH t AS (SELECT house, max(snapshot_time) AS now FROM snaps GROUP BY house),
a AS (SELECT x.*, t.now FROM auctions x JOIN t USING (house)
      WHERE x.first_seen <= t.now - INTERVAL 10 HOUR)
SELECT house, item_id, bonus,
       sum(is_new::INT) AS k_new, sum(sale_8h::INT) AS k_s8,
       sum(CASE WHEN sale_8h THEN ln(unit_price) END) AS k_lps,
       sum(is_new::INT) FILTER (first_seen > now - INTERVAL 82 HOUR) AS k_new72,
       sum(sale_8h::INT) FILTER (first_seen > now - INTERVAL 82 HOUR) AS k_s872
FROM a GROUP BY ALL
"""
NOW_ITEM = NOW.replace('item_id, bonus,', 'item_id,').replace('k_', 'i_')
NOW_OTHER = """
WITH t AS (SELECT house, max(snapshot_time) AS now FROM snaps GROUP BY house)
SELECT CASE x.house WHEN 110 THEN 116 ELSE 110 END AS house, x.item_id,
       count(*) FILTER (x.is_new) AS o_new, count(*) FILTER (x.sale_8h) AS o_s8,
       avg(ln(x.unit_price)) FILTER (x.sale_8h) AS o_lps_mean
FROM auctions x JOIN t ON t.house = (CASE x.house WHEN 110 THEN 116 ELSE 110 END)
WHERE x.first_seen <= t.now - INTERVAL 10 HOUR
GROUP BY ALL
"""


def listings_with_history(gm, a, con, var):
    lf = gm.listing_frame(a, con, var)
    con.execute(HIST)
    con.execute(OTHER)
    h = con.sql("SELECT * FROM hist").df()
    o = con.sql("SELECT * FROM hist_other").df()
    return lf.merge(h, on=['house', 'auction_id'], how='left').merge(o, on=['house', 'auction_id'], how='left')


class SellModel:
    """XGBoost on both houses (item id as a category), early-stopped on the last 24h of labelled
    listings and Platt-calibrated per house on them. That p is about twice too high on the gear
    screen's candidates, which are picked for a gap between the cheapest copy and past sales that
    ordinary listings rarely show; so it is recalibrated on candidates replayed every 4h over those
    24h (candreplay.py), on whether their first 8h listing would have sold."""

    def __init__(self, gm, a, con, var):
        df = listings_with_history(gm, a, con, var)
        df['first_seen'] = pd.to_datetime(df.first_seen, utc=True)
        df = bo.add_hist(df)
        df['sale_8h'] = df.sale_8h.astype(bool)
        cut = df.first_seen.max() - pd.Timedelta('24h')
        tr, va = df[df.first_seen < cut], df[df.first_seen >= cut]
        gm.log(f'xgb sell model: train {len(tr)}, calibrate {len(va)} (from {cut:%Y-%m-%d %H:%M} UTC)')
        self.f = bo.fit_gbm(tr, va, use_ids=True)
        pv = self.f(va)
        self.cal = {h: bo.platt(pv[va.house.values == h], va.sale_8h.values[va.house.values == h].astype(int))
                    for h in (110, 116)}
        y = va.sale_8h.values.astype(int)
        for h in (110, 116):
            m = va.house.values == h
            gm.log(f'  house {h}: calibration-day AUC {bo.roc_auc_score(y[m], pv[m]):.3f}, '
                   f'{m.sum()} listings, {y[m].mean():.1%} sold')
        self.recal = None
        last = pd.Timestamp(con.sql("SELECT max(snapshot_time) FROM snaps").fetchone()[0])
        last = last.tz_convert('UTC') if last.tzinfo else last.tz_localize('UTC')
        times = pd.date_range(cut.ceil('4h'), last - pd.Timedelta('9h'), freq='4h')
        rc = candreplay.replay(con, times, last)
        if len(rc) >= RECAL_MIN and rc.sold8.nunique() == 2:
            p = self._p(rc)
            self.recal = LogisticRegression(C=1.0, max_iter=2000).fit(
                recal_x(p, rc.route, np.log(rc.list / rc.med)), rc.sold8)
            q = self.recal.predict_proba(recal_x(p, rc.route, np.log(rc.list / rc.med)))[:, 1]
            gm.log(f'  recalibration: {len(rc)} candidates over {rc.t.nunique()} times, {rc.sold8.mean():.1%} sold '
                   f'in 8h; listing model said {p.mean():.1%}, recalibrated {q.mean():.1%}')
            for r in RECAL_ROUTES:
                m = rc.route.values == r
                if m.any():
                    gm.log(f'    {r}: {m.sum()} candidates, {rc.sold8.values[m].mean():.1%} sold, '
                           f'said {p[m].mean():.1%}, recalibrated {q[m].mean():.1%}')
        else:
            gm.log(f'  WARNING: no recalibration ({len(rc)} replayed candidates); p is the listing model\'s, '
                   'about twice too high on candidates')
        self.k = con.sql(NOW).df().set_index(['house', 'item_id', 'bonus'])
        self.i = con.sql(NOW_ITEM).df().set_index(['house', 'item_id'])
        self.o = con.sql(NOW_OTHER).df().set_index(['house', 'item_id'])
        self.now = con.sql("SELECT max(snapshot_time) FROM snaps").fetchone()[0]

    def _p(self, d):
        """The listing model's p: XGBoost, Platt-calibrated per house."""
        p = self.f(d)
        res = np.zeros(len(d))
        for h in (110, 116):
            m = d.house.values == h
            if m.any():
                res[m] = self.cal[h](p[m])
        return res

    def score(self, rows):
        """rows: dicts with house, item_id, bonus, route, sale_med, price, quality, slot and
        gear_model.py's base and demand features at that price. Returns p(sale within 8h) per row,
        recalibrated on past candidates when that could be fit."""
        if not rows:
            return np.array([])
        out = []
        for r in rows:
            r = dict(r)
            for idx, frame in ((('house', 'item_id', 'bonus'), self.k), (('house', 'item_id'), self.i),
                               (('house', 'item_id'), self.o)):
                key = tuple(int(r[c]) for c in idx)
                if key in frame.index:
                    r.update(frame.loc[key].to_dict())
            out.append(r)
        d = pd.DataFrame(out)
        for c in ('k_new', 'k_s8', 'k_lps', 'k_new72', 'k_s872', 'i_new', 'i_s8', 'i_lps', 'i_new72', 'i_s872',
                  'o_new', 'o_s8', 'o_lps_mean'):
            if c not in d:
                d[c] = np.nan
        d['first_seen'] = pd.Timestamp(self.now).tz_convert('UTC') if pd.Timestamp(self.now).tzinfo else pd.Timestamp(self.now, tz='UTC')
        d['is_cheapest'] = True
        d = bo.add_hist(d)
        p = self._p(d)
        if self.recal is None:
            return p
        lr = np.log(d.unit_price.astype(float) / d.sale_med.astype(float))
        return self.recal.predict_proba(recal_x(p, d.route, lr))[:, 1]
