# Turns sim.py's settled candidates into trading strategies (model, list-price option, deposit rule, horizon, price band, route) and reports the gold each keeps deployed and what it earns.
"""Usage: python strategies.py SIM_DIR

Within a strategy, each decision time takes every candidate whose expected
value over the horizon is at least 10% of buy + deposit (and, with the
deposit rule, whose deposits over the horizon are at most half the net),
best expected return per gold first, one copy per item+suffix per sell house
held at a time. Each pick is settled on sim.py's outcome.
"""
import json
import os
import sys

import numpy as np
import pandas as pd
from sklearn.linear_model import LogisticRegression

H8 = pd.Timedelta('8h')
DEP8 = {110: 0.20, 116: 1.00}
HIGHEND_REQ = 45


def ev(p, net, dep, buy, vendor, n):
    q = 1 - p
    e = np.zeros(len(p))
    for i in range(1, n + 1):
        e += q ** (i - 1) * p * (net - (i - 1) * dep)
    return e + q ** n * (vendor - buy - n * dep)


def prepare(c, H):
    n = H // 8
    c = c.copy()
    c['dep'] = c.house.map(DEP8) * c.vendor_price
    c['tl'] = c.t + pd.to_timedelta(c.delay, unit='h')
    i = np.floor((c.sold_at - c.tl) / H8) + 1
    c['listings_used'] = np.where(c.sold_at.notna(), i, n)
    c['realized'] = np.where(c.sold_at.notna(), c.net - (c.listings_used - 1) * c.dep,
                             c.vendor_price - c.buy - n * c.dep)
    # the other bound: an unsold copy kept at its cost, only its deposits lost
    c['realized_hold'] = np.where(c.sold_at.notna(), c.realized, -n * c.dep)
    c['s8'] = (c.sold_at.notna() & (c.sold_at <= c.tl + H8)).astype(int)
    c['exit'] = c.sold_at.fillna(c.tl + pd.Timedelta(hours=H))
    c['cost'] = c.buy + c.dep
    c['hold_days'] = (c.exit - c.t) / pd.Timedelta('1D')
    c['band'] = pd.cut(c.list / 1e4, [0, 5, 20, 100, 1e9], labels=['<5g', '5-20g', '20-100g', '100g+'])
    c['highend'] = c.quality.isin(['EPIC', 'LEGENDARY']) | ((c.quality == 'RARE') & (c.req.fillna(0) >= HIGHEND_REQ))
    c['route'] = c.buy_house.astype(str) + '->' + c.house.astype(str)
    c['n'] = n
    return c


def recalibrate(c, model):
    """Walk-forward: at each decision time, a logistic fit of the first listing's outcome on
    logit(p), route and price option, over earlier candidates whose first listing had ended."""
    out = pd.Series(np.nan, index=c.index)
    raw = np.clip(c['p_' + model].values, 1e-4, 1 - 1e-4)
    X = pd.get_dummies(c[['route', 'opt']].astype(str), dtype=float)
    X['z'] = np.log(raw / (1 - raw))
    resolved = c.tl + H8 + pd.Timedelta('1h')
    for t in sorted(c.t.unique()):
        tr = resolved <= t
        if tr.sum() < 500 or c.s8[tr].nunique() < 2:
            continue
        m = LogisticRegression(C=1.0, max_iter=1000).fit(X[tr], c.s8[tr])
        now = c.t == t
        out[now] = m.predict_proba(X[now])[:, 1]
    return out


def pick(c, model, opts, dep_rule, roi=0.10, recal=True):
    d = c[c.opt.isin(opts)].copy()
    d['p'] = d['p_' + model + ('_cal' if recal else '')]
    d = d[d.p.notna()]
    d['ev'] = ev(d.p.values, d.net.values, d.dep.values, d.buy.values, d.vendor_price.values, int(d.n.iloc[0]))
    d = d[d.ev >= roi * d.cost]
    if dep_rule:
        d = d[d.n * d.dep <= 0.5 * d.net]
    d['evg'] = d.ev / d.cost
    out, held = [], {}
    for t, g in d.sort_values('evg', ascending=False).groupby('t', sort=True):
        g = g.drop_duplicates(['item_id', 'bonus', 'buy_house']).drop_duplicates(['item_id', 'bonus', 'house'])
        keep = []
        for r in g.itertuples():
            k = (r.item_id, r.bonus, r.house)
            if held.get(k, t) > t:
                continue
            held[k] = r.exit
            keep.append(r.Index)
        out.append(g.loc[keep])
    return pd.concat(out) if out else d.iloc[:0]


