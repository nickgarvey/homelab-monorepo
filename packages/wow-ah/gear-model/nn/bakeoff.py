# Compares sell models for gear listings (the own-history rule wow-trade decides with, the logistic model, XGBoost, an MLP with item embeddings) on a time split of dataset.py's listings.parquet.
"""Usage: python bakeoff.py LISTINGS.parquet OUT_DIR [--val 'ts'] [--test 'ts'] [--seeds N] [--only A,B,...]

Train on listings first seen before --val, calibrate/early-stop on [--val, --test),
score on [--test, end). Writes OUT_DIR/preds.parquet (test rows with every model's p)
and OUT_DIR/metrics.json, and prints the tables.
"""
import argparse
import json
import os
import sys
import time

import numpy as np
import pandas as pd
from sklearn.linear_model import LogisticRegression
from sklearn.metrics import roc_auc_score, log_loss, brier_score_loss
from sklearn.preprocessing import StandardScaler

GM_BASE = ['req', 'ilvl', 'log_price', 'log_vendor', 'vendor_missing', 'log_n_var', 'log_n_item', 'price_rel']
GM_MODEL = ['ld_any_default', 'ld_top_default', 'n_classes', 'gain_pct', 'unscored']
CATS = ['quality', 'slot']
GEAR_MAX_PSELL = 0.60  # wow-trade gear.go GearMaxPSell
EPS = 1e-4


def log(*a):
    print(time.strftime('%H:%M:%S'), *a, flush=True)


def add_hist(df):
    """Rates, counts and price-vs-past-sales features from the as-of history columns."""
    for p in ('k', 'i'):
        n, s = df[f'{p}_new'].fillna(0), df[f'{p}_s8'].fillna(0)
        df[f'{p}_ln_new'] = np.log1p(n)
        df[f'{p}_ln_s8'] = np.log1p(s)
        df[f'{p}_rate'] = (s + 0.5) / (n + 5)  # shrunk toward ~10%
        n3, s3 = df[f'{p}_new72'].fillna(0), df[f'{p}_s872'].fillna(0)
        df[f'{p}_rate72'] = (s3 + 0.5) / (n3 + 5)
        df[f'{p}_ln_new72'] = np.log1p(n3)
        mean = df[f'{p}_lps'] / s.where(s > 0)
        df[f'{p}_px_vs_sold'] = (df.log_price - mean).fillna(0).clip(-5, 5)
        df[f'{p}_px_missing'] = mean.isna().astype(float)
    df['o_ln_new'] = np.log1p(df.o_new.fillna(0))
    df['o_rate'] = (df.o_s8.fillna(0) + 0.5) / (df.o_new.fillna(0) + 5)
    df['o_px_vs_sold'] = (df.log_price - df.o_lps_mean).fillna(0).clip(-5, 5)
    df['o_px_missing'] = df.o_lps_mean.isna().astype(float)
    hr = df.first_seen.dt.hour + df.first_seen.dt.minute / 60
    df['hr_sin'], df['hr_cos'] = np.sin(2 * np.pi * hr / 24), np.cos(2 * np.pi * hr / 24)
    df['is_cheapest_f'] = df.is_cheapest.fillna(False).astype(float)
    df['house116'] = (df.house == 116).astype(float)
    for c in ('quality', 'slot'):
        df[c] = np.where(df[c].isna(), 'NA', df[c].astype(object)).astype(str)
    return df


HIST = ['k_ln_new', 'k_ln_s8', 'k_rate', 'k_rate72', 'k_ln_new72', 'k_px_vs_sold', 'k_px_missing',
        'i_ln_new', 'i_ln_s8', 'i_rate', 'i_rate72', 'i_ln_new72', 'i_px_vs_sold', 'i_px_missing',
        'o_ln_new', 'o_rate', 'o_px_vs_sold', 'o_px_missing', 'hr_sin', 'hr_cos', 'is_cheapest_f']
ALL_NUM = GM_BASE + GM_MODEL + HIST


