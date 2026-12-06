# Replays the gear screen's live rules with a gate on the buy price as a share of the key's fair price, per route, and compares ordering a short buy list by that share against ordering by expected return.
"""Usage: python mispricereport.py SIM_DIR [LISTINGS.parquet]

SIM_DIR holds peerbake.py's cands_<H>.parquet. The fair price of a candidate
is the lower of its peer price (fair) and its network price (fair_net) on the
sell house; buy_of_fair is the buy price over it.

Live rules (as the gear screen): the deep sell model recalibrated
walk-forward, net at least 35s, list at most 1.25x both prices, the deposit
rule and a 10% expected return (strategies.pick). Every table is the mean
over peerbake's sale draws.

1. Gate: picks with buy_of_fair at most g, per route, at 24h and 48h.
2. Order: at each decision time the buyer gets only the first N picks of the
   list (copies sell while the list is worked through); the list ordered by
   buy_of_fair ascending against by expected return per gold descending.
3. With LISTINGS.parquet (peerbake's listings): of the copies each candidate
   would buy, the share first seen at that very snapshot and the share gone by
   the next one, by buy_of_fair band: how much a scan newer than the
   collector could add.
"""
import os
import sys

import numpy as np
import pandas as pd

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import strategies as st  # noqa: E402

OPTS = ['p25', 'med', 'under', 'fair']
GATES = [0.25, 0.35, 0.5, 0.7, 1.0, None]
ROUTES = ['110->110', '110->116', '116->110']
TOP_N = [5, 10, 20]


def live(c):
    c = c.copy()
    fair = np.fmin(c.fair.fillna(np.inf), c.fair_net.fillna(np.inf))
    c['buy_of_fair'] = c.buy / fair
    ok = (c.net >= 3500) & (c.list <= 1.25 * c.fair.fillna(np.inf)) & (c.list <= 1.25 * c.fair_net.fillna(np.inf))
    return c[ok & np.isfinite(c.buy_of_fair) & ~c.thin.fillna(False).astype(bool)]


def top_n(pk, n, key, asc):
    out = []
    for _, g in pk.groupby('t'):
        out.append(g.sort_values(key, ascending=asc).head(n))
    s = pd.concat(out) if out else pk.iloc[:0]
    return dict(picks=len(s), cost_g=s.cost.sum() / 1e4, profit_g=s.realized.sum() / 1e4,
                ret=s.realized.sum() / max(s.cost.sum(), 1), sold=s.sold_at.notna().mean() if len(s) else np.nan)


def main():
    sim_dir = sys.argv[1]
    listings = sys.argv[2] if len(sys.argv) > 2 else None
    gate_rows, order_rows, first = [], [], None
    for H in (24, 48):
        c0 = pd.read_parquet(os.path.join(sim_dir, f'cands_{H}.parquet'))
        ks = sorted(int(x.split('_')[-1]) for x in c0.columns if x.startswith('sold_at_'))
        for k in ks:
            c = st.prepare(c0.assign(sold_at=c0[f'sold_at_{k}']), H)
            c['p_dnn_cal'] = st.recalibrate(c, 'dnn')
            times = sorted(c.t[c.p_dnn_cal.notna()].unique())
            c = live(c[c.t.isin(times)])
            for route in ROUTES + ['all']:
                cr = c if route == 'all' else c[c.route == route]
                for g in GATES:
                    cc = cr if g is None else cr[cr.buy_of_fair <= g]
                    pk = st.pick(cc, 'dnn', OPTS, dep_rule=True)
                    s = st.summary(pk, times)
                    s.update(H=H, route=route, gate='none' if g is None else g, draw=k)
                    gate_rows.append(s)
            pk = st.pick(c, 'dnn', OPTS, dep_rule=True)
            if first is None and H == 24:
                first = pk
            for n in TOP_N:
                for name, key, asc in (('buy_of_fair', 'buy_of_fair', True), ('expected/gold', 'evg', False)):
                    s = top_n(pk, n, key, asc)
                    s.update(H=H, n=n, order=name, draw=k)
                    order_rows.append(s)
    pd.set_option('display.width', 250)
    r = pd.DataFrame(gate_rows)
    cols = [x for x in ['picks', 'items', 'sold', 'steady_capital_g', 'profit_g', 'ret_per_gday', 'ret_lo', 'ret_hi',
                        'profit_hold_g', 'ret_hold'] if x in r.columns]
    g = r.groupby(['H', 'route', 'gate'], sort=False)
    out = g[cols].mean().round(3)
    out['profit_min_g'] = g.profit_g.min().round(1)
    out['profit_max_g'] = g.profit_g.max().round(1)
    print('1. gate on buy ÷ fair (mean over draws)')
    print(out.reset_index().to_string(index=False))
    o = pd.DataFrame(order_rows).groupby(['H', 'n', 'order'], sort=False)[['picks', 'cost_g', 'profit_g', 'ret', 'sold']].mean()
    print('\n2. a buyer who gets only the first N picks per decision (all routes, no gate)')
    print(o.round(3).reset_index().to_string(index=False))
    if listings and first is not None:
        holdup(first, pd.read_parquet(listings, columns=['house', 'auction_id', 'item_id', 'bonus', 'unit_price',
                                                         'first_seen', 'last_seen']))


def holdup(pk, li):
    """Of the copies the picks buy: first seen at the decision snapshot (new within the hour), and gone
    by the next snapshot (sold or pulled within the hour)."""
    pk = pk.drop_duplicates(['t', 'buy_house', 'item_id', 'bonus']).copy()
    m = pk.merge(li, left_on=['buy_house', 'item_id', 'bonus', 'buy'], right_on=['house', 'item_id', 'bonus', 'unit_price'])
    # decisions fall on the hour, snapshots a few minutes after: the decision's snapshot is the last
    # one before it, so a copy new at it was first seen within the hour before, and one gone by the
    # next snapshot was last seen within that hour
    hour = pd.Timedelta('1h')
    m = m[(m.first_seen <= m.t) & (m.last_seen > m.t - hour)].drop_duplicates(['t', 'buy_house', 'item_id', 'bonus'])
    m['new'] = m.first_seen > m.t - hour
    m['gone_next'] = m.last_seen <= m.t
    m['band'] = pd.cut(m.buy_of_fair, [0, 0.35, 0.5, 0.7, 1, 99])
    print(f'\n3. the copies the picks bought (24h, first draw; {len(m)} of {len(pk)} matched to a listing)')
    print(m.groupby('band', observed=True).agg(n=('new', 'size'), listed_this_hour=('new', 'mean'),
                                               gone_within_hour=('gone_next', 'mean')).round(2).to_string())


if __name__ == '__main__':
    main()
