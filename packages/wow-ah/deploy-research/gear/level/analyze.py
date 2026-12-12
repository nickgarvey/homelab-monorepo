# Reports levelbench.py's and pricelevel.py's results by required level: per level group, each sell model's calibration (sold / predicted), AUC and log loss, and each price estimate's error; per exact level, how far today's deep model misses (z-score).
"""Usage: python analyze.py OUT_DIR   (the directory holding bench/preds.parquet and price/prices.parquet)"""
import os
import sys

import numpy as np
import pandas as pd
from sklearn.metrics import log_loss, roc_auc_score

GROUPS = [(0, 0, 'none'), (1, 1, '1'), (2, 9, '2-9'), (10, 18, '10-18'), (19, 19, '19'), (20, 28, '20-28'),
          (29, 29, '29'), (30, 38, '30-38'), (39, 39, '39'), (40, 48, '40-48'), (49, 49, '49'),
          (50, 54, '50-54'), (55, 57, '55-57'), (58, 58, '58'), (59, 59, '59'), (60, 60, '60'), (61, 999, '61+')]


def group(req):
    r = req.fillna(0).astype(int)
    out = pd.Series('?', index=req.index)
    for lo, hi, name in GROUPS:
        out[(r >= lo) & (r <= hi)] = name
    return pd.Categorical(out, [g[2] for g in GROUPS], ordered=True)


def wmed(x, w):
    o = np.argsort(x)
    c = np.cumsum(w[o])
    return float(x[o][np.searchsorted(c, c[-1] / 2)])


def sell(P):
    models = [c for c in P.columns if c.startswith('p_')]
    P['g'] = group(P.req)
    P['yb'] = (P.y >= 0.5).astype(int)
    rows = []
    for (h, g), d in P.groupby(['house', 'g'], observed=True):
        r = dict(house=h, level=g, n=len(d), sold=d.y.mean(), gold_sold=(d.y * np.exp(d.log_price)).sum() / 1e4)
        for m in models:
            p = np.clip(d[m].values, 1e-4, 1 - 1e-4)
            r[f'{m[2:]}_ratio'] = d.y.sum() / p.sum()
            if d.yb.nunique() == 2:
                r[f'{m[2:]}_auc'] = roc_auc_score(d.yb, p)
                r[f'{m[2:]}_ll'] = log_loss(d.yb, p, labels=[0, 1])
        rows.append(r)
    R = pd.DataFrame(rows)
    pd.set_option('display.width', 250)
    pd.set_option('display.max_columns', 40)
    pd.set_option('display.max_rows', 200)
    print('== sell models by level group (ratio = sold / predicted; days pooled) ==')
    print(R.round(3).to_string(index=False))
    # overall per house, and the change from each variant
    print('\n== overall ==')
    for h, d in P.groupby('house'):
        print(h, ' '.join(f'{m[2:]}: auc {roc_auc_score(d.yb, d[m]):.4f} ll {log_loss(d.yb, np.clip(d[m], 1e-4, 1 - 1e-4)):.4f}'
                          for m in models))
    print('\n== per decision day, AUC ==')
    rows = []
    for (t, h), d in P.groupby(['t', 'house']):
        rows.append(dict(t=str(t)[:10], house=h, **{m[2:]: roc_auc_score(d.yb, d[m]) for m in models}))
    print(pd.DataFrame(rows).round(4).to_string(index=False))
    # exact levels: today's deep model, sold vs predicted
    base = 'p_dnn_base' if 'p_dnn_base' in P else models[0]
    E = P.assign(r=P.req.fillna(0).astype(int)).groupby(['house', 'r']).apply(
        lambda d: pd.Series(dict(n=len(d), sold=d.y.sum(), pred=d[base].sum(),
                                 sd=np.sqrt((d[base] * (1 - d[base])).sum()))), include_groups=False).reset_index()
    E['ratio'] = E.sold / E.pred
    E['z'] = (E.sold - E.pred) / E.sd
    print(f'\n== exact levels where {base[2:]} misses most (|z| >= 4) ==')
    print(E[E.z.abs() >= 4].sort_values('z').round(3).to_string(index=False))
    return R, E


def price(D):
    D['g'] = group(D.req)
    ests = ['own', 'peer'] + [c for c in D.columns if c.startswith(('net_', 'shrunk_'))]
    rows = []
    for (h, g), d in D.groupby(['house', 'g'], observed=True):
        r = dict(house=h, level=g, sales=len(d), unseen=(d.n_prior == 0).mean())
        for e in ests:
            m = d[e].notna()
            if m.sum() >= 30:
                err = (d[e] - d.lp)[m].values
                r[f'{e}_err'] = wmed(np.abs(err), d.p_sale[m].values)
                r[f'{e}_bias'] = wmed(err, d.p_sale[m].values)
        rows.append(r)
    R = pd.DataFrame(rows)
    print('\n== price estimates by level group: median |log error| and median bias (weighted by p_sale) ==')
    print(R.round(3).to_string(index=False))
    return R


def main():
    out = sys.argv[1]
    p = os.path.join(out, 'bench', 'preds.parquet')
    if os.path.exists(p):
        R, E = sell(pd.read_parquet(p))
        R.to_csv(os.path.join(out, 'sell_by_level.csv'), index=False)
        E.to_csv(os.path.join(out, 'sell_exact_level.csv'), index=False)
    p = os.path.join(out, 'price', 'prices.parquet')
    if os.path.exists(p):
        price(pd.read_parquet(p)).to_csv(os.path.join(out, 'price_by_level.csv'), index=False)


if __name__ == '__main__':
    main()
