# Walk-forward replay of gear trading on houses 110 and 116: every 8h, score every buyable copy with the XGBoost sell model (or the own-record rule) at several list prices, pick by expected value over a horizon, and settle each pick on the strict sales that followed.
"""Usage: python sim.py WORK.duckdb LISTINGS.parquet OUT_DIR [--start TS] [--horizons 24,48,72]

WORK.duckdb and LISTINGS.parquet come from gear-model/nn/dataset.py. Writes
OUT_DIR/cands_<H>.parquet: every candidate (decision time, route, key, list
price option) with both models' p, expected value and its settled outcome.
strategies.py turns those into strategies.
"""
import argparse
import os
import sys
import time

import duckdb
import numpy as np
import pandas as pd

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(HERE, '..', '..', 'gear-model', 'nn'))
import bakeoff as bo  # noqa: E402

H8 = pd.Timedelta('8h')
CUT = {110: 0.05, 116: 0.15}
DEP8 = {110: 0.20, 116: 1.00}  # deposit per 8h listing, share of the vendor price
# route: (buy house, sell house, hours between buying and listing)
ROUTES = [(110, 110, 0), (110, 116, 1), (116, 110, 8)]
MIN_NET = 3500


def log(*a):
    print(time.strftime('%H:%M:%S'), *a, flush=True)


def train_model(L, t):
    """XGBoost + per-house Platt, on listings whose 8h label was known by t."""
    known = t - pd.Timedelta('10h')
    tr = L[L.first_seen < known - pd.Timedelta('24h')]
    va = L[(L.first_seen >= known - pd.Timedelta('24h')) & (L.first_seen < known)]
    f = bo.fit_gbm(tr, va, use_ids=True)
    pv = f(va)
    cal = {h: bo.platt(pv[va.house.values == h], bo.label(va)[va.house.values == h]) for h in (110, 116)}

    def pred(d):
        p = f(d)
        out = np.zeros(len(d))
        for h in (110, 116):
            m = d.house.values == h
            if m.any():
                out[m] = cal[h](p[m])
        return out
    return pred


def asof_hist(con, t):
    """Key, item and other-house history as of t (listings first seen 10h+ before t)."""
    ts = t.strftime('%Y-%m-%d %H:%M:%S+00')
    base = f"(SELECT * FROM auctions WHERE first_seen <= TIMESTAMPTZ '{ts}' - INTERVAL 10 HOUR)"
    w72 = f"first_seen > TIMESTAMPTZ '{ts}' - INTERVAL 82 HOUR"
    k = con.sql(f"""SELECT house, item_id, bonus, sum(is_new::INT) k_new, sum(p_sale_8h) k_s8,
        sum(p_sale_8h * ln(unit_price)) k_lps,
        sum(is_new::INT) FILTER ({w72}) k_new72, sum(p_sale_8h) FILTER ({w72}) k_s872
        FROM {base} GROUP BY ALL""").df()
    i = con.sql(f"""SELECT house, item_id, sum(is_new::INT) i_new, sum(p_sale_8h) i_s8,
        sum(p_sale_8h * ln(unit_price)) i_lps,
        sum(is_new::INT) FILTER ({w72}) i_new72, sum(p_sale_8h) FILTER ({w72}) i_s872
        FROM {base} GROUP BY ALL""").df()
    o = con.sql(f"""SELECT CASE house WHEN 110 THEN 116 ELSE 110 END AS house, item_id,
        count(*) FILTER (is_new) o_new, sum(p_sale_8h) o_s8,
        sum(p_sale_8h * ln(unit_price)) / nullif(sum(p_sale_8h), 0) o_lps_mean FROM {base} GROUP BY ALL""").df()
    return k, i, o


