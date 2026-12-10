# Prices gear the way its buyers see it: for each spec and level that CheapUpgrades would show an item to, the most it could cost and still be that player's top pick against the copies listed now, weighted by how many players are there.
"""CheapUpgrades ranks every upgrade in a slot group by gain per gold:
value = gain / ((price + 0.15 * max(50s, L^2 * 2.5s)) / 1g), with items over
its cap (50g by default) hidden. A buyer at spec s and level L buys the top
one. So, against the copies listed on a house at time t, an item stays the
top pick at (s, L, group) while its price is at most

    b = gain * 1g / other - 0.15 * max(50s, L^2 * 2.5s)

where other is the best value among the other variants listed there (no
competitor: b = the cap). Over the cells where the item is an upgrade,
weighted by the share of players at (s, L) (gear_model.py's pop):

- cu_price: the highest price at which it is still the top pick for SHARE of
  that weight (a weighted quantile of b);
- cu_reach: the weight itself, how many players it is an upgrade for;
- cu_win(price): the share of that weight for which it is the top pick at a
  given price (cu_share_at).
Uses the tables U, pop and sv that gear_model.py's d_top() writes.
"""
import numpy as np
import pandas as pd

SHARE = 0.5


def _ts(t):
    return pd.Timestamp(t).tz_convert('UTC').strftime('%Y-%m-%d %H:%M:%S+00')


def cells(con, t, vids, max_price):
    """One row per house, target vid and upgrade cell: gain, the cell's best other value at the latest
    snapshot at or before t, the player weight w and the break-even price b."""
    con.register('cu_vids', pd.DataFrame({'vid': np.asarray(sorted(set(int(v) for v in vids)), dtype='int64')}))
    ts = _ts(t)
    d = con.sql(f"""
    WITH s AS (SELECT house, max(snapshot_time) st FROM sv WHERE snapshot_time <= TIMESTAMPTZ '{ts}' GROUP BY house),
    l AS (SELECT sv.house, sv.vid, sv.min_price FROM sv JOIN s ON sv.house = s.house AND sv.snapshot_time = s.st),
    v AS (SELECT l.house, u.sid, u.L, u.grp, u.vid,
                 u.gain / ((l.min_price + 0.15 * greatest(5000, u.L * u.L * 250)) / 10000.0) AS val
          FROM l JOIN U u USING (vid)),
    top AS (SELECT house, sid, L, grp, max_by(vid, val) AS v1, max(val) AS b1,
                   coalesce(list_sort(list(val), 'DESC')[2], 0) AS b2
            FROM v GROUP BY ALL),
    k AS (SELECT h.house, u.vid, u.sid, u.L, u.grp, u.gain
          FROM U u JOIN cu_vids USING (vid) CROSS JOIN (SELECT DISTINCT house FROM s) h)
    SELECT k.house, k.vid, k.L, k.gain, p.p_default AS w,
           CASE WHEN t.v1 = k.vid THEN t.b2 ELSE coalesce(t.b1, 0) END AS other
    FROM k JOIN pop p USING (sid, L)
    LEFT JOIN top t USING (house, sid, L, grp)
    WHERE p.p_default > 0
    """).df()
    con.unregister('cu_vids')
    cost = 0.15 * np.maximum(5000, d.L.values.astype(float) ** 2 * 250)
    other = d.other.values.astype(float)
    with np.errstate(divide='ignore'):
        b = np.where(other > 0, d.gain.values * 1e4 / np.where(other > 0, other, 1) - cost, max_price)
    d['b'] = np.clip(b, 0, max_price)
    return d[['house', 'vid', 'w', 'b']]


def summarize(c, shares=(SHARE,)):
    """Per house and vid from cells(): cu_reach, and for each share s the highest price at which the
    item is the top pick for s of that weight, as cu_price (the first share) and cu_p<100 s>."""
    out = []
    for (h, v), g in c.groupby(['house', 'vid'], sort=False):
        w, b = g.w.values, g.b.values
        tot = w.sum()
        o = np.argsort(-b)
        cw = np.cumsum(w[o])
        row = [h, v, float(tot)]
        for s in shares:
            i = np.searchsorted(cw, s * tot)
            row.append(float(b[o][min(i, len(o) - 1)]))
        out.append(row)
    cols = ['house', 'vid', 'cu_reach'] + [f'cu_p{round(100 * s)}' for s in shares]
    d = pd.DataFrame(out, columns=cols)
    d['cu_price'] = d[cols[3]]
    return d


def share_at(c, rows):
    """cu_win at each row's price: rows has house, vid, price; returns an array aligned to rows."""
    m = rows[['house', 'vid', 'price']].reset_index(drop=True).reset_index().merge(c, on=['house', 'vid'])
    m['win'] = m.w * (m.b >= m.price)
    g = m.groupby('index')[['win', 'w']].sum()
    s = (g.win / g.w.where(g.w > 0)).reindex(range(len(rows)))
    return s.fillna(0.0).values
