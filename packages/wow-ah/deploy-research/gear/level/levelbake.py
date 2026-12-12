# peerbake.py's walk-forward trading replay with the deep sell model trained twice, as today and with an embedding of the exact required level (levelbench.py's 'lvl' variant), so levelreport.py can compare their picks and break profit down by level.
"""Usage: python levelbake.py WORK.duckdb LISTINGS.parquet SUFFIX_NAMES.parquet OUT_DIR [--start TS] [--horizons 24,48]

Models: xgb, dnn (today's), dnn_lvl. Writes OUT_DIR/cands_<H>.parquet as peerbake.py does.
"""
import os
import sys

import numpy as np

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(HERE, '..'))
sys.path.insert(0, HERE)
import levelbench as lb  # noqa: E402
import peerbake as pb  # noqa: E402
import sim  # noqa: E402


def with_level(d):
    d = d.copy()
    d['lvl_lvl'] = lb.level_of(d)
    return d


def train_all(L, t):
    L = with_level(L) if 'lvl_lvl' not in L else L
    lb.use_variant('base')
    base = pb.train_dnn(L, t)
    lb.use_variant('lvl')
    f = pb.train_dnn(L, t)
    lb.use_variant('base')

    def lvl(d):
        lb.use_variant('lvl')
        try:
            return f(with_level(d))
        finally:
            lb.use_variant('base')
    return dict(xgb=sim.train_model(L, t), dnn=base, dnn_lvl=lvl)


if __name__ == '__main__':
    pb.train_all = train_all
    pb.main()