def summary(pk, times):
    if pk.empty:
        return dict(picks=0)
    span_days = (len(times)) * 8 / 24  # decision span
    rounds = len(times)
    gd = (pk.cost * pk.hold_days).sum()
    prof = pk.realized.sum()
    prof_hold = pk.realized_hold.sum()
    by_item = pk.groupby('item_id').realized.sum().sort_values(ascending=False)
    top5 = by_item.head(5).sum() / prof if prof > 0 else np.nan
    # steady state: gold bought per 8h round x mean time held, in rounds
    per_round = pk.cost.sum() / rounds
    hold_rounds = (pk.cost * pk.hold_days).sum() / pk.cost.sum() * 3
    rng = np.random.default_rng(0)
    items = pk.item_id.unique()
    agg = pk.assign(gd=pk.cost * pk.hold_days).groupby('item_id')[['realized', 'gd']].sum().reindex(items)
    r = []
    for _ in range(1000):
        s = agg.iloc[rng.integers(0, len(items), len(items))]
        r.append(s.realized.sum() / s.gd.sum())
    lo, hi = np.percentile(r, [5, 95])
    return dict(picks=len(pk), items=pk.item_id.nunique(), sold=round(pk.sold_at.notna().mean(), 3),
                mean_p=round(pk.p.mean(), 3), bought_per_round_g=round(per_round / 1e4, 1),
                steady_capital_g=round(per_round * hold_rounds / 1e4, 1),
                profit_g=round(prof / 1e4, 1), profit_hold_g=round(prof_hold / 1e4, 1),
                ret_hold=round(prof_hold / gd, 3), unsold_marked_g=round(pk.loc[pk.sold_at.isna(), 'vendor_price'].sum() / 1e4, 1),
                ret_per_gday=round(prof / gd, 3), ret_lo=round(lo, 3), ret_hi=round(hi, 3),
                top5_share=round(top5, 2))


def main():
    d = sys.argv[1]
    res = []
    for H in (24, 48, 72):
        f = os.path.join(d, f'cands_{H}.parquet')
        if not os.path.exists(f):
            continue
        c = prepare(pd.read_parquet(f), H)
        for model in ('xgb', 'own'):
            c[f'p_{model}_cal'] = recalibrate(c, model)
        times = sorted(c.t[c.p_xgb_cal.notna()].unique())
        c = c[c.t.isin(times)]
        for model in ('xgb', 'own'):
            for optname, opts in (('p25', ['p25']), ('med', ['med']), ('under', ['under']), ('any', ['p25', 'med', 'under'])):
                for dep_rule in (True, False):
                    pk = pick(c, model, opts, dep_rule)
                    s = summary(pk, times)
                    s.update(H=H, model=model, price=optname, dep_rule=dep_rule, rounds=len(times))
                    res.append(s)
                    if model == 'xgb' and optname == 'any' and not dep_rule:
                        for col in ('band', 'route', 'highend'):
                            for v, g in pk.groupby(col, observed=True):
                                s2 = summary(g, times)
                                s2.update(H=H, model=model, price=optname, dep_rule=dep_rule, rounds=len(times), slice=f'{col}={v}')
                                res.append(s2)
    r = pd.DataFrame(res)
    cols = ['H', 'model', 'price', 'dep_rule', 'slice', 'rounds', 'picks', 'items', 'sold', 'mean_p', 'bought_per_round_g',
            'steady_capital_g', 'profit_g', 'profit_hold_g', 'ret_hold', 'unsold_marked_g', 'ret_per_gday', 'ret_lo', 'ret_hi', 'top5_share']
    r = r.reindex(columns=cols)
    r.to_csv(os.path.join(d, 'strategies.csv'), index=False)
    pd.set_option('display.width', 250)
    print(r.fillna('').to_string(index=False))


if __name__ == '__main__':
    main()
