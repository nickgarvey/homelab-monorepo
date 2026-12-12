# Ground truth for sale detection: matches each of the user's own auction postings (Journalator) to its listing in the collector's snapshots, settles how it really ended (sold, cancelled, expired) from the logs, and puts the signals a sale detector sees next to it, for every auction of those items on 110 and 116.
"""Usage: python groundtruth.py DUMP.jsonl OUT_DIR [--wowah-root ~/wow-ah] [--since 2026-11-29]

DUMP.jsonl is `journalator dump` (every character). Writes OUT_DIR/truth.parquet
(the user's matched listings with their true end and the signals) and
OUT_DIR/all.parquet (every vanished auction of those items, the same
signals, truth where it is ours).

Matching: a posting of count n at buyout B on house h at time t is n
collector auctions of the item on house h, each of one unit at B (to 1c),
or one auction of n units at B, first seen within 70 minutes after t;
earliest first. Each auction is then settled on its own.

True end of a matched listing that vanished before the last snapshot
(Journalator logs cancels, expiries and invoices when the mail is opened, so
an event only bounds the end from after):
- expired: it lasted to within 75 minutes of its posted length;
- otherwise the earliest unused event of its item logged within 48h after
  its last sighting: sold (a seller invoice on its house for its price, to
  1%, and quantity) or cancelled (a cancel on its house or an unknown one,
  of its quantity), the invoice first within one mail run;
- unknown when there is none.
"""
import argparse
import json
import os

import duckdb
import numpy as np
import pandas as pd

TL_RANK = {'SHORT': 0, 'MEDIUM': 1, 'LONG': 2, 'VERY_LONG': 3}


def load_events(path):
    rows = [json.loads(l) for l in open(path)]
    d = pd.DataFrame(rows)
    d['t'] = pd.to_datetime(d.time_utc, utc=True)
    post = d[d.section == 'Posting'].copy()
    post = post[post.house.isin([110, 116]) & post.item_id.notna()]
    fail = d[d.section == 'Failures'].copy()
    inv = d[(d.section == 'Invoices') & (d.invoiceType == 'seller')].copy()
    return post, fail, inv