def rule_a(df):
    """gear.go's market p: the key's 8h sales / new listings when it has 3+ sales, else the item's
    (all suffixes pooled), capped at 60%. gear.go also scales by the share of 'genuine' sales, which
    this data does not carry, so this is the rule's upper end."""
    k = df.k_s8.fillna(0) / df.k_new.where(df.k_new > 0)
    i = df.i_s8.fillna(0) / df.i_new.where(df.i_new > 0)
    p = np.where(df.k_s8.fillna(0) >= 3, k, i)
    p = pd.Series(p, index=df.index).fillna(0.0)
    return np.minimum(p, GEAR_MAX_PSELL).values, (df.k_s8.fillna(0) >= 3) | (df.i_s8.fillna(0) >= 3)


def design(df, cols, cats, ref=None):
    X = df[cols].astype(float).fillna(0).copy()
    for c in cats:
        X = X.join(pd.get_dummies(df[c].astype(str), prefix=c, dtype=float))
    if ref is not None:
        X = X.reindex(columns=ref, fill_value=0.0)
    return X


def fit_logit(tr, cols, sample=400000, seed=1):
    t = tr.sample(n=min(sample, len(tr)), random_state=seed)
    X = design(t, cols, CATS)
    sc = StandardScaler().fit(X)
    m = LogisticRegression(max_iter=3000, C=1.0).fit(sc.transform(X), t.sale_8h.astype(int))
    return lambda d: m.predict_proba(sc.transform(design(d, cols, CATS, list(X.columns))))[:, 1]


def label(d):
    """The 8h sale label to fit: the chance it was bought within 8h (p_sale_8h, auctions.sql) when
    the data has it, else the yes/no sale_8h."""
    return (d.p_sale_8h if 'p_sale_8h' in d else d.sale_8h).astype(float).values


def fit_soft_logistic(X, y, **kw):
    """LogisticRegression on labels in [0, 1]: each row twice, as a sale weighted y and as no sale
    weighted 1 - y."""
    y = np.asarray(y, dtype=float)
    X2 = np.concatenate([X, X])
    yy = np.concatenate([np.ones(len(y)), np.zeros(len(y))])
    w = np.concatenate([y, 1 - y])
    return LogisticRegression(**kw).fit(X2, yy, sample_weight=w)


def platt(p_val, y_val):
    """Per-model recalibration fitted on the validation slice: logistic on logit(p); y may be a
    chance in [0, 1]."""
    z = np.log(np.clip(p_val, EPS, 1 - EPS) / (1 - np.clip(p_val, EPS, 1 - EPS)))
    m = fit_soft_logistic(z.reshape(-1, 1), y_val, C=1e6)

    def f(p):
        zz = np.log(np.clip(p, EPS, 1 - EPS) / (1 - np.clip(p, EPS, 1 - EPS)))
        return m.predict_proba(zz.reshape(-1, 1))[:, 1]
    return f


# --------------------------------------------------------------------------- gradient boosting

_DEVICE = None


def xgb_device():
    """'cuda' when this XGBoost was built with CUDA and a GPU trains, else 'cpu';
    WOW_GEAR_XGB_DEVICE=cpu|cuda overrides."""
    global _DEVICE
    if _DEVICE is None:
        import xgboost as xgb
        _DEVICE = os.environ.get('WOW_GEAR_XGB_DEVICE', '')
        if _DEVICE not in ('cpu', 'cuda'):
            _DEVICE = 'cpu'
            if xgb.build_info().get('USE_CUDA'):
                try:
                    d = xgb.DMatrix(np.array([[0.0], [1.0]]), label=np.array([0, 1]))
                    xgb.train(dict(device='cuda', tree_method='hist', verbosity=0), d, num_boost_round=1)
                    _DEVICE = 'cuda'
                except xgb.core.XGBoostError:
                    pass
    return _DEVICE