def candidates(con, t, vf, last_snap):
    """Every (route, key, list price) at decision time t, with features at that price."""
    ts = t.strftime('%Y-%m-%d %H:%M:%S+00')
    snap = con.sql(f"""SELECT house, max(snapshot_time) s FROM snaps
                       WHERE snapshot_time <= TIMESTAMPTZ '{ts}' GROUP BY house""").df().set_index('house').s
    # active copies at each house's snapshot: cheapest, second cheapest, count
    act = con.sql(f"""
        WITH a AS (SELECT x.house, x.item_id, x.bonus, x.unit_price
                   FROM auctions x JOIN (SELECT house, max(snapshot_time) s FROM snaps
                                         WHERE snapshot_time <= TIMESTAMPTZ '{ts}' GROUP BY house) m
                     ON m.house = x.house AND x.first_seen <= m.s AND x.last_seen >= m.s)
        SELECT house, item_id, bonus, min(unit_price) p1,
               list(unit_price ORDER BY unit_price)[2] p2, count(*) n_var
        FROM a GROUP BY ALL""").df()
    nitem = act.groupby(['house', 'item_id']).n_var.sum().rename('n_item').reset_index()
    # strict sales known by t (vanished by the snapshot before t)
    sales = con.sql(f"""SELECT house, item_id, bonus, count(*) n_sales,
            quantile_cont(unit_price, 0.25) p25, median(unit_price) med
        FROM auctions WHERE sale_strict AND last_seen <= TIMESTAMPTZ '{ts}' - INTERVAL 1 HOUR
        GROUP BY ALL HAVING count(*) >= 3""").df()
    rows = []
    for b, s, delay in ROUTES:
        buy = act[act.house == b][['item_id', 'bonus', 'p1']].rename(columns={'p1': 'buy'})
        sell = act[act.house == s][['item_id', 'bonus', 'p1', 'p2', 'n_var']]
        c = buy.merge(sales[sales.house == s].drop(columns='house'), on=['item_id', 'bonus'])
        c = c.merge(sell, on=['item_id', 'bonus'], how='left')
        if b == s:  # the bought copy is gone: undercut the next one
            c['under'] = c.p2 - 1
            c['n_var'] = c.n_var - 1
        else:
            c['under'] = c.p1 - 1
        c['n_var'] = c.n_var.fillna(0)
        for opt in ('p25', 'med', 'under'):
            d = c.copy()
            d['list'] = d[opt]
            if opt != 'under':  # never above a cheaper copy already listed there
                cheaper = d.under.notna() & (d.under < d.list)
                d.loc[cheaper, 'list'] = d.loc[cheaper, 'under']
            d = d[d.list.notna() & (d.list > 0)]
            d['opt'], d['buy_house'], d['house'], d['delay'] = opt, b, s, delay
            rows.append(d)
    c = pd.concat(rows, ignore_index=True)
    c['list'] = np.floor(c.list)
    c = c.merge(vf, on=['item_id', 'bonus'], how='inner')
    c = c[c.vendor_price.notna() & (c.vendor_price > 0)]
    c['net'] = np.floor(c.list * (1 - c.house.map(CUT))) - c.buy
    c = c[c.net >= MIN_NET].drop_duplicates(['buy_house', 'house', 'item_id', 'bonus', 'list'])
    c = c.merge(nitem, on=['house', 'item_id'], how='left')
    c['t'] = t
    return c


def features(c, k, i, o, dtop):
    d = c.merge(k, on=['house', 'item_id', 'bonus'], how='left').merge(i, on=['house', 'item_id'], how='left') \
         .merge(o, on=['house', 'item_id'], how='left').merge(dtop, on=['house', 'item_id', 'bonus'], how='left')
    d['unit_price'] = d.list
    d['log_price'] = np.log(d.list.clip(lower=1))
    d['log_vendor'] = np.log(d.vendor_price.clip(lower=1))
    d['vendor_missing'] = 0.0
    d['log_n_var'] = np.log1p(d.n_var + 1)
    d['log_n_item'] = np.log1p(d.n_item.fillna(0) + 1)
    d['price_rel'] = 0.0
    d['req'] = d.req.fillna(0)
    d['ilvl'] = d.ilvl.fillna(d.req)
    d['unscored'] = (~d.scored.astype(bool)).astype(float)
    d['ld_any_default'] = np.log10(d.d_any_default.fillna(0) + 1e-5)
    d['ld_top_default'] = np.log10(d.d_top.fillna(0) + 1e-5)
    d['gain_pct'] = d.gain_pct.fillna(0)
    d['n_classes'] = d.n_classes.fillna(0)
    d['first_seen'] = d.t + pd.to_timedelta(d.delay, unit='h')
    d['is_cheapest'] = True
    return bo.add_hist(d)


def settle(con, c, H):
    """First strict sale of the key on the sell house, at or above our price, by a copy that was the
    cheapest of its key when last seen, within H of listing: our copy would have sold then."""
    s = con.sql("""
        SELECT a.house, a.item_id, a.bonus, a.last_seen AS sold_at, a.unit_price AS sold_price
        FROM auctions a JOIN snap_var v ON v.house = a.house AND v.snapshot_time = a.last_seen
                                     AND v.item_id = a.item_id AND v.bonus = a.bonus
        WHERE a.sale_strict AND a.unit_price <= v.min_price""").df()
    s['sold_at'] = pd.to_datetime(s.sold_at, utc=True)
    c = c.reset_index(drop=True)
    c['cid'] = np.arange(len(c))
    c['tl'] = c.t + pd.to_timedelta(c.delay, unit='h')
    m = c[['cid', 'house', 'item_id', 'bonus', 'list', 'tl']].merge(s, on=['house', 'item_id', 'bonus'])
    m = m[(m.sold_at > m.tl) & (m.sold_at <= m.tl + pd.Timedelta(hours=H)) & (m.sold_price >= m.list)]
    first = m.groupby('cid').sold_at.min()
    c['sold_at'] = c.cid.map(first)
    return c


DRAWS = 10


