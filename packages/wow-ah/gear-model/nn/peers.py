# Prices gear against similar gear: a peer group's median sale price, the key's own strict sales shrunk toward it by how many there are, and the group's recent sell rate, as of any decision time.
"""A key (item + suffix) on a house gets a fair price as of time t:

- Its peer group is the finest of four with enough sold keys:
  G0 the same item, all its suffixes; G1 slot, armor class or weapon type, quality, 5-level band, suffix name;
  G2 the same without the suffix; G3 slot, quality, 10-level band.
  The band is the required level, or the item level for items with none.
- The group price is the median over its keys of each key's median strict
  sale (log price), so one busy key doesn't set it.
- The key's own sales more than OUTLIER x the group price count only when
  they fall on 2+ different days (one seller's batch, a reset or a wash trade
  happens once).
- fair = exp((n * key median + K * group median) / (n + K)), n the key's
  sales left: with few sales the group decides, with many the key does.

Sales are strict sales (auctions.sql) that ended by t - 1h, over the WINDOW
before t. The group sell rate is 8h sales / new listings of the G2 group over
listings first seen 82h to 10h before t (their outcome known by t).
"""
import numpy as np
import pandas as pd

WINDOW_D = 7
K = 3.0
OUTLIER = 3.0
MIN_KEYS = (3, 5, 5, 3)  # sold keys a group needs at G0 (item), G1, G2, G3


def prepare(con, suffix_names):
    """pattr: the peer attributes of every key in vf. suffix_names: suffix_names.parquet's path."""
    con.execute(f"""
    CREATE OR REPLACE TEMP TABLE pattr AS
    SELECT DISTINCT ON (v.item_id, v.bonus) v.item_id, v.bonus,
      coalesce(v.quality, '?') AS quality, coalesce(v.slot, '?') AS slot,
      coalesce(g.armor_class, g.weapon_type, g.item_class, '?') AS kind,
      CASE WHEN coalesce(v.req, 0) > 0 THEN 'r' || (v.req::INT // 5) ELSE 'i' || (coalesce(v.ilvl, 0)::INT // 5) END AS band,
      CASE WHEN coalesce(v.req, 0) > 0 THEN 'r' || (v.req::INT // 10) ELSE 'i' || (coalesce(v.ilvl, 0)::INT // 10) END AS band10,
      CASE WHEN v.bonus = 0 THEN 'plain' ELSE coalesce(s.suffix_name, 'b' || v.bonus) END AS sfx
    FROM vf v
    LEFT JOIN gear_items g USING (item_id)
    LEFT JOIN read_parquet('{suffix_names}') s ON s.bonus_id = v.bonus
    """)


def _ts(t):
    return pd.Timestamp(t).tz_convert('UTC').strftime('%Y-%m-%d %H:%M:%S+00')


def fair_asof(con, t, k=K, outlier=OUTLIER, window_d=WINDOW_D):
    """One row per house and key in pattr with a group or key price as of t: fair (copper),
    n_key (own sales counted), n_dropped (own sales dropped as outliers), peer_level (0 item, 1-3 the groups, -1 when
    only the key's own sales price it), gm (group price), g_rate72 and g_new72."""
    ts = _ts(t)
    lo = np.log(outlier)
    return con.sql(f"""
    WITH s AS (
      SELECT a.house, a.item_id, a.bonus, ln(a.unit_price) AS lp, a.last_seen::DATE AS d
      FROM auctions a
      WHERE a.sale_strict AND a.last_seen <= TIMESTAMPTZ '{ts}' - INTERVAL 1 HOUR
        AND a.last_seen > TIMESTAMPTZ '{ts}' - INTERVAL {window_d} DAY),
    km AS (SELECT house, item_id, bonus, median(lp) AS mk FROM s GROUP BY ALL),
    kp AS (SELECT km.*, p.* EXCLUDE (item_id, bonus) FROM km JOIN pattr p USING (item_id, bonus)),
    g0 AS (SELECT house, item_id, median(mk) AS m0, count(*) AS n0 FROM kp GROUP BY ALL),
    g1 AS (SELECT house, slot, kind, quality, band, sfx, median(mk) AS m1, count(*) AS n1 FROM kp GROUP BY ALL),
    g2 AS (SELECT house, slot, kind, quality, band, median(mk) AS m2, count(*) AS n2 FROM kp GROUP BY ALL),
    g3 AS (SELECT house, slot, quality, band10, median(mk) AS m3, count(*) AS n3 FROM kp GROUP BY ALL),
    h AS (SELECT 110 AS house UNION ALL SELECT 116),
    keys AS (
      SELECT h.house, p.*,
        CASE WHEN g0.n0 >= {MIN_KEYS[0]} THEN g0.m0 WHEN g1.n1 >= {MIN_KEYS[1]} THEN g1.m1
             WHEN g2.n2 >= {MIN_KEYS[2]} THEN g2.m2 WHEN g3.n3 >= {MIN_KEYS[3]} THEN g3.m3 END AS lgm,
        CASE WHEN g0.n0 >= {MIN_KEYS[0]} THEN 0 WHEN g1.n1 >= {MIN_KEYS[1]} THEN 1
             WHEN g2.n2 >= {MIN_KEYS[2]} THEN 2 WHEN g3.n3 >= {MIN_KEYS[3]} THEN 3 ELSE -1 END AS peer_level
      FROM pattr p CROSS JOIN h
      LEFT JOIN g0 ON g0.house = h.house AND g0.item_id = p.item_id
      LEFT JOIN g1 ON g1.house = h.house AND g1.slot = p.slot AND g1.kind = p.kind AND g1.quality = p.quality
                  AND g1.band = p.band AND g1.sfx = p.sfx
      LEFT JOIN g2 ON g2.house = h.house AND g2.slot = p.slot AND g2.kind = p.kind AND g2.quality = p.quality
                  AND g2.band = p.band
      LEFT JOIN g3 ON g3.house = h.house AND g3.slot = p.slot AND g3.quality = p.quality AND g3.band10 = p.band10),
    -- own sales far above the group count only when they fall on 2+ days
    sk AS (
      SELECT s.*, k.lgm, s.lp - k.lgm > {lo} AS high
      FROM s JOIN keys k USING (house, item_id, bonus)),
    hd AS (SELECT house, item_id, bonus, count(DISTINCT d) FILTER (high) AS high_days FROM sk GROUP BY ALL),
    own AS (
      SELECT sk.house, sk.item_id, sk.bonus,
             median(lp) FILTER (NOT coalesce(high, false) OR hd.high_days >= 2) AS mk,
             count(*) FILTER (NOT coalesce(high, false) OR hd.high_days >= 2) AS n_key,
             count(*) FILTER (coalesce(high, false) AND hd.high_days < 2) AS n_dropped
      FROM sk JOIN hd USING (house, item_id, bonus) GROUP BY ALL),
    rate AS (
      SELECT a.house, p.slot, p.kind, p.quality, p.band,
             count(*) FILTER (a.is_new) AS g_new72, count(*) FILTER (a.sale_8h) AS g_s872
      FROM auctions a JOIN pattr p USING (item_id, bonus)
      WHERE a.first_seen > TIMESTAMPTZ '{ts}' - INTERVAL 82 HOUR
        AND a.first_seen <= TIMESTAMPTZ '{ts}' - INTERVAL 10 HOUR
      GROUP BY ALL)
    SELECT k.house, k.item_id, k.bonus, k.peer_level,
           exp(k.lgm) AS gm,
           coalesce(o.n_key, 0) AS n_key, coalesce(o.n_dropped, 0) AS n_dropped,
           CASE WHEN k.lgm IS NOT NULL
                  THEN exp((coalesce(o.n_key, 0) * coalesce(o.mk, 0) + {k} * k.lgm) / (coalesce(o.n_key, 0) + {k}))
                WHEN o.n_key >= 3 THEN exp(o.mk) END AS fair,
           coalesce(r.g_new72, 0) AS g_new72,
           (coalesce(r.g_s872, 0) + 0.5) / (coalesce(r.g_new72, 0) + 5) AS g_rate72
    FROM keys k
    LEFT JOIN own o USING (house, item_id, bonus)
    LEFT JOIN rate r ON r.house = k.house AND r.slot = k.slot AND r.kind = k.kind AND r.quality = k.quality
                    AND r.band = k.band
    WHERE k.lgm IS NOT NULL OR o.n_key >= 3
    """).df()