def lives(con, root, since, items):
    """Every auction (kind auctions) of these items on 110/116 since `since`, with its life and the
    snapshot after its last sighting."""
    con.register('it', pd.DataFrame({'item_id': np.array(sorted(items), dtype='int64')}))
    con.execute(f"""
    CREATE OR REPLACE TEMP TABLE gl AS
      SELECT l.house, l.snapshot_time, l.auction_id, l.item_id, coalesce(l.bonus_lists[1], 0) AS bonus,
             l.quantity, l.unit_price, l.buyout, l.time_left
      FROM read_parquet(['{root}/listings/house=110/*/auctions-*.parquet',
                         '{root}/listings/house=116/*/auctions-*.parquet'], hive_partitioning = true) l
      JOIN it USING (item_id)
      WHERE l.snapshot_time >= TIMESTAMPTZ '{since}' AND l.date >= DATE '{since[:10]}'""")
    con.execute("""
    CREATE OR REPLACE TEMP TABLE snaps AS
      SELECT house, snapshot_time, lead(snapshot_time) OVER (PARTITION BY house ORDER BY snapshot_time) AS nxt,
             max(snapshot_time) OVER (PARTITION BY house) AS last_snap
      FROM (SELECT DISTINCT house, snapshot_time FROM read_parquet(
              ['""" + root + """/listings/house=110/*/auctions-*.parquet',
               '""" + root + """/listings/house=116/*/auctions-*.parquet'], hive_partitioning = true)
            WHERE snapshot_time >= TIMESTAMPTZ '""" + since + """')""")
    con.execute("""
    CREATE OR REPLACE TEMP TABLE life AS
      SELECT g.house, g.auction_id, any_value(g.item_id) AS item_id, any_value(g.bonus) AS bonus,
             any_value(g.quantity) AS quantity, coalesce(any_value(g.buyout), arg_min(g.unit_price * g.quantity, g.snapshot_time)) AS total,
             arg_min(g.unit_price, g.snapshot_time) AS unit_price,
             min(g.snapshot_time) AS first_seen, max(g.snapshot_time) AS last_seen,
             arg_min(g.time_left, g.snapshot_time) AS first_tl, arg_max(g.time_left, g.snapshot_time) AS last_tl,
             count(*) AS sightings
      FROM gl g GROUP BY 1, 2""")
    # signals at the vanish
    con.execute("""
    CREATE OR REPLACE TEMP TABLE sig AS
    WITH v AS (
      SELECT l.*, s.nxt, s.last_snap, l.last_seen < s.last_snap AS vanished
      FROM life l JOIN snaps s ON s.house = l.house AND s.snapshot_time = l.last_seen),
    batch AS (
      SELECT house, auction_id,
             count(*) OVER (PARTITION BY house, item_id, bonus, unit_price, last_seen) AS same_price_vanished
      FROM v WHERE vanished AND last_tl IN ('LONG', 'VERY_LONG')),
    rel AS (
      SELECT v.house, v.auction_id,
             bool_or(n.bonus = v.bonus) AS relist_key, true AS relist_item
      FROM v JOIN life n ON n.house = v.house AND n.item_id = v.item_id AND n.auction_id <> v.auction_id
        AND n.first_seen > v.first_seen AND n.first_seen IN (v.last_seen, v.nxt)
        AND n.unit_price BETWEEN v.unit_price * 0.85 AND v.unit_price * 1.15
      WHERE v.vanished GROUP BY 1, 2),
    cheaper AS (
      SELECT v.house, v.auction_id,
             count(*) FILTER (c.first_seen <= v.last_seen AND c.last_seen >= v.last_seen) AS n_cheaper_now,
             count(*) FILTER (c.first_seen > v.last_seen AND c.first_seen <= v.last_seen + INTERVAL 6 HOUR) AS n_cheaper_after,
             count(*) FILTER (c.first_seen <= v.last_seen AND c.last_seen >= v.last_seen AND c.bonus <> v.bonus) AS n_cheaper_other_sfx
      FROM v JOIN life c ON c.house = v.house AND c.item_id = v.item_id AND c.auction_id <> v.auction_id
        AND c.unit_price < v.unit_price
      WHERE v.vanished GROUP BY 1, 2),
    same AS (
      SELECT v.house, v.auction_id, count(*) AS n_same_key_listed
      FROM v JOIN life c ON c.house = v.house AND c.item_id = v.item_id AND c.bonus = v.bonus
        AND c.auction_id <> v.auction_id AND c.first_seen <= v.last_seen AND c.last_seen >= v.last_seen
      WHERE v.vanished GROUP BY 1, 2)
    SELECT v.*, coalesce(b.same_price_vanished, 1) AS same_price_vanished,
           coalesce(r.relist_key, false) AS relist_key, coalesce(r.relist_item, false) AS relist_item,
           coalesce(c.n_cheaper_now, 0) AS n_cheaper_now, coalesce(c.n_cheaper_after, 0) AS n_cheaper_after,
           coalesce(c.n_cheaper_other_sfx, 0) AS n_cheaper_other_sfx,
           coalesce(m.n_same_key_listed, 0) AS n_same_key_listed
    FROM v LEFT JOIN batch b USING (house, auction_id) LEFT JOIN rel r USING (house, auction_id)
    LEFT JOIN cheaper c USING (house, auction_id) LEFT JOIN same m USING (house, auction_id)
    """)
    return con.sql("SELECT * FROM sig").df()


def match(post, L):
    """[(posting index, (house, auction_id))]: up to count one-unit auctions per posting, or one of
    count units."""
    L = L.sort_values('first_seen')
    used, out = set(), []
    by = {k: g for k, g in L.groupby(['house', 'item_id'])}
    for i, p in post.sort_values('t').iterrows():
        g = by.get((int(p.house), int(p.item_id)))
        if g is None:
            continue
        n = int(p['count'])
        c = g[(g.first_seen >= p.t) & (g.first_seen <= p.t + pd.Timedelta('70min'))
              & ((g.total - p.buyout).abs() <= 1)]
        one = c[c.quantity == n] if n > 1 else c.iloc[:0]
        got = []
        for r in one.itertuples():
            if (r.house, r.auction_id) not in used:
                got = [(r.house, r.auction_id)]
                break
        if not got:
            for r in c[c.quantity == 1].itertuples():
                if (r.house, r.auction_id) not in used:
                    got.append((r.house, r.auction_id))
                    if len(got) == n:
                        break
        for k in got:
            used.add(k)
            out.append((i, k))
    return out