def settle_draws(con, c, H, draws=DRAWS, seed=0):
    """settle() for sales known only as a chance (p_sale, auctions.sql): in each of DRAWS draws every
    sale event of the cheapest copy happens with its chance, the same draw for every candidate, and
    the candidate sells at the first event at or above its price within H of listing. Adds
    sold_at_<k> per draw, sold_at = draw 0, and p_sold, the share of draws in which it sold."""
    s = con.sql("""
        SELECT a.house, a.item_id, a.bonus, a.last_seen AS sold_at, a.unit_price AS sold_price, a.p_sale
        FROM auctions a WHERE a.p_sale > 0""").df()
    s['sold_at'] = pd.to_datetime(s.sold_at, utc=True)
    u = np.random.default_rng(seed).random((len(s), draws))
    c = c.reset_index(drop=True)
    c['cid'] = np.arange(len(c))
    c['tl'] = c.t + pd.to_timedelta(c.delay, unit='h')
    s['eid'] = np.arange(len(s))
    m = c[['cid', 'house', 'item_id', 'bonus', 'list', 'tl']].merge(s, on=['house', 'item_id', 'bonus'])
    m = m[(m.sold_at > m.tl) & (m.sold_at <= m.tl + pd.Timedelta(hours=H)) & (m.sold_price >= m.list)]
    sold = np.zeros(len(c))
    for k in range(draws):
        mk = m[u[m.eid.values, k] < m.p_sale.values]
        first = mk.groupby('cid').sold_at.min()
        c[f'sold_at_{k}'] = c.cid.map(first)
        sold += c[f'sold_at_{k}'].notna().values
    c['sold_at'] = c['sold_at_0']
    c['p_sold'] = sold / draws
    return c.drop(columns='cid')


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('work')
    ap.add_argument('listings')
    ap.add_argument('out')
    ap.add_argument('--start', default='2026-12-02 00:00:00+00')
    ap.add_argument('--horizons', default='24,48,72')
    a = ap.parse_args()
    os.makedirs(a.out, exist_ok=True)
    con = duckdb.connect(a.work, read_only=True)
    con.execute("SET TimeZone = 'UTC'")
    last = pd.Timestamp(con.sql("SELECT max(snapshot_time) FROM snaps").fetchone()[0]).tz_convert('UTC')
    L = pd.read_parquet(a.listings)
    L['first_seen'] = pd.to_datetime(L.first_seen, utc=True)
    L = bo.add_hist(L)
    L['sale_8h'] = L.sale_8h.astype(bool)
    vf = con.sql("SELECT item_id, bonus, req, ilvl, quality, slot, vendor_price, scored, d_any_default, n_classes, gain_pct FROM vf").df()
    dtop_all = con.sql("""SELECT d.house, d.snapshot_time, m.item_id, m.bonus, d.d_top_default AS d_top
                          FROM dtop d JOIN vmap m USING (vid)""").df()
    dtop_all['snapshot_time'] = pd.to_datetime(dtop_all.snapshot_time, utc=True)
    horizons = [int(h) for h in a.horizons.split(',')]
    t0 = pd.Timestamp(a.start)
    times = []
    t = t0
    while t <= last - pd.Timedelta(hours=min(horizons) + 8):
        times.append(t)
        t += H8
    log(f'{len(times)} decision times from {times[0]} to {times[-1]}; data to {last}')
    allc, model, model_day = [], None, None
    for t in times:
        if model_day != t.floor('1D'):
            model, model_day = train_model(L, t), t.floor('1D')
        c = candidates(con, t, vf, last)
        k, i, o = asof_hist(con, t)
        dt = dtop_all[(dtop_all.snapshot_time <= t) & (dtop_all.snapshot_time > t - pd.Timedelta('2h'))] \
            .sort_values('snapshot_time').drop_duplicates(['house', 'item_id', 'bonus'], keep='last')[['house', 'item_id', 'bonus', 'd_top']]
        d = features(c, k, i, o, dt)
        d['p_xgb'] = model(d)
        kk = d.k_s8.fillna(0) / d.k_new.where(d.k_new > 0)
        ii = d.i_s8.fillna(0) / d.i_new.where(d.i_new > 0)
        d['p_own'] = np.minimum(np.where(d.k_s8.fillna(0) >= 3, kk, ii), 0.6)
        d['p_own'] = d.p_own.fillna(0)
        keep = ['t', 'buy_house', 'house', 'delay', 'item_id', 'bonus', 'quality', 'req', 'ilvl', 'vendor_price',
                'buy', 'list', 'opt', 'net', 'n_sales', 'p25', 'med', 'p_xgb', 'p_own']
        allc.append(d[keep])
        log(f'{t}: {len(d)} candidates, {d[["item_id", "bonus"]].drop_duplicates().shape[0]} keys')
    c = pd.concat(allc, ignore_index=True)
    for H in horizons:
        ch = c[c.t + pd.to_timedelta(c.delay, unit='h') + pd.Timedelta(hours=H) <= last]
        ch = settle(con, ch, H)
        ch.to_parquet(os.path.join(a.out, f'cands_{H}.parquet'), index=False)
        log(f'H={H}: {len(ch)} candidates over {ch.t.nunique()} decision times, {ch.sold_at.notna().mean():.1%} would sell')


if __name__ == '__main__':
    main()
