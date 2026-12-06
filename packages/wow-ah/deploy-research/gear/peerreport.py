# Turns peerbake.py's settled candidates into strategies per sell model and list-price set, with strategies.py's picking and summaries, and prints the bake-off table and each model's worst picks.
"""Usage: python peerreport.py SIM_DIR

Picks follow strategies.py with the gear screen's live rules: expected value
over the horizon at least 10% of buy + deposit, deposits over the horizon at
most half the net, p recalibrated walk-forward on earlier candidates. Price
sets: old (p25, median, 1c under; keys with 3+ own sales), fair (the peer
fair price, every key a group prices) and all.
"""
import os
import sys

import numpy as np
import pandas as pd

import strategies as st

MODELS = ('xgb', 'own', 'xgbpeer', 'peer')
PRICES = (('old', ['p25', 'med', 'under']), ('fair', ['fair']), ('all', ['p25', 'med', 'under', 'fair']))


def main():
    d = sys.argv[1]
    res, worst = [], []
    for H in (24, 48):
        f = os.path.join(d, f'cands_{H}.parquet')
        if not os.path.exists(f):
            continue
        c = pd.read_parquet(f)
        c['p_peer'] = c.p_peer.fillna(0.0)
        c = st.prepare(c, H)
        for m in MODELS:
            c[f'p_{m}_cal'] = st.recalibrate(c, m)
        times = sorted(c.t[c[[f'p_{m}_cal' for m in MODELS]].notna().all(axis=1)].unique())
        c = c[c.t.isin(times)]
        for m in MODELS:
            for pname, opts in PRICES:
                pk = st.pick(c, m, opts, dep_rule=True)
                s = st.summary(pk, times)
                s.update(H=H, model=m, price=pname, rounds=len(times))
                if len(pk):
                    s['over3x_fair'] = int((pk.list > 3 * pk.fair).sum())
                    s['thin_picks'] = int(pk.thin.sum())
                res.append(s)
                if H == 24 and pname == 'all' and len(pk):
                    w = pk.nsmallest(5, 'realized').assign(model=m)
                    worst.append(w)
    r = pd.DataFrame(res)
    cols = ['H', 'model', 'price', 'rounds', 'picks', 'items', 'thin_picks', 'over3x_fair', 'sold', 'mean_p',
            'steady_capital_g', 'profit_g', 'ret_per_gday', 'ret_lo', 'ret_hi', 'profit_hold_g', 'ret_hold']
    r = r.reindex(columns=cols)
    r.to_csv(os.path.join(d, 'peerreport.csv'), index=False)
    pd.set_option('display.width', 250)
    print(r.fillna('').to_string(index=False))
    if worst:
        w = pd.concat(worst)
        w['buy_g'], w['list_g'], w['fair_g'], w['real_g'] = w.buy / 1e4, w.list / 1e4, w.fair / 1e4, w.realized / 1e4
        print('\nworst 5 picks per model (24h, all prices):')
        print(w[['model', 't', 'route', 'item_id', 'bonus', 'opt', 'thin', 'n_sales', 'buy_g', 'list_g', 'fair_g',
                 'p', 'real_g']].round(3).to_string(index=False))


if __name__ == '__main__':
    main()
