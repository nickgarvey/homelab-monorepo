# Per required level and house: new gear listings, the share that sells within 8h (overall and for the cheapest copy of its key), sales and gold traded, and sale prices against vendor, before and after the raids opened on 2026-12-09.
"""Usage: python describe.py WORK.duckdb OUT_DIR

Reads auctions and vf from dataset.py's work.duckdb. Writes OUT_DIR/level_describe.csv
(one row per house, period and required level) and prints the table by level.
"""
import os
import sys

import duckdb
import pandas as pd

RAIDS = '2026-12-09 00:00:00+00'


def main():
    con = duckdb.connect(sys.argv[1], read_only=True)
    con.execute("SET TimeZone = 'UTC'")
    out = sys.argv[2]
    os.makedirs(out, exist_ok=True)
    d = con.sql(f"""
        WITH v AS (SELECT DISTINCT item_id::BIGINT item_id, bonus::BIGINT bonus, coalesce(req, 0)::INT req, quality FROM vf),
        a AS (SELECT a.*, v.req, v.quality,
                     CASE WHEN a.first_seen < TIMESTAMPTZ '{RAIDS}' THEN 'pre' ELSE 'post' END AS period
              FROM auctions a JOIN v USING (item_id, bonus) WHERE a.is_new)
        SELECT house, period, req,
               count(*) AS new_listings,
               count(DISTINCT (item_id, bonus)) AS keys,
               avg(p_sale_8h) AS sell8h,
               sum(p_sale) AS sales,
               sum(p_sale * unit_price) / 1e4 AS gold_sold,
               median(unit_price) FILTER (WHERE sale_strict) / 1e4 AS med_sale_g,
               median(unit_price / nullif(vendor_price, 0)) FILTER (WHERE sale_strict) AS med_sale_x_vendor,
               avg(CASE WHEN quality = 'RARE' OR quality = 'EPIC' THEN 1 ELSE 0 END) AS share_rare_epic
        FROM a GROUP BY ALL ORDER BY house, period, req""").df()
    d.to_csv(os.path.join(out, 'level_describe.csv'), index=False)
    pd.set_option('display.width', 250)
    pd.set_option('display.max_rows', 500)
    both = d.groupby(['house', 'req']).agg(new=('new_listings', 'sum'), sales=('sales', 'sum'),
                                          gold=('gold_sold', 'sum')).reset_index()
    both['sell_rate'] = both.sales / both.new
    piv = d.pivot_table(index='req', columns=['house', 'period'], values=['sell8h', 'med_sale_g'])
    print(both.pivot(index='req', columns='house', values=['new', 'sell_rate', 'gold']).round(3).to_string())
    print(piv.round(3).to_string())


if __name__ == '__main__':
    main()
