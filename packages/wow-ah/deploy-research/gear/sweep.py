# Sweeps stricter gear selections (expected-return bar, buy at most 70% of list) over sim.py's candidates, to find the most capital any variant holds at a positive return.
"""Usage: python sweep.py SIM_DIR"""
import os
import sys

import pandas as pd

import strategies as st


def main():
    d = sys.argv[1]
    rows = []
    for H in (24, 48, 72):
        f = os.path.join(d, f'cands_{H}.parquet')
        if not os.path.exists(f):
            continue
        c = st.prepare(pd.read_parquet(f), H)
        for model in ('xgb', 'own'):
            c[f'p_{model}_cal'] = st.recalibrate(c, model)
        times = sorted(c.t[c.p_xgb_cal.notna()].unique())
        c = c[c.t.isin(times)]
        for buy70 in (False, True):
            cc = c[c.buy <= 0.7 * c.list] if buy70 else c
            for model in ('xgb', 'own'):
                for opts in (['p25'], ['med'], ['p25', 'med']):
                    for roi in (0.1, 0.3, 0.6, 1.0):
                        for dep in (True, False):
                            pk = st.pick(cc, model, opts, dep, roi=roi)
                            s = st.summary(pk, times)
                            s.update(H=H, model=model, price='+'.join(opts), roi=roi, dep_rule=dep, buy70=buy70)
                            rows.append(s)
    r = pd.DataFrame(rows)
    r.to_csv(os.path.join(d, 'sweep.csv'), index=False)
    pd.set_option('display.width', 250)
    cols = ['H', 'model', 'price', 'roi', 'dep_rule', 'buy70', 'picks', 'sold', 'mean_p', 'steady_capital_g',
            'profit_g', 'profit_hold_g', 'ret_per_gday', 'ret_lo', 'ret_hi', 'ret_hold', 'top5_share']
    pos = r[(r.ret_lo > 0) | (r.ret_per_gday > 0)].sort_values('steady_capital_g', ascending=False)
    print('variants with a positive return (vendor mark), most capital first:')
    print(pos.reindex(columns=cols).to_string(index=False))
    print('\nmost capital at a positive hold-at-cost return:')
    print(r[r.ret_hold > 0].sort_values('steady_capital_g', ascending=False).reindex(columns=cols).head(12).to_string(index=False))


if __name__ == '__main__':
    main()
