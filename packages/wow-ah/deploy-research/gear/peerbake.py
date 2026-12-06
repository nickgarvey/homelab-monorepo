# Bake-off of gear sell models in sim.py's walk-forward replay: today's XGBoost, XGBoost with peer features (gear-model/nn/peers.py) and no item ids, and a peer-only logistic model, each also offered a list price at the peer fair price.
"""Usage: python peerbake.py WORK.duckdb LISTINGS.parquet SUFFIX_NAMES.parquet OUT_DIR [--start TS] [--horizons 24,48]

Same decision times, candidates and settlement as sim.py, with two changes:
- the universe adds keys with fewer than 3 strict sales on the sell house
  when a peer group prices them (thin = True), offered only at the fair price;
- every key is also offered at its fair price (opt 'fair'), capped 1c under
  a cheaper copy on the sell house.
Models, each giving p per 8h listing at the candidate's price:
- xgb      today's: XGBoost, item id as a category, key/item/other-house history
- xgbpeer  XGBoost on the same features plus the peer features, no item id
- peer     logistic regression on the peer features only (price vs fair,
           group sell rate, own-sale count, peer level), house and quality
- dnn      a residual MLP with embeddings of the item, key and its kind of gear
           (gear-model/nn/dnn.py) on the same features plus the peer features
- own      the own-record rule
Each candidate also gets its network price (fair_net: gear-model/nn/pricenet.py
trained daily, the key's own median sale shrunk toward it) and its CheapUpgrades price (gear-model/nn/cuprice.py):
cu_price, cu_reach and cu_win at its list price.
Writes OUT_DIR/cands_<H>.parquet; peerreport.py turns them into strategies.
"""
import argparse
import os
import sys

import duckdb
import numpy as np
import pandas as pd
from sklearn.linear_model import LogisticRegression
from sklearn.preprocessing import StandardScaler

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(HERE, '..', '..', 'gear-model', 'nn'))
sys.path.insert(0, HERE)
import bakeoff as bo  # noqa: E402
import cuprice  # noqa: E402
import dnn  # noqa: E402
import peers  # noqa: E402
import pricenet  # noqa: E402
import sim  # noqa: E402

H8 = pd.Timedelta('8h')
CU_SHARES = (0.1, 0.25, 0.5)  # shares of a key's buyers it must win at the CheapUpgrades price
MAX_PRICE = 500000  # CheapUpgrades' default price cap (gear_model.py --max-price)
XGBPEER_COLS = bo.ALL_NUM + peers.PEER_NUM + ['house116']
PEER_COLS = peers.PEER_NUM + ['house116']
DNN_COLS = bo.ALL_NUM + peers.PEER_NUM


def split(L, t):
    known = t - pd.Timedelta('10h')
    tr = L[L.first_seen < known - pd.Timedelta('24h')]
    va = L[(L.first_seen >= known - pd.Timedelta('24h')) & (L.first_seen < known)]
    return tr, va


def per_house_platt(f, va):
    pv = f(va)
    cal = {h: bo.platt(pv[va.house.values == h], bo.label(va)[va.house.values == h])
           for h in (110, 116)}

    def pred(d):
        p = f(d)
        out = np.zeros(len(d))
        for h in (110, 116):
            m = d.house.values == h
            if m.any():
                out[m] = cal[h](p[m])
        return out
    return pred


def train_xgbpeer(L, t):
    tr, va = split(L, t)
    return per_house_platt(bo.fit_gbm(tr, va, use_ids=False, cols=XGBPEER_COLS), va)


