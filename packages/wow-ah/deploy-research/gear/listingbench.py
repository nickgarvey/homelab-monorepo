# Compares the gear sell models on ordinary listings (AUC, log loss and calibration per house on a held-out day): today's XGBoost, XGBoost with peer features, the peer-only logistic and the deep network.
"""Usage: python listingbench.py WORK.duckdb LISTINGS.parquet SUFFIX_NAMES.parquet [--t TS]

Trains as peerbake.py does for decision time --t (labelled by t - 10h, the
last 24h of that for early stopping) and tests on listings first seen from t
- 10h on whose 8h label is known.
"""
import argparse
import json
import os
import sys

import duckdb
import numpy as np
import pandas as pd

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(HERE, '..', '..', 'gear-model', 'nn'))
sys.path.insert(0, HERE)
import bakeoff as bo  # noqa: E402
import peerbake as pb  # noqa: E402


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('work')
    ap.add_argument('listings')
    ap.add_argument('suffix_names')
    ap.add_argument('--t', default='2026-12-05 08:00:00+00')
    ap.add_argument('--dnn-sweep', default='', help='JSON list of fit_dnn overrides: train only those deep models')
    a = ap.parse_args()
    con = duckdb.connect(a.work, read_only=True)
    con.execute("SET TimeZone = 'UTC'")
    L = pb.load_listings(con, a.listings, a.suffix_names)
    t = pd.Timestamp(a.t)
    te = L[L.first_seen >= t - pd.Timedelta('10h')]
    if a.dnn_sweep:
        tr, va = pb.split(L, t)
        models = {}
        for i, kw in enumerate(json.loads(a.dnn_sweep)):
            bo.log(f'dnn{i}: {kw}')
            models[f'dnn{i}'] = pb.per_house_platt(pb.dnn.fit_dnn(tr, va, pb.DNN_COLS, **kw), va)
    else:
        models = pb.train_all(L, t)
    rows = []
    for name, f in models.items():
        p = f(te)
        for h in (110, 116):
            m = (te.house.values == h)
            if name == 'peer':
                m &= te.fair.notna().values
            y = te.sale_8h.values[m].astype(int)
            r = bo.metrics(y, p[m])
            top = pd.Series(p[m]).rank(pct=True).values >= 0.9
            r.update(model=name, house=h, top10_said=float(p[m][top].mean()), top10_sold=float(y[top].mean()))
            rows.append(r)
    pd.set_option('display.width', 200)
    print(pd.DataFrame(rows)[['model', 'house', 'n', 'rate', 'mean_p', 'auc', 'logloss', 'top10_said', 'top10_sold']]
          .round(4).to_string(index=False))


if __name__ == '__main__':
    main()