def settle(post, m, L, fail, inv):
    """Journalator logs cancels, expiries and sale invoices when the mail is opened (88% of cancels
    share a timestamp with another event), so an event only says the listing ended before it. A
    vanished listing that lasted to within 75 minutes of its posted length expired; otherwise it
    takes the earliest unused event of its item logged after its last sighting (within 48h): a sale
    invoice on its house for its price (to 1%) and quantity, or a cancel (its house or unknown, its
    quantity), the invoice first when both came in the same mail run."""
    L = L.set_index(['house', 'auction_id'])
    used, rows = set(), []
    ev = pd.concat([
        inv.assign(kind='sold'),
        fail[fail.failedType == 'cancelled'].assign(kind='cancelled'),
        fail[fail.failedType == 'expired'].assign(kind='expired_mail')])
    ev = ev.reset_index(drop=True)
    ev['prio'] = ev.kind.map({'sold': 0, 'cancelled': 1, 'expired_mail': 2})
    by_item = {k: g.sort_values(['t', 'prio']) for k, g in ev.groupby('item_id')}
    order = sorted(m, key=lambda x: L.loc[x[1]].last_seen)
    for i, k in order:
        p, a = post.loc[i], L.loc[k]
        q = int(a.quantity)
        end = 'open'
        if a.vanished:
            dur = p.duration_h if not pd.isna(p.duration_h) else np.nan
            lived = (a.last_seen - p.t) / pd.Timedelta('1h')
            if not np.isnan(dur) and lived >= dur - 1.25:
                end = 'expired'
            else:
                end = 'unknown'
                g = by_item.get(p.item_id)
                if g is not None:
                    c = g[(g.t >= a.last_seen) & (g.t <= a.last_seen + pd.Timedelta('48h')) & ~g.index.isin(used)]
                    ok = ((c.kind == 'sold') & (c.house == p.house) & (c['count'] == q)
                          & ((c.value - a.total).abs() <= np.maximum(1, 0.01 * a.total))) | \
                         ((c.kind == 'cancelled') & (c.house.isna() | (c.house == p.house)) & (c['count'] == q))
                    c = c[ok]
                    if len(c):
                        used.add(c.index[0])
                        end = c.kind.iloc[0]
        rows.append(dict(house=k[0], auction_id=k[1], character=p.source['character'], posted=p.t,
                         duration_h=p.duration_h, truth=end))
    return pd.DataFrame(rows)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('dump')
    ap.add_argument('out')
    ap.add_argument('--wowah-root', default=os.path.expanduser('~/wow-ah'))
    ap.add_argument('--since', default='2026-11-29 00:00:00+00')
    a = ap.parse_args()
    os.makedirs(a.out, exist_ok=True)
    post, fail, inv = load_events(a.dump)
    con = duckdb.connect()
    con.execute("SET TimeZone = 'UTC'")
    L = lives(con, a.wowah_root, a.since, set(post.item_id.astype(int)))
    for c in ('first_seen', 'last_seen', 'nxt', 'last_snap'):
        L[c] = pd.to_datetime(L[c], utc=True)
    m = match(post, L)
    T = settle(post, m, L, fail, inv)
    print(f'{len(post)} postings, {len({i for i, _ in m})} matched to {len(m)} auction listings; true ends:')
    print(T.truth.value_counts().to_string())
    A = L[L.vanished].merge(T, on=['house', 'auction_id'], how='left')
    A['ours'] = A.truth.notna()
    A.to_parquet(os.path.join(a.out, 'all.parquet'), index=False)
    A[A.ours].to_parquet(os.path.join(a.out, 'truth.parquet'), index=False)
    print(f'wrote {len(A)} vanished auctions of {A.item_id.nunique()} items, {A.ours.sum()} ours')


if __name__ == '__main__':
    main()
