# Settles levelbake.py's candidates with the gear screen's rules for each sell model and reports the picks' profit by required-level group, over all rounds and over each half of them (to tell a level effect from noise).
"""Usage: python levelreport.py SIM_DIR [--models xgb,dnn,dnn_lvl] [--limit 1.25]

Picks follow peerreport.py: strategies.py's pick with the deposit rule, p recalibrated
walk-forward, list options p25, median, under, fair, and the list price at most
--limit x the peer price. Each of the 10 sale draws is settled and the figures are
their mean. Writes SIM_DIR/levelreport.csv.
"""
import argparse
import os
import sys

import numpy as np
import pandas as pd

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(HERE, '..'))
sys.path.insert(0, HERE)
import analyze  # noqa: E402
import strategies as st  # noqa: E402

OPTS = ['p25', 'med', 'under', 'fair']


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('sim')
    ap.add_argument('--models', default='xgb,dnn,dnn_lvl')
    ap.add_argument('--limit', type=float, default=1.25)
    a = ap.parse_args()
    models = a.models.split(',')
    rows = []
    for H in (24, 48):
        f = os.path.join(a.sim, f'cands_{H}.parquet')
        if not os.path.exists(f):
            continue
        c0 = pd.read_parquet(f)
        ks = sorted(int(x.split('_')[-1]) for x in c0.columns if x.startswith('sold_at_'))
        for k in ks:
            c = st.prepare(c0.assign(sold_at=c0[f'sold_at_{k}']), H)
            for m in models:
                c[f'p_{m}_cal'] = st.recalibrate(c, m)
            times = sorted(c.t[c[[f'p_{m}_cal' for m in models]].notna().all(axis=1)].unique())
            c = c[c.t.isin(times) & (c.list <= a.limit * c.fair)]
            half = times[len(times) // 2]
            for m in models:
                pk = st.pick(c, m, OPTS, dep_rule=True)
                pk['level'] = analyze.group(pk.req)
                pk['half'] = np.where(pk.t < half, 'first', 'second')
                pk['gd'] = pk.cost * pk.hold_days
                for keys, g in [(('all', 'all'), pk)] + list(pk.groupby(['level', 'half'], observed=True)) + \
                        [((lv, 'all'), g) for lv, g in pk.groupby('level', observed=True)]:
                    rows.append(dict(H=H, draw=k, model=m, level=keys[0], half=keys[1], picks=len(g),
                                     sold=g.sold_at.notna().mean(), profit_g=g.realized.sum() / 1e4,
                                     gold_days=g.gd.sum() / 1e4, rounds=len(times)))
    r = pd.DataFrame(rows)
    out = r.groupby(['H', 'model', 'level', 'half'], sort=False)[['picks', 'sold', 'profit_g', 'gold_days']].mean().reset_index()
    out['ret_per_gday'] = out.profit_g / out.gold_days
    out.to_csv(os.path.join(a.sim, 'levelreport.csv'), index=False)
    pd.set_option('display.width', 250)
    pd.set_option('display.max_rows', 500)
    for H in out.H.unique():
        o = out[out.H == H]
        print(f'\n== H={H}: totals ==')
        print(o[o.level == 'all'].round(3).to_string(index=False))
        print(f'\n== H={H}: profit (g) and return per gold-day by level, all rounds | first half | second half ==')
        p = o[o.level != 'all'].pivot_table(index='level', columns=['model', 'half'], values=['profit_g', 'ret_per_gday'],
                                            sort=False)
        print(p.round(2).to_string())


if __name__ == '__main__':
    main()
