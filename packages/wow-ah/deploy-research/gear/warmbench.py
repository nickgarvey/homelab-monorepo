# Compares warm-started gear networks (gear-model/nn/ckpt.py) with fresh ones: at each decision time the sell model and the price network are trained fresh and fine-tuned from the chain of checkpoints of the earlier times, both on the same window, and scored on what followed.
"""Usage: python warmbench.py WORK.duckdb LISTINGS.parquet SUFFIX_NAMES.parquet MODELS_DIR
          [--start TS] [--every 12h] [--window-days 5] [--drift-limit 0.10]

At each time t from --start, every --every while 8h labels are known:
- sell model (dnn.py, 3 seeds, Platt per house): trained on listings first
  seen in [t - 10h - window, t - 10h - 24h), early-stopped on the 24h before
  t - 10h, as gear_model.py does; scored on listings first seen in
  [t - 10h, t - 10h + every) (AUC, log loss per house);
- price network (pricenet.py, 2 seeds): likely sales in [t - window, t - 1h);
  scored on likely sales in [t, t + every) (mean |log error| weighted by
  p_sale).
The first time trains only the chain's fresh start. MODELS_DIR is emptied first.
"""
import argparse
import os
import shutil
import sys
import time

import duckdb
import numpy as np
import pandas as pd

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(HERE, '..', '..', 'gear-model', 'nn'))
sys.path.insert(0, HERE)
import bakeoff as bo  # noqa: E402
import ckpt  # noqa: E402
import dnn  # noqa: E402
import peerbake as pb  # noqa: E402
import pricenet  # noqa: E402


def sell(L, t, window, warm):
    known = t - pd.Timedelta('10h')
    tr, va = pb.split(L, t)
    tr = tr[tr.first_seen >= known - window]
    t0 = time.time()
    shared = {}
    fs = [dnn.fit_dnn(tr, va, pb.DNN_COLS, seed=s, warm=warm, name=f'dnn-seed{s}', shared=shared) for s in (1, 2, 3)]
    del shared
    return pb.per_house_platt(lambda d: np.mean([f(d) for f in fs], axis=0), va), time.time() - t0


def price(con, T, t, window, warm):
    S = pricenet.sales(con, before=t - pd.Timedelta('1h'), after=t - window)
    t0 = time.time()
    fs = [pricenet.fit(S, T, seed=s, epochs=150, patience=10, warm=warm, name=f'pricenet-seed{s}') for s in (1, 2)]
    return (lambda r: np.mean([f(r) for f in fs], axis=0)), time.time() - t0


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('work')
    ap.add_argument('listings')
    ap.add_argument('suffix_names')
    ap.add_argument('models_dir')
    ap.add_argument('--start', default='2026-12-07 00:00:00+00')
    ap.add_argument('--every', default='12h')
    ap.add_argument('--window-days', type=float, default=5)
    ap.add_argument('--drift-limit', type=float, default=0.10)
    a = ap.parse_args()
    shutil.rmtree(a.models_dir, ignore_errors=True)
    con = duckdb.connect(a.work, read_only=True)
    con.execute("SET TimeZone = 'UTC'")
    last = pd.Timestamp(con.sql("SELECT max(snapshot_time) FROM snaps").fetchone()[0]).tz_convert('UTC')
    L = pb.load_listings(con, a.listings, a.suffix_names)
    T = pricenet.item_table(con)
    every, window = pd.Timedelta(a.every), pd.Timedelta(days=a.window_days)
    times = list(pd.date_range(pd.Timestamp(a.start), last - every, freq=every))
    bo.log(f'{len(times)} times from {times[0]} to {times[-1]}; data to {last}')
    rows = []
    for i, t in enumerate(times):
        known = t - pd.Timedelta('10h')
        warm = ckpt.Warm(a.models_dir, known, max_lineage='365D', drift_limit=a.drift_limit, log=bo.log)
        runs = {'warm': warm} if i == 0 else {'fresh': None, 'warm': warm}
        te = L[(L.first_seen >= known) & (L.first_seen < known + every)]
        st = pricenet.sales(con, before=t + every, after=t)
        for name, w in runs.items():
            bo.log(f'{t}: {name}')
            f, ts = sell(L, t, window, w)
            g, tp = price(con, T, t, window, w)
            if i == 0:
                continue
            p = f(te)
            r = dict(t=t, model=name, sell_s=round(ts), price_s=round(tp))
            for h in (110, 116):
                m = te.house.values == h
                met = bo.metrics(te.sale_8h.values[m].astype(int), p[m])
                r[f'auc{h}'], r[f'll{h}'] = met['auc'], met['logloss']
            err = np.abs(g(st) - st.lp.values)
            r['price_err'] = float(np.average(err, weights=st.p_sale.values))
            r['modes'] = ','.join(sorted({v['mode'] for v in w.report.values()})) if w else 'fresh'
            rows.append(r)
        warm.commit()
    out = pd.DataFrame(rows)
    pd.set_option('display.width', 200)
    print(out.round(4).to_string(index=False))
    print(out.groupby('model')[['auc110', 'll110', 'auc116', 'll116', 'price_err', 'sell_s', 'price_s']].mean()
          .round(4).to_string())


if __name__ == '__main__':
    main()