def fit_gbm(tr, va, use_ids, seed=1, cols=None):
    """XGBoost (hist, on the GPU when xgb_device says so) on every numeric feature (or cols), slot
    and quality as categories, and with use_ids the item id as a category too."""
    import xgboost as xgb
    cols = cols or ALL_NUM + ['house116']
    cats = {c: pd.Index(pd.unique(tr[c].astype(str))) for c in CATS}
    items = pd.Index(pd.unique(tr.item_id))

    def frame(d):
        X = d[cols].astype(float).copy()
        for c in CATS:
            X[c] = pd.Categorical(d[c].astype(str), categories=cats[c])
        if use_ids:
            X['item_id'] = pd.Categorical(d.item_id, categories=items)
        return X
    dtr = xgb.DMatrix(frame(tr), label(tr), enable_categorical=True, nthread=-1)
    dva = xgb.DMatrix(frame(va), label(va), enable_categorical=True, nthread=-1)
    params = dict(objective='binary:logistic', eval_metric='logloss', tree_method='hist', eta=0.1,
                  max_depth=8, min_child_weight=50, subsample=0.8, colsample_bytree=0.8, reg_lambda=1.0,
                  max_cat_to_onehot=8, max_cat_threshold=64, seed=seed, nthread=0, device=xgb_device(),
                  max_bin=128)
    b = xgb.train(params, dtr, num_boost_round=3000, evals=[(dva, 'val')], early_stopping_rounds=50,
                  verbose_eval=False)
    log(f'  xgb ids={use_ids} on {xgb_device()}: {b.best_iteration} rounds')

    def pred(d):
        return b.predict(xgb.DMatrix(frame(d), enable_categorical=True, nthread=-1),
                         iteration_range=(0, b.best_iteration + 1))
    return pred


# --------------------------------------------------------------------------- MLP

