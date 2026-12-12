# Turns peerbake.py's settled candidates into strategies per sell model and list-price limit (none, the peer price, the CheapUpgrades price, both), with strategies.py's picking and summaries, and prints the bake-off table and the worst picks.
"""Usage: python peerreport.py SIM_DIR [--models xgb,own,xgbpeer,peer,dnn] [--draws N]

Sales are known only as a chance (auctions.sql p_sale), so each strategy is
settled on every sale draw of peerbake.py and the table shows the mean over
draws, with the lowest and highest profit.

Picks follow strategies.py with the gear screen's live rules: expected value
over the horizon at least 10% of buy + deposit, deposits over the horizon at
most half the net, p recalibrated walk-forward on earlier candidates, list
prices p25, median, 1c under the cheapest copy or the peer price. A limit
drops candidates listed above it:
  peer<=m      list at most m x the peer price
  net<=m       list at most m x the network price (fair_net)
  cu<=pS       list at most the CheapUpgrades price at share S of its buyers
  cuwin>=x     the key is the CheapUpgrades top pick for x of its buyers at its list price
  both         peer<=1.5 and cu<=p25
"""
import argparse
import os

import numpy as np
import pandas as pd

import strategies as st

OPTS = ['p25', 'med', 'under', 'fair']


def limits(c):
    yield 'none', np.ones(len(c), bool)
    for m in (3, 2, 1.5, 1.25):
        yield f'peer<={m}', (c.list <= m * c.fair).values
    for m in (1.5, 1.25, 1.1, 1.0):
        yield f'net<={m}', (c.list <= m * c.fair_net).values
    yield 'peer<=1.25&net<=1.25', ((c.list <= 1.25 * c.fair) & (c.list <= 1.25 * c.fair_net)).values
    for s in (10, 25, 50):
        yield f'cu<=p{s}', (c.list <= c[f'cu_p{s}']).values
    for x in (0.1, 0.25):
        yield f'cuwin>={x}', (c.cu_win >= x).values
    yield 'both', ((c.list <= 1.5 * c.fair) & (c.list <= c.cu_p25)).values
    yield 'peer<=1.5|cu', ((c.list <= 1.5 * c.fair) & ((c.list <= c.cu_p10) | c.cu_p10.isna())).values


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('sim')
    ap.add_argument('--models', default='xgb,own,xgbpeer,peer,dnn')
    ap.add_argument('--draws', type=int, default=0, help='settle on this many of the sale draws (0: all)')
    a = ap.parse_args()
    models = a.models.split(',')
    res, worst = [], []
    for H in (24, 48):
        f = os.path.join(a.sim, f'cands_{H}.parquet')
        if not os.path.exists(f):
            continue
        c0 = pd.read_parquet(f)
        c0['p_peer'] = c0.p_peer.fillna(0.0)
        ks = sorted(int(x.split('_')[-1]) for x in c0.columns if x.startswith('sold_at_'))
        ks = ks[:a.draws] if a.draws else ks
        for k in ks:
            c = c0.assign(sold_at=c0[f'sold_at_{k}'])
            c = st.prepare(c, H)
            for m in models:
                c[f'p_{m}_cal'] = st.recalibrate(c, m)
            times = sorted(c.t[c[[f'p_{m}_cal' for m in models]].notna().all(axis=1)].unique())
            c = c[c.t.isin(times)]
            for lname, mask in limits(c):
                cc = c[mask]
                for m in models:
                    pk = st.pick(cc, m, OPTS, dep_rule=True)
                    s = st.summary(pk, times)
                    s.update(H=H, limit=lname, model=m, rounds=len(times), draw=k)
                    res.append(s)
                    if H == 24 and k == ks[0] and lname in ('none', 'peer<=1.5') and len(pk):
                        worst.append(pk.nsmallest(3, 'realized').assign(model=m, limit=lname))
    r = pd.DataFrame(res)
    r.to_csv(os.path.join(a.sim, 'peerreport_draws.csv'), index=False)
    num = ['picks', 'items', 'sold', 'mean_p', 'steady_capital_g', 'profit_g', 'ret_per_gday', 'ret_lo', 'ret_hi',
           'profit_hold_g', 'ret_hold']
    g = r.groupby(['H', 'limit', 'model'], sort=False)
    out = g[num].mean().round(3)
    out['profit_min_g'] = g.profit_g.min().round(1)
    out['profit_max_g'] = g.profit_g.max().round(1)
    out['draws'] = g.size()
    out = out.reset_index()
    out.to_csv(os.path.join(a.sim, 'peerreport.csv'), index=False)
    pd.set_option('display.width', 250)
    print(out.to_string(index=False))
    if worst:
        w = pd.concat(worst)
        for k in ('buy', 'list', 'fair', 'cu_p25', 'realized'):
            w[k + '_g'] = (w[k] / 1e4).round(2)
        print('\nworst 3 picks per model (24h, first draw):')
        print(w[['limit', 'model', 'route', 'item_id', 'bonus', 'opt', 'thin', 'buy_g', 'list_g', 'fair_g', 'cu_p25_g',
                 'p', 'realized_g']].to_string(index=False))


if __name__ == '__main__':
    main()