def train_peer(L, t, sample=600000):
    """Logistic on the peer features, house and quality, over the 72h of listings labelled by t
    (recent enough to follow the market; it needs no early-stopping slice)."""
    known = t - pd.Timedelta('10h')
    tr = L[(L.first_seen < known) & (L.first_seen >= known - pd.Timedelta('72h')) & L.fair.notna()]
    tr = tr.sample(n=min(sample, len(tr)), random_state=1)

    def X(d):
        x = d[PEER_COLS].astype(float).fillna(0)
        for q in ('UNCOMMON', 'RARE', 'EPIC'):
            x[f'q_{q}'] = (d.quality.astype(str) == q).astype(float)
        x['lr_h116'] = x.lr_fair * x.house116
        return x
    sc = StandardScaler().fit(X(tr))
    m = bo.fit_soft_logistic(sc.transform(X(tr)), bo.label(tr), C=1.0, max_iter=3000)
    bo.log(f'  peer logistic on {len(tr)} listings: ' +
           ', '.join(f'{c} {w:+.2f}' for c, w in zip(X(tr).columns, m.coef_[0])))

    def pred(d):
        p = m.predict_proba(sc.transform(X(d)))[:, 1]
        return np.where(d.fair.notna(), p, np.nan)
    return pred


def candidates(con, t, vf, fair):
    """sim.candidates plus thin keys priced by their group and the 'fair' price option."""
    ts = t.strftime('%Y-%m-%d %H:%M:%S+00')
    act = con.sql(f"""
        WITH a AS (SELECT x.house, x.item_id, x.bonus, x.unit_price
                   FROM auctions x JOIN (SELECT house, max(snapshot_time) s FROM snaps
                                         WHERE snapshot_time <= TIMESTAMPTZ '{ts}' GROUP BY house) m
                     ON m.house = x.house AND x.first_seen <= m.s AND x.last_seen >= m.s)
        SELECT house, item_id, bonus, min(unit_price) p1,
               list(unit_price ORDER BY unit_price)[2] p2, count(*) n_var
        FROM a GROUP BY ALL""").df()
    nitem = act.groupby(['house', 'item_id']).n_var.sum().rename('n_item').reset_index()
    sales = con.sql(f"""SELECT house, item_id, bonus, count(*) n_sales,
            quantile_cont(unit_price, 0.25) p25, median(unit_price) med
        FROM auctions WHERE sale_strict AND last_seen <= TIMESTAMPTZ '{ts}' - INTERVAL 1 HOUR
        GROUP BY ALL""").df()
    fr = fair[['house', 'item_id', 'bonus', 'fair']]
    rows = []
    for b, s, delay in sim.ROUTES:
        buy = act[act.house == b][['item_id', 'bonus', 'p1']].rename(columns={'p1': 'buy'})
        sell = act[act.house == s][['item_id', 'bonus', 'p1', 'p2', 'n_var']]
        c = buy.merge(sales[sales.house == s].drop(columns='house'), on=['item_id', 'bonus'], how='left')
        c = c.merge(fr[fr.house == s].drop(columns='house'), on=['item_id', 'bonus'], how='left')
        c['n_sales'] = c.n_sales.fillna(0)
        c = c[(c.n_sales >= 3) | c.fair.notna()]
        c = c.merge(sell, on=['item_id', 'bonus'], how='left')
        if b == s:
            c['under'] = c.p2 - 1
            c['n_var'] = c.n_var - 1
        else:
            c['under'] = c.p1 - 1
        c['n_var'] = c.n_var.fillna(0)
        c['thin'] = c.n_sales < 3
        for opt in ('p25', 'med', 'under', 'fair'):
            d = c if opt == 'fair' else c[~c.thin]
            d = d.copy()
            d['list'] = d[opt]
            if opt != 'under':
                cheaper = d.under.notna() & (d.under < d.list)
                d.loc[cheaper, 'list'] = d.loc[cheaper, 'under']
            d = d[d.list.notna() & (d.list > 0)]
            d['opt'], d['buy_house'], d['house'], d['delay'] = opt, b, s, delay
            rows.append(d)
    c = pd.concat(rows, ignore_index=True).drop(columns='fair')
    c['list'] = np.floor(c.list)
    c = c.merge(vf, on=['item_id', 'bonus'], how='inner')
    c = c[c.vendor_price.notna() & (c.vendor_price > 0)]
    c['net'] = np.floor(c.list * (1 - c.house.map(sim.CUT))) - c.buy
    c = c[c.net >= sim.MIN_NET].drop_duplicates(['buy_house', 'house', 'item_id', 'bonus', 'list'])
    c = c.merge(nitem, on=['house', 'item_id'], how='left')
    c['t'] = t
    return c