PEER_NUM = ['lr_fair', 'lr_fair2', 'ln_n_key', 'g_rate72_logit', 'g_ln_new72', 'peer_level_f']


def add_peer(df):
    """The peer features from fair_asof's columns (merged onto rows with log_price)."""
    lr = df.log_price - np.log(df.fair.astype(float))
    df['lr_fair'] = lr.clip(-5, 5)
    df['lr_fair2'] = df.lr_fair ** 2
    df['ln_n_key'] = np.log1p(df.n_key.fillna(0).astype(float))
    r = df.g_rate72.astype(float).clip(1e-3, 1 - 1e-3)
    df['g_rate72_logit'] = np.log(r / (1 - r))
    df['g_ln_new72'] = np.log1p(df.g_new72.fillna(0).astype(float))
    df['peer_level_f'] = df.peer_level.fillna(-1).astype(float)
    return df


def add_attrs(con, d):
    """The peer attributes the deep models embed (kind: armor class or weapon type; band: the 5-level
    band) from pattr, merged onto rows with item_id and bonus."""
    a = con.sql("SELECT item_id, bonus, kind, band FROM pattr").df()
    d = d.copy()
    for k in ('item_id', 'bonus'):
        a[k] = a[k].astype('int64')
        d[k] = d[k].astype('int64')
    d = d.drop(columns=[c for c in ('kind', 'band') if c in d]).merge(a, on=['item_id', 'bonus'], how='left')
    d['kind'] = d.kind.fillna('?')
    d['band'] = d.band.fillna('?')
    return d


def fair_ticks(con, times):
    """fair_asof at each time, stacked with a column tick (for merge_asof onto listings)."""
    out = []
    for t in times:
        f = fair_asof(con, t)
        f['tick'] = pd.Timestamp(t)
        out.append(f)
    return pd.concat(out, ignore_index=True)


def attach_asof(L, ticks, lag='10h'):
    """Each listing in L gets the fair table of the latest tick at or before first_seen - lag
    (leak-free: the sales behind it ended before the listing's outcome)."""
    L = L.copy()
    L['_t'] = L.first_seen - pd.Timedelta(lag)
    L = L.sort_values('_t')
    tk = ticks.sort_values('tick')
    for c in ('house', 'item_id', 'bonus'):
        L[c] = L[c].astype('int64')
        tk[c] = tk[c].astype('int64')
    tk['tick'] = tk.tick.astype(L._t.dtype)
    cols = ['fair', 'gm', 'n_key', 'n_dropped', 'peer_level', 'g_rate72', 'g_new72']
    out = pd.merge_asof(L, tk[['house', 'item_id', 'bonus', 'tick'] + cols], left_on='_t', right_on='tick',
                        by=['house', 'item_id', 'bonus'], direction='backward')
    return out.drop(columns=['_t', 'tick'])
