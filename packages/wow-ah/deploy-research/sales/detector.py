# Learns P(sale) for a vanished auction from the signals in groundtruth.py's output, on the user's own listings with a known end, scored item-out (no item in both train and test), and compares it with the hand rules.
"""Usage: python detector.py OUT_DIR [--apply]

Reads OUT_DIR/truth.parquet (and with --apply OUT_DIR/all.parquet, to score
every vanished auction of those items: how the market's sale counts change).
"""
import argparse
import os

import numpy as np
import pandas as pd
from sklearn.linear_model import LogisticRegression
from sklearn.metrics import roc_auc_score, brier_score_loss
from sklearn.model_selection import GroupKFold
from sklearn.preprocessing import StandardScaler

TL = {'SHORT': 0, 'MEDIUM': 1, 'LONG': 2, 'VERY_LONG': 3}


def features(d):
    x = pd.DataFrame(index=d.index)
    x['last_tl'] = d.last_tl.map(TL).astype(float)
    x['first_tl'] = d.first_tl.map(TL).astype(float)
    x['tl_drop'] = x.first_tl - x.last_tl
    x['age_h'] = ((d.last_seen - d.first_seen) / pd.Timedelta('1h')).astype(float)
    x['ln_sightings'] = np.log1p(d.sightings.astype(float))
    x['pulled'] = (d.same_price_vanished >= 2).astype(float)
    x['ln_same_price'] = np.log(d.same_price_vanished.astype(float))
    x['relist_key'] = d.relist_key.astype(float)
    x['relist_item'] = d.relist_item.astype(float)
    key_cheaper = (d.n_cheaper_now - d.n_cheaper_other_sfx).astype(float)
    x['cheapest_key'] = (key_cheaper == 0).astype(float)
    x['ln_cheaper_key'] = np.log1p(key_cheaper)
    x['ln_cheaper_other_sfx'] = np.log1p(d.n_cheaper_other_sfx.astype(float))
    x['ln_cheaper_after'] = np.log1p(d.n_cheaper_after.astype(float))
    x['ln_same_key_listed'] = np.log1p(d.n_same_key_listed.astype(float))
    x['house116'] = (d.house == 116).astype(float)
    x['multi'] = (d.quantity > 1).astype(float)
    return x


def models():
    import xgboost as xgb

    def logit(X, y):
        sc = StandardScaler().fit(X)
        m = LogisticRegression(C=0.5, max_iter=3000).fit(sc.transform(X), y)
        return lambda Z: m.predict_proba(sc.transform(Z))[:, 1]

    def gbm(X, y):
        m = xgb.XGBClassifier(n_estimators=200, max_depth=3, learning_rate=0.05, subsample=0.8,
                              colsample_bytree=0.8, min_child_weight=5, reg_lambda=2.0, device='cpu')
        m.fit(X, y)
        return lambda Z: m.predict_proba(Z)[:, 1]
    return {'logistic': logit, 'gbm': gbm}


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('out')
    ap.add_argument('--apply', action='store_true')
    a = ap.parse_args()
    T = pd.read_parquet(os.path.join(a.out, 'truth.parquet'))
    T = T[T.truth.isin(['sold', 'cancelled', 'expired'])].reset_index(drop=True)
    X, y, grp = features(T), (T.truth == 'sold').astype(int).values, T.item_id.values
    print(f'{len(T)} listings with a known end, {y.sum()} sold, {T.item_id.nunique()} items')
    oof = {}
    for name, fit in models().items():
        p = np.zeros(len(T))
        for tr, te in GroupKFold(n_splits=5).split(X, y, grp):
            p[te] = fit(X.iloc[tr], y[tr])(X.iloc[te])
        oof[name] = p
        print(f'{name}: item-out AUC {roc_auc_score(y, p):.3f}, Brier {brier_score_loss(y, p):.3f}')
    long = T.last_tl.isin(['LONG', 'VERY_LONG'])
    cheapest = (T.n_cheaper_now - T.n_cheaper_other_sfx) == 0
    rules = {'strict': long & ~T.relist_item, 'strict+pulled': long & ~T.relist_item & (T.same_price_vanished < 2),
             'auction rule': long & cheapest & (T.n_cheaper_after == 0)}
    rows = []
    for n, r in rules.items():
        r = r.values
        rows.append(dict(detector=n, flagged=int(r.sum()), precision=(r & (y == 1)).sum() / max(r.sum(), 1),
                         recall=(r & (y == 1)).sum() / y.sum()))
    p = oof['gbm']
    for th in (0.3, 0.5, 0.7):
        r = p >= th
        rows.append(dict(detector=f'gbm p>={th}', flagged=int(r.sum()), precision=(r & (y == 1)).sum() / max(r.sum(), 1),
                         recall=(r & (y == 1)).sum() / y.sum()))
    rows.append(dict(detector='gbm expected count', flagged=round(p.sum(), 1), precision=np.nan,
                     recall=p.sum() / y.sum()))
    print(pd.DataFrame(rows).round(3).to_string(index=False))
    full = models()['gbm'](X, y)
    import xgboost  # noqa: F401
    imp = pd.Series(models()['logistic'](X, y)(X), index=T.index)  # noqa: F841
    if a.apply:
        A = pd.read_parquet(os.path.join(a.out, 'all.parquet'))
        A = A[A.last_seen < A.last_snap]
        pa = full(features(A))
        A['p_sale'] = pa
        A['strict'] = A.last_tl.isin(['LONG', 'VERY_LONG']) & ~A.relist_item & (A.same_price_vanished < 2)
        theirs = A[~A.ours]
        print(f'\nother sellers: {len(theirs)} vanished auctions of these items; strict+pulled counts '
              f'{int(theirs.strict.sum())} sales, the detector expects {theirs.p_sale.sum():.0f}')
        print(theirs.groupby('last_tl').agg(n=('p_sale', 'size'), strict=('strict', 'sum'), expected=('p_sale', 'sum')).round(0))
    T['p_gbm'] = oof['gbm']
    T.to_parquet(os.path.join(a.out, 'truth_scored.parquet'), index=False)


if __name__ == '__main__':
    main()