def load_listings(con, listings, suffix_names):
    """dataset.py's listings with peer features as of each listing, history features, and the peer
    attributes (kind, band) the deep model embeds. Also runs peers.prepare on con."""
    peers.prepare(con, suffix_names)
    last = pd.Timestamp(con.sql("SELECT max(snapshot_time) FROM snaps").fetchone()[0]).tz_convert('UTC')
    first = pd.Timestamp(con.sql("SELECT min(snapshot_time) FROM snaps").fetchone()[0]).tz_convert('UTC')
    L = pd.read_parquet(listings)
    L['first_seen'] = pd.to_datetime(L.first_seen, utc=True)
    L['sale_8h'] = L.sale_8h.astype(bool)
    ticks = pd.date_range((first + pd.Timedelta('1D')).ceil('4h'), last, freq='4h')
    bo.log(f'fair prices at {len(ticks)} ticks')
    L = peers.add_peer(peers.attach_asof(L, peers.fair_ticks(con, ticks)))
    L = bo.add_hist(L)
    L = add_attrs(con, L)
    bo.log(f'{len(L)} listings, {L.fair.notna().mean():.1%} with a fair price')
    return L


def add_attrs(con, d):
    a = con.sql("SELECT item_id, bonus, kind, band FROM pattr").df()
    for k in ('item_id', 'bonus'):
        a[k] = a[k].astype('int64')
        d[k] = d[k].astype('int64')
    d = d.drop(columns=[c for c in ('kind', 'band') if c in d]).merge(a, on=['item_id', 'bonus'], how='left')
    d['kind'] = d.kind.fillna('?')
    d['band'] = d.band.fillna('?')
    return d


def train_dnn(L, t, seeds=3):
    """The deep model, the mean of SEEDS trainings, Platt-calibrated per house."""
    tr, va = split(L, t)
    fs = [dnn.fit_dnn(tr, va, DNN_COLS, seed=s) for s in range(1, seeds + 1)]
    return per_house_platt(lambda d: np.mean([f(d) for f in fs], axis=0), va)


PRICE_K = 3  # own sales' weight against the network price, as in pricebench.py


def train_price(con, T, t, seeds=2):
    """The price network on likely sales before t - 1h; returns fair_net(rows) -> copper: the key's own
    median sale on the house before then, shrunk toward the network's price (PRICE_K)."""
    S = pricenet.sales(con, before=t - pd.Timedelta('1h'))
    fs = [pricenet.fit(S, T, seed=s, epochs=150, patience=10) for s in range(1, seeds + 1)]
    own = S.groupby(['house', 'item_id', 'bonus']).lp.agg(['median', 'size']).reset_index()

    def fair_net(rows):
        r = rows[['house', 'item_id', 'bonus']].astype('int64').reset_index(drop=True)
        net = np.mean([f(r) for f in fs], axis=0)
        o = r.merge(own, on=['house', 'item_id', 'bonus'], how='left')
        n = o['size'].fillna(0).values
        return np.exp((n * o['median'].fillna(0).values + PRICE_K * net) / (n + PRICE_K))
    return fair_net


