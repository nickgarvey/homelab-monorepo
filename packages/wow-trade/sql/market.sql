-- Market per item key and house for items the bank alt holds: the floor on
-- the latest snapshot and its listings, and sales over the lookback, for
-- `wow-trade status` (valuing items with no known cost) and `wow-trade flags`
-- (each house's chance to sell).
--
-- Set by wow-trade before this file: wowah_root, ids (INTEGER[]), keys
-- (item keys joined by '|': "<id>", or "<id>:<bonus ids>" for suffixed
-- gear), lookback (TIMESTAMPTZ), and optionally settle_h (hours; 24).
--
-- Sales are counted as docs/wow-forever-auction-house.md, "How sales were
-- counted", says. Commodities, per item: a listing whose quantity went down
-- between consecutive snapshots. Auctions, per key (item and suffix): a
-- listing that vanished at LONG or VERY_LONG, was the cheapest copy of the
-- key, and no cheaper copy appeared within 6h (with at least 2h of later
-- snapshots to tell), not reposted at the same price the next hour, and at
-- most one per key per hour. sale_prices lists them, so a chance to sell
-- counts only the sales at or above the price asked.

SET TimeZone = 'UTC';

CREATE TEMP MACRO files(kind) AS [
  getvariable('wowah_root') || '/listings/house=110/*/' || kind || '-*.parquet',
  getvariable('wowah_root') || '/listings/house=116/*/' || kind || '-*.parquet'];

CREATE TEMP TABLE snaps AS
  SELECT DISTINCT house, snapshot_time
  FROM read_parquet(files('commodities'), hive_partitioning = true)
  WHERE date >= getvariable('lookback')::DATE AND snapshot_time >= getvariable('lookback');
CREATE TEMP TABLE lastsnap AS SELECT house, max(snapshot_time) AS t FROM snaps GROUP BY 1;
CREATE TEMP TABLE pairs AS
  SELECT house, snapshot_time AS t0,
         lead(snapshot_time) OVER (PARTITION BY house ORDER BY snapshot_time) AS t1
  FROM snaps;

CREATE TEMP TABLE c AS
  SELECT house, snapshot_time, auction_id, item_id, item_id::VARCHAR AS key, unit_price, quantity,
         NULL::VARCHAR AS time_left, 'commodity' AS kind
  FROM read_parquet(files('commodities'), hive_partitioning = true)
  WHERE date >= getvariable('lookback')::DATE AND snapshot_time >= getvariable('lookback')
    AND unit_price > 0 AND list_contains(getvariable('ids'), item_id)
  UNION ALL
  SELECT house, snapshot_time, auction_id, item_id,
         CASE WHEN len(coalesce(bonus_lists, [])) = 0 THEN item_id::VARCHAR
              ELSE item_id::VARCHAR || ':' || array_to_string(bonus_lists, ',') END AS key,
         unit_price, quantity, time_left, 'auction' AS kind
  FROM read_parquet(files('auctions'), hive_partitioning = true, union_by_name = true)
  WHERE date >= getvariable('lookback')::DATE AND snapshot_time >= getvariable('lookback')
    AND unit_price > 0 AND list_contains(getvariable('ids'), item_id);

-- The latest listings of each key, cheapest first.
CREATE TEMP TABLE latest AS
  SELECT c.house, c.key, min(c.unit_price) AS floor, sum(c.quantity)::BIGINT AS units,
         list({'price': c.unit_price, 'qty': c.quantity::BIGINT} ORDER BY c.unit_price) AS ladder
  FROM c JOIN lastsnap l ON l.house = c.house AND l.t = c.snapshot_time
  GROUP BY ALL;

CREATE TEMP TABLE keyfloor AS
  SELECT house, key, snapshot_time, min(unit_price) AS lo FROM c WHERE kind = 'auction' GROUP BY ALL;

CREATE TEMP TABLE sales0 AS
  SELECT a.house, a.key, a.kind, a.snapshot_time AS t0, (a.quantity - b.quantity) AS units, a.unit_price AS price
  FROM c a JOIN pairs p ON p.house = a.house AND p.t0 = a.snapshot_time AND p.t1 IS NOT NULL
  JOIN c b ON b.house = a.house AND b.snapshot_time = p.t1 AND b.auction_id = a.auction_id
  WHERE a.kind = 'commodity' AND b.quantity < a.quantity
  UNION ALL
  SELECT a.house, a.key, a.kind, a.snapshot_time, a.quantity AS units, a.unit_price AS price
  FROM c a JOIN pairs p ON p.house = a.house AND p.t0 = a.snapshot_time AND p.t1 IS NOT NULL
  JOIN keyfloor f ON f.house = a.house AND f.key = a.key AND f.snapshot_time = a.snapshot_time
  WHERE a.kind = 'auction' AND a.time_left IN ('LONG', 'VERY_LONG') AND a.unit_price = f.lo
    AND NOT EXISTS (SELECT 1 FROM c b WHERE b.house = a.house AND b.snapshot_time = p.t1 AND b.auction_id = a.auction_id)
    AND EXISTS (SELECT 1 FROM snaps s WHERE s.house = a.house AND s.snapshot_time >= a.snapshot_time + INTERVAL 2 HOUR)
    AND NOT EXISTS (SELECT 1 FROM c b WHERE b.house = a.house AND b.key = a.key AND b.unit_price < a.unit_price
                    AND b.snapshot_time > a.snapshot_time AND b.snapshot_time <= a.snapshot_time + INTERVAL 6 HOUR)
    AND NOT EXISTS (SELECT 1 FROM c b WHERE b.house = a.house AND b.snapshot_time = p.t1 AND b.key = a.key
                    AND b.unit_price = a.unit_price AND b.auction_id <> a.auction_id
                    AND NOT EXISTS (SELECT 1 FROM c o WHERE o.house = a.house AND o.snapshot_time = p.t0 AND o.auction_id = b.auction_id));
-- An auction key sells at most once an hour: copies of one item vanishing
-- together are more likely one seller's cancel than several buyers.
CREATE TEMP TABLE sales AS
  SELECT * FROM sales0 WHERE kind = 'commodity'
  UNION ALL
  SELECT * FROM sales0 WHERE kind = 'auction'
  QUALIFY row_number() OVER (PARTITION BY house, key, t0 ORDER BY price) = 1;
CREATE TEMP TABLE sold AS
  SELECT house, key, sum(units)::BIGINT AS buys, count(*) AS sales, median(price)::BIGINT AS sale_median,
         list(price ORDER BY price) FILTER (kind = 'auction') AS sale_prices
  FROM sales GROUP BY house, key;
-- Recent auction sales per key: those of the last 48h before the house's
-- latest snapshot, and at least the latest 3. What sells now: a 7-day
-- median lags a market that moves (Plans: Thorium Bracers on 110 sold at
-- 50-63s on 2026-11-29 and 1g 50s-2g on 12-04; the 7-day median was 99s).
CREATE TEMP TABLE recent AS
  SELECT s.house, s.key, list(s.price ORDER BY s.price) AS recent_prices
  FROM (SELECT s.*, row_number() OVER (PARTITION BY s.house, s.key ORDER BY s.t0 DESC) AS rn
        FROM sales s WHERE s.kind = 'auction') s
  JOIN lastsnap l USING (house)
  WHERE s.t0 >= l.t - INTERVAL 48 HOUR OR s.rn <= 3
  GROUP BY 1, 2;
-- A commodity's earlier daily floor per house: the median of the daily
-- floors (each the median of the day's hourly floors) on the days before the
-- settle window (settle_h, 24h unless set), as carry's jump rule prices it. A
-- floor far above it is a reset (docs: "Markets get reset").
CREATE TEMP TABLE dayfloor AS
  SELECT h.house, h.key, h.snapshot_time::DATE AS d, median(h.lo)::BIGINT AS floor
  FROM (SELECT house, key, snapshot_time, min(unit_price) AS lo FROM c WHERE kind = 'commodity' GROUP BY ALL) h
  JOIN lastsnap l USING (house)
  WHERE h.snapshot_time::DATE < (l.t - to_hours(coalesce(getvariable('settle_h'), 24)))::DATE
  GROUP BY ALL;
CREATE TEMP TABLE prior AS
  SELECT house, key, median(floor)::BIGINT AS prior_floor, count(*) AS prior_days FROM dayfloor GROUP BY 1, 2;
CREATE TEMP TABLE covered AS
  SELECT house, coalesce(sum(epoch(t1) - epoch(t0)) / 3600.0, 0) AS hours FROM pairs WHERE t1 IS NOT NULL GROUP BY 1;
CREATE TEMP TABLE kinds AS SELECT DISTINCT key, kind FROM c;

CREATE TEMP TABLE it AS
  SELECT item_id, name, sell_price, item_class
  FROM read_parquet(getvariable('wowah_root') || '/items/*/*.parquet', hive_partitioning = true)
  WHERE list_contains(getvariable('ids'), item_id)
  QUALIFY row_number() OVER (PARTITION BY item_id ORDER BY last_modified DESC, fetched_at DESC) = 1;

CREATE TEMP TABLE grid AS
  SELECT h.house, k AS key, split_part(k, ':', 1)::INTEGER AS item_id
  FROM lastsnap h, unnest(string_split(getvariable('keys'), '|')) t(k)
  WHERE k <> '';

SELECT g.house, g.item_id, g.key, coalesce(any_value(kd.kind), '') AS kind,
       coalesce(any_value(i.name), '') AS name, coalesce(any_value(i.sell_price), 0) AS vendor_sell,
       coalesce(any_value(i.item_class), '') AS item_class,
       coalesce(any_value(x.floor), 0) AS floor, coalesce(any_value(x.units), 0) AS units,
       coalesce(any_value(x.ladder), []) AS ladder,
       coalesce(any_value(s.buys), 0) AS buys, coalesce(any_value(s.sales), 0) AS sales,
       coalesce(any_value(s.sale_median), 0) AS sale_median,
       coalesce(any_value(s.sale_prices), []) AS sale_prices,
       coalesce(any_value(rc.recent_prices), []) AS recent_prices,
       coalesce(any_value(pr.prior_floor), 0) AS prior_floor, coalesce(any_value(pr.prior_days), 0) AS prior_days,
       round(coalesce(any_value(v.hours), 0), 2) AS hours,
       strftime(any_value(l.t), '%Y-%m-%dT%H:%M:%SZ') AS snapshot
FROM grid g
JOIN lastsnap l USING (house)
LEFT JOIN latest x USING (house, key)
LEFT JOIN sold s USING (house, key)
LEFT JOIN recent rc USING (house, key)
LEFT JOIN prior pr USING (house, key)
LEFT JOIN covered v USING (house)
LEFT JOIN kinds kd USING (key)
LEFT JOIN it i ON i.item_id = g.item_id
GROUP BY g.house, g.item_id, g.key
ORDER BY g.key, g.house;
