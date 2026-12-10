# The deep sell model behind wow-trade's gear p (gear_model.py --sell-model dnn): xgbsell.SellModel's training, calibration and recalibration on replayed candidates, with dnn.py's network (the mean of SEEDS) on the listing features plus the peer price features in place of XGBoost.
"""Chosen on 2026-12-06 (gear-model README, "Sale labels" and "Peer price"):
on held-out listings its AUC was 0.884 on 110 and 0.843 on 116 against
XGBoost's 0.876 and 0.827, and in the 8h replay it was the best or tied sell
model at every list-price limit. The peer features of a listing are those of
peers.fair_asof at the 4h tick at least 10h before it (its sales known by
then); of a candidate, those as of its decision time.
"""
import os

import numpy as np
import pandas as pd

import bakeoff as bo
import dnn
import peers
import xgbsell

SEEDS = 3
COLS = bo.ALL_NUM + peers.PEER_NUM


class DnnSellModel(xgbsell.SellModel):
    NAME = 'dnn'

    def prep_listings(self, df):
        con = self.con
        peers.prepare(con, os.path.join(self.a.gear_dir, 'suffix_names.parquet'))
        first, last = con.sql("SELECT min(snapshot_time), max(snapshot_time) FROM snaps").fetchone()
        first, last = pd.Timestamp(first).tz_convert('UTC'), pd.Timestamp(last).tz_convert('UTC')
        ticks = pd.date_range((first + pd.Timedelta('1D')).ceil('4h'), last, freq='4h')
        df = peers.add_peer(peers.attach_asof(df, peers.fair_ticks(con, ticks)))
        self.gm.log(f'  dnn: peer prices at {len(ticks)} ticks, {df.fair.notna().mean():.1%} of listings priced')
        return peers.add_attrs(con, df)

    def prep_at(self, d):
        out = []
        d = d.reset_index(drop=True).assign(_row=lambda x: np.arange(len(x)))
        for t, g in d.groupby('t', sort=False):
            f = peers.fair_asof(self.con, pd.Timestamp(t))[
                ['house', 'item_id', 'bonus', 'fair', 'gm', 'n_key', 'n_dropped', 'peer_level', 'g_rate72', 'g_new72']]
            for k in ('house', 'item_id', 'bonus'):
                f[k] = f[k].astype('int64')
                g[k] = g[k].astype('int64')
            g = g.drop(columns=[c for c in f.columns if c not in ('house', 'item_id', 'bonus') and c in g])
            out.append(g.merge(f, on=['house', 'item_id', 'bonus'], how='left'))
        d = pd.concat(out).sort_values('_row').drop(columns='_row').reset_index(drop=True)
        return peers.add_attrs(self.con, peers.add_peer(d))

    def fit(self, tr, va):
        warm = getattr(self.a, 'warm', None)  # ckpt.Warm from gear_model.py; research tools train fresh
        shared = {}  # the encoded rows, made once for the seeds
        fs = [dnn.fit_dnn(tr, va, COLS, seed=s, warm=warm, name=f'dnn-seed{s}', shared=shared)
              for s in range(1, SEEDS + 1)]
        del shared
        return lambda d: np.mean([f(d) for f in fs], axis=0)