def train_all(L, t):
    return dict(xgb=sim.train_model(L, t), xgbpeer=train_xgbpeer(L, t), peer=train_peer(L, t), dnn=train_dnn(L, t))


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('work')
    ap.add_argument('listings')
    ap.add_argument('suffix_names')
    ap.add_argument('out')
    ap.add_argument('--start', default='2026-12-02 00:00:00+00')
    ap.add_argument('--horizons', default='24,48')
    a = ap.parse_args()
    os.makedirs(a.out, exist_ok=True)
    con = duckdb.connect(a.work, read_only=True)
    con.execute("SET TimeZone = 'UTC'")
    last = pd.Timestamp(con.sql("SELECT max(snapshot_time) FROM snaps").fetchone()[0]).tz_convert('UTC')

    L = load_listings(con, a.listings, a.suffix_names)
    T = pricenet.item_table(con)

    vmap = con.sql("SELECT vid, item_id::BIGINT AS item_id, bonus::BIGINT AS bonus FROM vmap").df()
    vf = con.sql("SELECT item_id, bonus, req, ilvl, quality, slot, vendor_price, scored, d_any_default, n_classes, gain_pct FROM vf").df()
    dtop_all = con.sql("""SELECT d.house, d.snapshot_time, m.item_id, m.bonus, d.d_top_default AS d_top
                          FROM dtop d JOIN vmap m USING (vid)""").df()
    dtop_all['snapshot_time'] = pd.to_datetime(dtop_all.snapshot_time, utc=True)
    horizons = [int(h) for h in a.horizons.split(',')]
    times = list(pd.date_range(pd.Timestamp(a.start), last - pd.Timedelta(hours=min(horizons) + 8), freq='8h'))
    bo.log(f'{len(times)} decision times from {times[0]} to {times[-1]}; data to {last}')
    allc, models, model_day = [], None, None
    for t in times:
        if model_day != t.floor('1D'):
            models = train_all(L, t)
            fair_net = train_price(con, T, t)
            model_day = t.floor('1D')
        fair = peers.fair_asof(con, t)
        c = candidates(con, t, vf, fair)
        k, i, o = sim.asof_hist(con, t)
        dt = dtop_all[(dtop_all.snapshot_time <= t) & (dtop_all.snapshot_time > t - pd.Timedelta('2h'))] \
            .sort_values('snapshot_time').drop_duplicates(['house', 'item_id', 'bonus'], keep='last')[['house', 'item_id', 'bonus', 'd_top']]
        d = sim.features(c, k, i, o, dt)
        d = d.merge(fair[['house', 'item_id', 'bonus', 'fair', 'gm', 'n_key', 'n_dropped', 'peer_level',
                          'g_rate72', 'g_new72']], on=['house', 'item_id', 'bonus'], how='left')
        d = peers.add_peer(d)
        d = add_attrs(con, d)
        d = d.merge(vmap, on=['item_id', 'bonus'], how='left')
        cc = cuprice.cells(con, t, d.vid.dropna().unique(), MAX_PRICE)
        d = d.merge(cuprice.summarize(cc, CU_SHARES), on=['house', 'vid'], how='left')
        d['cu_win'] = cuprice.share_at(cc, d.assign(price=d.list, vid=d.vid.fillna(-1).astype('int64')))
        for name, f in models.items():
            d[f'p_{name}'] = f(d)
        d['fair_net'] = fair_net(d)
        kk = d.k_s8.fillna(0) / d.k_new.where(d.k_new > 0)
        ii = d.i_s8.fillna(0) / d.i_new.where(d.i_new > 0)
        d['p_own'] = np.minimum(np.where(d.k_s8.fillna(0) >= 3, kk, ii), 0.6)
        d['p_own'] = d.p_own.fillna(0)
        keep = ['t', 'buy_house', 'house', 'delay', 'item_id', 'bonus', 'quality', 'req', 'ilvl', 'vendor_price',
                'buy', 'list', 'opt', 'net', 'n_sales', 'p25', 'med', 'fair', 'gm', 'n_key', 'n_dropped',
                'peer_level', 'thin', 'fair_net', 'cu_p10', 'cu_p25', 'cu_p50', 'cu_reach', 'cu_win', 'p_xgb', 'p_xgbpeer', 'p_peer', 'p_dnn', 'p_own']
        allc.append(d[keep])
        bo.log(f'{t}: {len(d)} candidates ({d.thin.sum()} thin), {d[["item_id", "bonus"]].drop_duplicates().shape[0]} keys')
    c = pd.concat(allc, ignore_index=True)
    for H in horizons:
        ch = c[c.t + pd.to_timedelta(c.delay, unit='h') + pd.Timedelta(hours=H) <= last]
        ch = sim.settle_draws(con, ch, H)
        ch.to_parquet(os.path.join(a.out, f'cands_{H}.parquet'), index=False)
        bo.log(f'H={H}: {len(ch)} candidates over {ch.t.nunique()} decision times, {ch.p_sold.mean():.1%} would sell')


if __name__ == '__main__':
    main()
