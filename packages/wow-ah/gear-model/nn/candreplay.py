# Replays the gear screen's candidates at past decision times (every buyable copy on 110 or 116 with 3+ strict sales of its key on the sell house, at several list prices), with the sell model's features as of that time and whether the first 8h listing would have sold: the data xgbsell.py recalibrates its p on.
import numpy as np
import pandas as pd

import bakeoff as bo

CUT = {110: 0.05, 116: 0.15}
# route: (buy house, sell house, hours between buying and listing)
ROUTES = [(110, 110, 0), (110, 116, 1), (116, 110, 8)]
MIN_NET = 3500


def _ts(t):
    return t.strftime('%Y-%m-%d %H:%M:%S+00')


def asof_hist(con, t):
    """Key, item and other-house history as of t (listings first seen 10h+ before t)."""
    ts = _ts(t)
    base = f"(SELECT * FROM auctions WHERE first_seen <= TIMESTAMPTZ '{ts}' - INTERVAL 10 HOUR)"
    w72 = f"first_seen > TIMESTAMPTZ '{ts}' - INTERVAL 82 HOUR"
    k = con.sql(f"""SELECT house, item_id, bonus, sum(is_new::INT) k_new, sum(sale_8h::INT) k_s8,
        sum(CASE WHEN sale_8h THEN ln(unit_price) END) k_lps,
        sum(is_new::INT) FILTER ({w72}) k_new72, sum(sale_8h::INT) FILTER ({w72}) k_s872
        FROM {base} GROUP BY ALL""").df()
    i = con.sql(f"""SELECT house, item_id, sum(is_new::INT) i_new, sum(sale_8h::INT) i_s8,
        sum(CASE WHEN sale_8h THEN ln(unit_price) END) i_lps,
        sum(is_new::INT) FILTER ({w72}) i_new72, sum(sale_8h::INT) FILTER ({w72}) i_s872
        FROM {base} GROUP BY ALL""").df()
    o = con.sql(f"""SELECT CASE house WHEN 110 THEN 116 ELSE 110 END AS house, item_id,
        count(*) FILTER (is_new) o_new, count(*) FILTER (sale_8h) o_s8,
        avg(ln(unit_price)) FILTER (sale_8h) o_lps_mean FROM {base} GROUP BY ALL""").df()
    return k, i, o


def candidates(con, t):
    """Every (route, key, list price) at decision time t: list at the p25 or median of the key's
    strict sales on the sell house (never above a cheaper copy there) or 1c under the cheapest copy."""
    ts = _ts(t)
    act = con.sql(f"""
        WITH a AS (SELECT x.house, x.item_id, x.bonus, x.unit_price
                   FROM auctions x JOIN (SELECT house, max(snapshot_time) s FROM snaps
                                         WHERE snapshot_time <= TIMESTAMPTZ '{ts}' GROUP BY house) m
                     ON m.house = x.house AND x.first_seen <= m.s AND x.last_seen >= m.s)
        SELECT house, item_id, bonus, min(unit_price) p1,
               list(unit_price ORDER BY unit_price)[2] p2, count(*) n_var
        FROM a GROUP BY ALL""").df()
    nitem = act.groupby(['house', 'item_id']).n_var.sum().rename('n_item').reset_index()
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
            if opt != 'under':
                cheaper = d.under.notna() & (d.under < d.list)
                d.loc[cheaper, 'list'] = d.loc[cheaper, 'under']
            d = d[d.list.notna() & (d.list > 0)]
            d['opt'], d['buy_house'], d['house'], d['delay'] = opt, b, s, delay
            d['route'] = f'{b}->{s}'
            rows.append(d)
    c = pd.concat(rows, ignore_index=True)
    c['list'] = np.floor(c.list)
    vf = con.sql("""SELECT item_id, bonus, req, ilvl, quality, slot, vendor_price, scored, d_any_default,
                           n_classes, gain_pct FROM vf""").df()
    c = c.merge(vf, on=['item_id', 'bonus'], how='inner')
    c = c[c.vendor_price.notna() & (c.vendor_price > 0)]
    c['net'] = np.floor(c.list * (1 - c.house.map(CUT))) - c.buy
    c = c[c.net >= MIN_NET].drop_duplicates(['buy_house', 'house', 'item_id', 'bonus', 'list'])
    c = c.merge(nitem, on=['house', 'item_id'], how='left')
    c['t'] = t
    return c


def features(con, c, t):
    """The sell model's features for candidates c at decision time t."""
    k, i, o = asof_hist(con, t)
    ts = _ts(t)
    dtop = con.sql(f"""SELECT d.house, m.item_id, m.bonus, arg_max(d.d_top_default, d.snapshot_time) AS d_top
                       FROM dtop d JOIN vmap m USING (vid)
                       WHERE d.snapshot_time <= TIMESTAMPTZ '{ts}'
                         AND d.snapshot_time > TIMESTAMPTZ '{ts}' - INTERVAL 2 HOUR
                       GROUP BY ALL""").df()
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


def settle_8h(con, c):
    """sold8: the key's first strict sale on the sell house within 8h of our listing, at or above our
    price, by a copy that was the cheapest of its key when last seen (ours would have sold first)."""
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
    m = m[(m.sold_at > m.tl) & (m.sold_at <= m.tl + pd.Timedelta('8h')) & (m.sold_price >= m.list)]
    c['sold8'] = c.cid.isin(m.cid).astype(int)
    return c.drop(columns='cid')


def replay(con, times, last):
    """Candidates at each decision time whose first 8h listing ended an hour or more before last,
    with features and sold8."""
    out = []
    for t in times:
        c = candidates(con, t)
        c = c[c.t + pd.to_timedelta(c.delay + 9, unit='h') <= last]
        if c.empty:
            continue
        out.append(features(con, c, t))
    if not out:
        return pd.DataFrame()
    return settle_8h(con, pd.concat(out, ignore_index=True))
