# Replays 110->116 gear carries on the bake-off's test listings: each model picks the carries its sell chance says to take, and the picks are scored on what actually sold.
"""Usage: python replay.py WORK.duckdb PREDS.parquet[,PREDS2.parquet...] [--models A,D_cal,...]

A carry here is one of the test window's own 116 listings (the cheapest copy of
its item+suffix there) taken as if it were ours: bought at 110's cheapest copy
of the same item+suffix in 110's latest snapshot at or before it, listed at its
price, sold if it sold within 8h (net = 85% of the price less the buy), else the
8h deposit (100% of the vendor price on Blackwater) is lost and the item kept.

Filters shared by every model, as in wow-trade's gear screen: net >= 35s, buy <=
70% of the list price, three deposits <= half the net. A model takes a carry
when p x net - (1 - p) x deposit >= 10% of buy + deposit. One carry per
item+suffix per 4h block (you hold one copy at a time).
"""
import argparse

import duckdb
import numpy as np
import pandas as pd


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('work')
    ap.add_argument('preds')
    ap.add_argument('--models', default='A,A_cal,B_cal,Bp_cal,Cpids_cal,D_cal')
    ap.add_argument('--min-roi', type=float, default=0.10)
    a = ap.parse_args()

    con = duckdb.connect(a.work, read_only=True)
    con.execute("SET TimeZone = 'UTC'")
    files = ', '.join(f"'{f}'" for f in a.preds.split(','))
    con.execute(f"CREATE TEMP TABLE p AS SELECT * FROM read_parquet([{files}], union_by_name = true) WHERE house = 116 AND is_cheapest")
    df = con.sql("""
        SELECT p.*, b.min_price AS buy, b.snapshot_time AS buy_snap
        FROM p ASOF JOIN (SELECT * FROM snap_var WHERE house = 110 AND min_price IS NOT NULL) b
          ON b.item_id = p.item_id AND b.bonus = p.bonus AND b.snapshot_time <= p.first_seen
        WHERE p.first_seen - b.snapshot_time < INTERVAL 2 HOUR
    """).df()
    df = df[df.vendor_price.notna() & (df.vendor_price > 0)].copy()
    df['net'] = np.floor(df.unit_price * 0.85) - df.buy
    df['dep'] = df.vendor_price
    elig = df[(df.net >= 3500) & (df.buy <= 0.7 * df.unit_price) & (3 * df.dep <= 0.5 * df.net)].copy()
    elig['block'] = elig.first_seen.dt.floor('4h')
    elig = elig.sort_values('first_seen').drop_duplicates(['item_id', 'bonus', 'block'])
    elig['realized'] = np.where(elig.sale_8h, elig.net, -elig.dep)
    print(f'{len(df)} 116 cheapest test listings with a 110 copy; {len(elig)} pass the shared filters '
          f'(one per key per 4h); they sold {elig.sale_8h.mean():.1%}\n')

    def row(name, pk):
        if len(pk) == 0:
            return dict(model=name, picks=0)
        return dict(model=name, picks=len(pk), items=pk.item_id.nunique(), sold=round(pk.sale_8h.mean(), 3),
                    mean_p=round(pk.p.mean(), 3) if 'p' in pk else None,
                    spent_g=round(pk.buy.sum() / 1e4, 1), realized_g=round(pk.realized.sum() / 1e4, 1),
                    ret=round(pk.realized.sum() / pk.buy.sum(), 3))

    rows = [row('take all', elig)]
    tops = {}
    for m in a.models.split(','):
        e = elig.assign(p=elig['p_' + m])
        e['ev'] = e.p * e.net - (1 - e.p) * e.dep
        pk = e[e.ev >= a.min_roi * (e.buy + e.dep)]
        rows.append(row(m, pk))
        tops[m] = e
    print(pd.DataFrame(rows).set_index('model').to_string())

    # bootstrap over items: realized gold of each model's picks minus rule A's
    rng = np.random.default_rng(0)
    items = elig.item_id.unique()
    picked = {}
    for m, e in tops.items():
        picked[m] = e.ev >= a.min_roi * (e.buy + e.dep)
    by_item = {m: elig.assign(r=np.where(picked[m], elig.realized, 0.0), sold=np.where(picked[m], elig.sale_8h, 0),
                              n=picked[m].astype(int)).groupby('item_id')[['r', 'sold', 'n']].sum().reindex(items, fill_value=0)
               for m in tops}
    draws = {m: [] for m in tops}
    for _ in range(2000):
        idx = rng.integers(0, len(items), len(items))
        for m in tops:
            draws[m].append(by_item[m].r.values[idx].sum() / 1e4)
    base = np.array(draws[a.models.split(',')[0]])
    print(f'\n## bootstrap over {len(items)} items: realized gold, and minus {a.models.split(",")[0]} (5th, 50th, 95th pct)\n')
    for m in tops:
        d = np.array(draws[m])
        q, qd = np.percentile(d, [5, 50, 95]), np.percentile(d - base, [5, 50, 95])
        print(f'{m:10s} realized {q[0]:8.1f} {q[1]:8.1f} {q[2]:8.1f}   vs base {qd[0]:8.1f} {qd[1]:8.1f} {qd[2]:8.1f}   '
              f'P(better) {np.mean(d - base > 0):.2f}')

    # same budget of picks for every model: top-N by expected return per gold
    for n in (50, 150, 400):
        rr = []
        for m, e in tops.items():
            pk = e.assign(r=e.ev / (e.buy + e.dep)).nlargest(n, 'r')
            rr.append(row(m, pk))
        print(f'\n## top {n} by expected return per gold\n')
        print(pd.DataFrame(rr).set_index('model').to_string())


if __name__ == '__main__':
    main()
