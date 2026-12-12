# Walk-forward test of the gear sell models by required level: today's XGBoost and deep model, and deep-model variants that see the exact level (or the twink and endgame brackets) as categories, scored per level on the day after each decision time.
"""Usage: python levelbench.py WORK.duckdb LISTINGS.parquet SUFFIX_NAMES.parquet OUT_DIR [--times T1,T2,...]
       [--variants base,lvl,...] [--seeds N]

At each decision time t, models train as peerbake.py does (labels known by t - 10h, the
last 24h of that for early stopping and Platt) and predict the listings first seen in
[t - 10h, t + 14h). Writes OUT_DIR/preds.parquet (test rows: house, req, quality, label,
each model's p) and prints overall AUC and log loss per model and house.

Deep-model variants (dnn.CATS gets an extra category 'lvl'):
  base     today's model (5-level band embedding, req numeric)
  lvl      plus an embedding of the exact required level (item level for items without one)
  bracket  plus a category for the level's place in its 10-level PvP bracket: 'x9' (19, 29,
           ..., the twink levels), 58-60 'end', else 'other'
"""
import argparse
import os
import sys

import duckdb
import numpy as np
import pandas as pd

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(HERE, '..', '..', '..', 'gear-model', 'nn'))
sys.path.insert(0, os.path.join(HERE, '..'))
import bakeoff as bo  # noqa: E402
import dnn  # noqa: E402
import peerbake as pb  # noqa: E402
import sim  # noqa: E402

BASE_CATS, BASE_RAW = dnn.CATS, dnn._raw


def level_of(d):
    r = d.req.fillna(0).astype(int)
    return np.where(r > 0, 'r' + r.astype(str), 'i' + d.ilvl.fillna(0).astype(int).astype(str))


def bracket_of(d):
    r = d.req.fillna(0).astype(int)
    return np.where(r >= 58, 'end', np.where((r % 10 == 9) & (r > 0), 'x9', 'other'))


def use_variant(v):
    if v == 'base':
        dnn.CATS, dnn._raw = BASE_CATS, BASE_RAW
        return

    def raw(d):
        r = BASE_RAW(d)
        r['lvl'] = d['lvl_' + v].astype(str)
        return r
    dnn.CATS, dnn._raw = BASE_CATS + ('lvl',), raw


def train_dnn(L, t, seeds):
    tr, va = pb.split(L, t)
    fs = [dnn.fit_dnn(tr, va, pb.DNN_COLS, seed=s) for s in range(1, seeds + 1)]
    return pb.per_house_platt(lambda d: np.mean([f(d) for f in fs], axis=0), va)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('work')
    ap.add_argument('listings')
    ap.add_argument('suffix_names')
    ap.add_argument('out')
    ap.add_argument('--times', default='2026-12-05 08:00:00+00,2026-12-07 08:00:00+00,2026-12-09 08:00:00+00,'
                                       '2026-12-10 08:00:00+00,2026-12-11 08:00:00+00')
    ap.add_argument('--variants', default='base,lvl,bracket')
    ap.add_argument('--seeds', type=int, default=2)
    a = ap.parse_args()
    os.makedirs(a.out, exist_ok=True)
    con = duckdb.connect(a.work, read_only=True)
    con.execute("SET TimeZone = 'UTC'")
    L = pb.load_listings(con, a.listings, a.suffix_names)
    L['lvl_lvl'] = level_of(L)
    L['lvl_bracket'] = bracket_of(L)
    last = pd.Timestamp(con.sql("SELECT max(snapshot_time) FROM snaps").fetchone()[0]).tz_convert('UTC')
    out = []
    for ts in a.times.split(','):
        t = pd.Timestamp(ts)
        te = L[(L.first_seen >= t - pd.Timedelta('10h')) & (L.first_seen < t + pd.Timedelta('14h'))
               & (L.first_seen <= last - pd.Timedelta('8h'))]
        r = te[['house', 'item_id', 'bonus', 'req', 'ilvl', 'quality', 'slot', 'log_price', 'first_seen']].copy()
        r['t'] = t
        r['y'] = bo.label(te)
        bo.log(f'{t}: xgb')
        r['p_xgb'] = sim.train_model(L, t)(te)
        for v in a.variants.split(','):
            bo.log(f'{t}: dnn {v}')
            use_variant(v)
            r[f'p_dnn_{v}'] = train_dnn(L, t, a.seeds)(te)
        use_variant('base')
        out.append(r)
        pd.concat(out, ignore_index=True).to_parquet(os.path.join(a.out, 'preds.parquet'), index=False)
    P = pd.concat(out, ignore_index=True)
    rows = []
    for (t, h), g in P.groupby(['t', 'house']):
        for c in [c for c in P.columns if c.startswith('p_')]:
            m = bo.metrics((g.y.values >= 0.5).astype(int), g[c].values)
            rows.append(dict(t=t, house=h, model=c[2:], auc=m['auc'], logloss=m['logloss'], n=m['n']))
    pd.set_option('display.width', 200)
    print(pd.DataFrame(rows).pivot_table(index=['t', 'house'], columns='model', values='auc').round(4).to_string())


if __name__ == '__main__':
    main()
