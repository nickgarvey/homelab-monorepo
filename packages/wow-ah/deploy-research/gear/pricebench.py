# Compares gear price estimates on held-out sales: the key's own median sale, the hand peer price (peers.py) and the price network (pricenet.py), by how many sales the key had before, so it shows how each prices thinly sold and unseen items and suffixes.
"""Usage: python pricebench.py WORK.duckdb SUFFIX_NAMES.parquet [--t TS] [--seeds N]

Everything is fit on likely sales (p_sale >= 0.5) before --t and scored on
those after it, weighted by p_sale. Error is log(estimate / sale price):
'within 25%' is the share of sales the estimate got within 25%.
"""
import argparse
import os
import sys

import duckdb
import numpy as np
import pandas as pd

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(HERE, '..', '..', 'gear-model', 'nn'))
import peers  # noqa: E402
import pricenet  # noqa: E402

BUCKETS = [(0, 0, 'none'), (1, 2, '1-2'), (3, 9, '3-9'), (10, 10 ** 9, '10+')]


def wmed(x, w):
    o = np.argsort(x)
    c = np.cumsum(w[o])
    return float(x[o][np.searchsorted(c, c[-1] / 2)])


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('work')
    ap.add_argument('suffix_names')
    ap.add_argument('--t', default='2026-12-05 00:00:00+00')
    ap.add_argument('--seeds', type=int, default=3)
    ap.add_argument('--kw', default='{}', help='JSON overrides for pricenet.fit')
    a = ap.parse_args()
    import json
    con = duckdb.connect(a.work, read_only=True)
    con.execute("SET TimeZone = 'UTC'")
    peers.prepare(con, a.suffix_names)
    T = pricenet.item_table(con)
    t = pd.Timestamp(a.t)
    tr = pricenet.sales(con, before=t)
    te = pricenet.sales(con, after=t)
    pricenet.log(f'{len(tr)} sales before {t}, {len(te)} after; {len(T)} keys with inputs')

    prior = tr.groupby(['house', 'item_id', 'bonus']).agg(n_prior=('lp', 'size'), own=('lp', 'median')).reset_index()
    fair = peers.fair_asof(con, t)[['house', 'item_id', 'bonus', 'fair']]
    for k in ('house', 'item_id', 'bonus'):
        fair[k] = fair[k].astype('int64')
    d = te.merge(prior, on=['house', 'item_id', 'bonus'], how='left').merge(fair, on=['house', 'item_id', 'bonus'], how='left')
    d['n_prior'] = d.n_prior.fillna(0)
    d['peer'] = np.log(d.fair)
    preds = [pricenet.fit(tr, T, seed=s, **json.loads(a.kw))(d) for s in range(1, a.seeds + 1)]
    d['net'] = np.mean(preds, axis=0)
    # own median where it exists, else the peer price: what the screen can do without the network
    d['own_or_peer'] = d.own.fillna(d.peer)
    # the key's own sales shrunk toward the network (the network as the prior), as peers.py does
    # toward its groups
    for k in (1, 3, 6):
        d[f'net_shrunk{k}'] = (d.n_prior * d.own.fillna(0) + k * d.net) / (d.n_prior + k)

    rows = []
    for h in (110, 116):
        for lo, hi, name in BUCKETS + [(0, 10 ** 9, 'all')]:
            g = d[(d.house == h) & (d.n_prior >= lo) & (d.n_prior <= hi)]
            for est in ('own', 'peer', 'own_or_peer', 'net', 'net_shrunk1', 'net_shrunk3', 'net_shrunk6'):
                m = g[est].notna()
                if m.sum() < 30:
                    continue
                e = (g[est] - g.lp)[m].values
                w = g.p_sale[m].values
                rows.append(dict(house=h, prior_sales=name, estimate=est, sales=int(m.sum()), keys=g[m][['item_id', 'bonus']].drop_duplicates().shape[0],
                                 med_abs_err=round(wmed(np.abs(e), w), 3), within_25pct=round(float(np.average(np.abs(e) < np.log(1.25), weights=w)), 3),
                                 bias=round(wmed(e, w), 3)))
    r = pd.DataFrame(rows)
    pd.set_option('display.width', 200)
    print(r.to_string(index=False))
    d.to_parquet(os.path.join(os.path.dirname(a.work), 'pricebench.parquet'), index=False)


if __name__ == '__main__':
    main()
