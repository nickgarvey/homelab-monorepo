# Walk-forward test of gear price estimates by required level: the key's own median sale, the peer price and the price network (today's, and with an embedding of the exact level), each scored on the next day's likely sales.
"""Usage: python pricelevel.py WORK.duckdb SUFFIX_NAMES.parquet OUT_DIR [--times T1,...] [--seeds N]

At each time t everything is fit on likely sales (p_sale >= 0.5) before t and scored on
those in [t, t + 24h), weighted by p_sale, as pricebench.py does. Writes
OUT_DIR/prices.parquet: per test sale, its req, the log sale price (lp), the prior sale
count of its key and each estimate's log price: own, peer, net_base, net_lvl, and
shrunk_<v> = (n * own + 3 * net_<v>) / (n + 3), the screen's network price.
"""
import argparse
import os
import sys

import duckdb
import numpy as np
import pandas as pd

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(HERE, '..', '..', '..', 'gear-model', 'nn'))
import peers  # noqa: E402
import pricenet  # noqa: E402

BASE_CATS, BASE_RAW = pricenet.CATS, pricenet._raw
K = 3


def use_variant(v):
    if v == 'base':
        pricenet.CATS, pricenet._raw = BASE_CATS, BASE_RAW
        return

    def raw(d):
        r = BASE_RAW(d)
        r['lvl'] = d.lvl.astype(str)
        return r
    pricenet.CATS, pricenet._raw = BASE_CATS + ('lvl',), raw


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('work')
    ap.add_argument('suffix_names')
    ap.add_argument('out')
    ap.add_argument('--times', default='2026-12-05 00:00:00+00,2026-12-07 00:00:00+00,2026-12-09 00:00:00+00,'
                                       '2026-12-10 00:00:00+00,2026-12-11 00:00:00+00')
    ap.add_argument('--variants', default='base,lvl')
    ap.add_argument('--seeds', type=int, default=2)
    a = ap.parse_args()
    os.makedirs(a.out, exist_ok=True)
    con = duckdb.connect(a.work, read_only=True)
    con.execute("SET TimeZone = 'UTC'")
    peers.prepare(con, a.suffix_names)
    T = pricenet.item_table(con)
    T['lvl'] = np.where(T.req > 0, 'r' + T.req.astype(int).astype(str), 'i' + T.ilvl.astype(int).astype(str))
    out = []
    for ts in a.times.split(','):
        t = pd.Timestamp(ts)
        tr = pricenet.sales(con, before=t)
        te = pricenet.sales(con, after=t)
        te = te[te.last_seen < t + pd.Timedelta('24h')]
        prior = tr.groupby(['house', 'item_id', 'bonus']).agg(n_prior=('lp', 'size'), own=('lp', 'median')).reset_index()
        fair = peers.fair_asof(con, t)[['house', 'item_id', 'bonus', 'fair']]
        for k in ('house', 'item_id', 'bonus'):
            fair[k] = fair[k].astype('int64')
        d = te.merge(prior, on=['house', 'item_id', 'bonus'], how='left').merge(fair, on=['house', 'item_id', 'bonus'], how='left')
        d = d.merge(T[['item_id', 'bonus', 'req', 'ilvl']], on=['item_id', 'bonus'], how='left')
        d['n_prior'] = d.n_prior.fillna(0)
        d['peer'] = np.log(d.fair)
        d['t'] = t
        for v in a.variants.split(','):
            use_variant(v)
            pricenet.log(f'{t}: pricenet {v}')
            d[f'net_{v}'] = np.mean([pricenet.fit(tr, T, seed=s)(d) for s in range(1, a.seeds + 1)], axis=0)
            d[f'shrunk_{v}'] = (d.n_prior * d.own.fillna(0) + K * d[f'net_{v}']) / (d.n_prior + K)
        use_variant('base')
        out.append(d.drop(columns=['fair']))
        pd.concat(out, ignore_index=True).to_parquet(os.path.join(a.out, 'prices.parquet'), index=False)


if __name__ == '__main__':
    main()