def fit_mlp(tr, va, seed=1, width=256, depth=3, emb=16, drop=0.2, wd=1e-4, id_drop=0.1,
            epochs=40, batch=8192, lr=2e-3, w116=1.0):
    import torch
    import torch.nn as nn
    torch.manual_seed(seed)
    np.random.seed(seed)
    dev = 'cuda'
    cols = ALL_NUM + ['house116']
    sc = StandardScaler().fit(tr[cols].astype(float).fillna(0))

    # id vocabularies from train only; 0 = unknown
    idcols = {'item_id': tr.item_id, 'key': tr.item_id.astype(str) + ':' + tr.bonus.astype(str),
              'bonus': tr.bonus, 'slot': tr.slot.astype(str), 'quality': tr.quality.astype(str),
              'house': tr.house}
    vocab = {c: {v: i + 1 for i, v in enumerate(pd.unique(s))} for c, s in idcols.items()}

    def enc(d):
        raw = {'item_id': d.item_id, 'key': d.item_id.astype(str) + ':' + d.bonus.astype(str),
               'bonus': d.bonus, 'slot': d.slot.astype(str), 'quality': d.quality.astype(str),
               'house': d.house}
        ids = np.stack([raw[c].map(vocab[c]).fillna(0).astype('int64').values for c in vocab], 1)
        x = sc.transform(d[cols].astype(float).fillna(0)).astype('float32')
        return torch.tensor(x, device=dev), torch.tensor(ids, device=dev)

    sizes = [len(vocab[c]) + 1 for c in vocab]
    edims = [emb * 2 if c in ('item_id', 'key') else max(4, emb // 2) for c in vocab]
    droppable = torch.tensor([c in ('item_id', 'key') for c in vocab], device=dev)

    class Net(nn.Module):
        def __init__(self):
            super().__init__()
            self.embs = nn.ModuleList([nn.Embedding(n, e) for n, e in zip(sizes, edims)])
            d_in = len(cols) + sum(edims)
            layers = []
            for _ in range(depth):
                layers += [nn.Linear(d_in, width), nn.BatchNorm1d(width), nn.SiLU(), nn.Dropout(drop)]
                d_in = width
            layers += [nn.Linear(d_in, 1)]
            self.mlp = nn.Sequential(*layers)

        def forward(self, x, ids):
            e = [m(ids[:, j]) for j, m in enumerate(self.embs)]
            return self.mlp(torch.cat([x] + e, 1)).squeeze(1)

    xtr, itr = enc(tr)
    ytr = torch.tensor(tr.sale_8h.astype('float32').values, device=dev)
    wtr = torch.tensor(np.where(tr.house.values == 116, w116, 1.0).astype('float32'), device=dev)
    xva, iva = enc(va)
    yva = va.sale_8h.astype(int).values
    net = Net().to(dev)
    opt = torch.optim.AdamW(net.parameters(), lr=lr, weight_decay=wd)
    sched = torch.optim.lr_scheduler.CosineAnnealingLR(opt, epochs)
    lossf = nn.BCEWithLogitsLoss(reduction='none')

    def predict(x, ids):
        net.eval()
        out = []
        with torch.no_grad():
            for s in range(0, len(x), 65536):
                out.append(torch.sigmoid(net(x[s:s + 65536], ids[s:s + 65536])))
        return torch.cat(out).cpu().numpy()

    best, best_state, bad = 1e9, None, 0
    n = len(xtr)
    for ep in range(epochs):
        net.train()
        perm = torch.randperm(n, device=dev)
        for s in range(0, n, batch):
            b = perm[s:s + batch]
            ids = itr[b]
            if id_drop > 0:
                m = (torch.rand(ids.shape, device=dev) < id_drop) & droppable
                ids = ids.masked_fill(m, 0)
            loss = (lossf(net(xtr[b], ids), ytr[b]) * wtr[b]).mean()
            opt.zero_grad(set_to_none=True)
            loss.backward()
            opt.step()
        sched.step()
        pv = predict(xva, iva)
        m116 = (va.house.values == 116)
        ll = log_loss(yva[m116], np.clip(pv[m116], EPS, 1 - EPS))
        if ll < best - 1e-5:
            best, bad = ll, 0
            best_state = {k: v.detach().clone() for k, v in net.state_dict().items()}
        else:
            bad += 1
            if bad >= 5:
                break
    net.load_state_dict(best_state)
    log(f'  mlp seed={seed}: best val 116 logloss {best:.4f} at ~epoch {ep - bad}')

    def pred(d):
        x, ids = enc(d)
        return predict(x, ids)
    return pred


# --------------------------------------------------------------------------- metrics

def metrics(y, p):
    p = np.clip(p, EPS, 1 - EPS)
    if y.min() == y.max():
        return {}
    return {'n': int(len(y)), 'rate': float(y.mean()), 'mean_p': float(p.mean()),
            'auc': float(roc_auc_score(y, p)), 'logloss': float(log_loss(y, p)), 'brier': float(brier_score_loss(y, p))}


def deciles(y, p, q=10):
    d = pd.DataFrame({'y': y, 'p': p})
    d['bin'] = pd.qcut(d.p.rank(method='first'), q, labels=False)
    return d.groupby('bin').agg(n=('y', 'size'), mean_p=('p', 'mean'), rate=('y', 'mean')).round(4)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('listings')
    ap.add_argument('out')
    ap.add_argument('--val', default='2026-12-03 12:00:00+00')
    ap.add_argument('--test', default='2026-12-04 12:00:00+00')
    ap.add_argument('--test-end', default=None, help='score only listings first seen before this')
    ap.add_argument('--seeds', type=int, default=3)
    ap.add_argument('--only', default='A,B,B+,C,C+ids,D')
    ap.add_argument('--shuffle-labels', action='store_true', help='leak check: train on permuted labels')
    ap.add_argument('--mlp', default='{}', help='JSON overrides for fit_mlp')
    a = ap.parse_args()
    only = set(a.only.split(','))
    os.makedirs(a.out, exist_ok=True)

    df = pd.read_parquet(a.listings)
    df['first_seen'] = pd.to_datetime(df.first_seen, utc=True)
    df = add_hist(df)
    df['sale_8h'] = df.sale_8h.astype(bool)
    val, test = pd.Timestamp(a.val), pd.Timestamp(a.test)
    tr, va, te = df[df.first_seen < val], df[(df.first_seen >= val) & (df.first_seen < test)], df[(df.first_seen >= test) & (df.first_seen < (pd.Timestamp(a.test_end) if a.test_end else df.first_seen.max() + pd.Timedelta('1s')))].copy()
    if a.shuffle_labels:
        tr = tr.assign(sale_8h=np.random.default_rng(0).permutation(tr.sale_8h.values))
    log(f'train {len(tr)}, val {len(va)}, test {len(te)}; test 116 {int((te.house == 116).sum())}')

    preds = {}  # name -> (p_val, p_test)
    if 'A' in only:
        preds['A'] = (rule_a(va)[0], rule_a(te)[0])
    if 'B' in only:
        log('B: logistic, current features (per house)')
        pv, pt = np.zeros(len(va)), np.zeros(len(te))
        for h in (110, 116):
            f = fit_logit(tr[tr.house == h], GM_BASE + GM_MODEL)
            pv[va.house.values == h] = f(va[va.house == h])
            pt[te.house.values == h] = f(te[te.house == h])
        preds['B'] = (pv, pt)
    if 'B+' in only:
        log('B+: logistic + history (per house)')
        pv, pt = np.zeros(len(va)), np.zeros(len(te))
        for h in (110, 116):
            f = fit_logit(tr[tr.house == h], ALL_NUM)
            pv[va.house.values == h] = f(va[va.house == h])
            pt[te.house.values == h] = f(te[te.house == h])
        preds['B+'] = (pv, pt)
    for name, ids in (('C', False), ('C+ids', True)):
        if name in only:
            log(f'{name}: XGBoost, both houses')
            f = fit_gbm(tr, va, ids)
            preds[name] = (f(va), f(te))
    if 'D' in only:
        log('D: MLP with embeddings, both houses')
        kw = json.loads(a.mlp)
        pvs, pts = [], []
        for s in range(a.seeds):
            f = fit_mlp(tr, va, seed=s + 1, **kw)
            pvs.append(f(va))
            pts.append(f(te))
        preds['D'] = (np.mean(pvs, 0), np.mean(pts, 0))
        for s in range(a.seeds):
            preds[f'D.s{s + 1}'] = (pvs[s], pts[s])

    # calibrated versions (Platt per house, fitted on val)
    for name in list(preds):
        pv, pt = preds[name]
        cv, ct = np.zeros(len(va)), np.zeros(len(te))
        for h in (110, 116):
            mv, mt = va.house.values == h, te.house.values == h
            f = platt(pv[mv], va.sale_8h.values[mv].astype(int))
            cv[mv], ct[mt] = f(pv[mv]), f(pt[mt])
        preds[name + ' cal'] = (cv, ct)

    yte = te.sale_8h.values.astype(int)
    a_ok = rule_a(te)[1].values
    subsets = {
        '110 all': te.house.values == 110,
        '116 all': te.house.values == 116,
        '116 cheapest': (te.house.values == 116) & te.is_cheapest.fillna(False).values,
        '116 cheapest, 3+ sales (rule A applies)': (te.house.values == 116) & te.is_cheapest.fillna(False).values & a_ok,
        '110 cheapest, 3+ sales': (te.house.values == 110) & te.is_cheapest.fillna(False).values & a_ok,
    }
    res = {}
    for sname, m in subsets.items():
        rows = []
        for name, (_, pt) in preds.items():
            r = metrics(yte[m], pt[m])
            r['model'] = name
            rows.append(r)
        t = pd.DataFrame(rows).set_index('model')
        res[sname] = t.round(4).to_dict(orient='index')
        print(f'\n## {sname}\n')
        print(t.round(4).to_string())
    m = subsets['116 cheapest, 3+ sales (rule A applies)']
    for name in [n for n in ('A', 'A cal', 'B cal', 'C+ids cal', 'D cal') if n in preds]:
        print(f'\n### calibration on 116 cheapest 3+ sales: {name}\n')
        print(deciles(yte[m], preds[name][1][m]).to_string())

    for name, (_, pt) in preds.items():
        te['p_' + name.replace(' ', '_').replace('+', 'p').replace('.', '_')] = pt
    te.to_parquet(os.path.join(a.out, 'preds.parquet'), index=False)
    json.dump(res, open(os.path.join(a.out, 'metrics.json'), 'w'), indent=1)


if __name__ == '__main__':
    sys.exit(main())
