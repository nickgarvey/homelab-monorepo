# Exports one Parquet row per new gear listing on 110/116 with gear_model.py's sell-model features, leak-free item history as of the listing, and the 8h strict-sale label, for the sell-model bake-off (bakeoff.py).
"""Usage: python dataset.py --gear-dir G --out OUT [gear_model.py's other flags]

Writes OUT/listings.parquet. History features only count 8h sales of listings first
seen at least 10h before this one, so the outcome (vanish, relist check) was known.
"""
import os
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.dirname(HERE))

import duckdb  # noqa: E402
import gear_model as gm  # noqa: E402

sys.path.insert(0, HERE)
import xgbsell  # noqa: E402


def main():
    a = gm.parse_args()
    os.makedirs(a.out, exist_ok=True)
    con = duckdb.connect(os.path.join(a.out, 'work.duckdb'))
    con.execute("SET TimeZone = 'UTC'")
    con.execute(f"SET VARIABLE wowah_root = '{a.wowah_root}'")
    con.execute(f"SET VARIABLE wowgd_root = '{a.wowgd_root}'")
    con.execute(f"SET VARIABLE since = TIMESTAMPTZ '{a.since}'")
    gm.log('item data:', gm.load_item_data(a, con))
    gm.log('auctions.sql')
    con.execute(open(os.path.join(os.path.dirname(HERE), 'auctions.sql')).read())

    W, specs, K = gm.load_weights(a)
    items, variants, suffix_info = gm.load_items(a, con, K)
    P = gm.population(specs)
    gm.log(f'{len(items)} items, {len(variants)} listed variants; suffix source: {suffix_info}')
    U = gm.score_all(a, W, specs, K, items, variants)
    vfeat = gm.variant_features(U, P, specs, variants)
    variants = variants.merge(vfeat, on='vid', how='left')
    for c in vfeat.columns:
        if c not in ('vid', 'top_spec'):
            variants[c] = variants[c].fillna(0)
    gm.d_top(a, con, U, P, specs, variants)

    gm.log('listing frame and history')
    lf = xgbsell.listings_with_history(gm, a, con, variants)
    keep = [c for c in lf.columns if lf[c].dtype != object or c in ('slot', 'quality', 'top_spec')]
    out = os.path.join(a.out, 'listings.parquet')
    lf[keep].to_parquet(out, index=False)
    gm.log(f'wrote {out}: {len(lf)} rows, {len(keep)} columns')


if __name__ == '__main__':
    main()
