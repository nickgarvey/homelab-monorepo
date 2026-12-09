-- Recipe carry screen: recipes, pets and bags that sell steadily on the
-- destination (116) and are on the source (110) now (the doc's "Recipes, pets
-- and bags"). The Go side applies the buy, net and deposit rules.
--
-- Set by wow-trade before this file: wowah_root, wowgd_root, src, dst, since
-- (TIMESTAMPTZ: start of the sales window), repost_h (hours around a sale in
-- which a cheaper copy or one seller's other copies make it a cancel), ending
-- (copper), min_sales, prior_since (TIMESTAMPTZ: start of the source's daily
-- floors), settle_h (hours before the source's latest snapshot left out of
-- its earlier daily floor). One row per item with at least min_sales sales
-- (the lowest kind's minimum; wow-trade applies each kind's own).
--
-- A sale is counted the doc's way ("How sales were counted", auctions): a
-- listing that vanished with LONG or VERY_LONG left, was the cheapest copy of
-- the item at its last sighting, and no cheaper copy of the item appeared in
-- the repost_h hours after.

SET TimeZone = 'UTC';

SET VARIABLE gdv = (SELECT version FROM read_json(getvariable('wowgd_root') || '/current.json'));
CREATE TEMP MACRO gd(t) AS TABLE
  SELECT * FROM read_parquet(getvariable('wowgd_root') || '/tables/' || t || '/*/*.parquet', hive_partitioning = true)
  WHERE version::TIMESTAMP = getvariable('gdv')::TIMESTAMP;

-- The kinds this method trades, from forever-db's item class (and name, for
-- Craftsman's Writs: class 0, subclass 8).
CREATE TEMP TABLE kinds AS
  SELECT item_id, name,
         CASE WHEN class = 9 THEN 'recipe' WHEN class = 1 THEN 'bag'
              WHEN class = 0 THEN 'writ' ELSE 'pet' END AS kind
  FROM gd('item')
  WHERE class = 9 OR class = 1 OR (class = 15 AND subclass = 2)
     OR (class = 0 AND subclass = 8 AND name LIKE 'Craftsman''s Writ%');

CREATE TEMP TABLE d AS
  SELECT snapshot_time, auction_id, item_id, unit_price, time_left
  FROM read_parquet(getvariable('wowah_root') || '/listings/house=' || getvariable('dst') || '/*/auctions-*.parquet',
                    hive_partitioning = true)
  WHERE date >= getvariable('since')::DATE AND snapshot_time >= getvariable('since') AND unit_price > 0
    AND item_id IN (SELECT item_id FROM kinds);

CREATE TEMP TABLE snaps AS
  SELECT snapshot_time AS t, lead(snapshot_time) OVER (ORDER BY snapshot_time) AS nxt
  FROM (SELECT DISTINCT snapshot_time FROM d);
SET VARIABLE dst_last = (SELECT max(t) FROM snaps);

CREATE TEMP TABLE life AS
  SELECT auction_id, any_value(item_id) AS item_id, min(snapshot_time) AS first_seen, max(snapshot_time) AS last_seen,
         arg_max(time_left, snapshot_time) AS last_tl, arg_max(unit_price, snapshot_time) AS price
  FROM d GROUP BY 1;

CREATE TEMP TABLE floors AS
  SELECT item_id, snapshot_time AS t, min(unit_price) AS lo FROM d GROUP BY ALL;

CREATE TEMP TABLE sales AS
  SELECT l.item_id, l.auction_id, l.price, s.nxt AS sold_at,
         -- another copy at a very different price (outside ±15%) but the same
         -- price ending (within `ending` copper; x.99.xx and round endings are
         -- too common to count) seen within repost_h hours either side: one
         -- seller posting the item at several prices, whose vanishes are
         -- cancels. A restock at the same price is not this.
         l.price % 10000 > 100 AND l.price % 10000 < 9900 AND EXISTS (
           SELECT 1 FROM life r
           WHERE r.item_id = l.item_id AND r.auction_id <> l.auction_id
             AND (r.price < l.price * 0.85 OR r.price > l.price * 1.15)
             AND abs(r.price % 10000 - l.price % 10000) <= getvariable('ending')
             AND r.last_seen >= l.last_seen - to_hours(getvariable('repost_h'))
             AND r.first_seen <= l.last_seen + to_hours(getvariable('repost_h'))) AS repost_like
  FROM life l
  JOIN snaps s ON s.t = l.last_seen
  JOIN floors f ON f.item_id = l.item_id AND f.t = l.last_seen
  WHERE l.last_seen < getvariable('dst_last') AND l.last_tl IN ('LONG', 'VERY_LONG') AND l.price <= f.lo
    AND NOT EXISTS (
      SELECT 1 FROM life n
      WHERE n.item_id = l.item_id AND n.first_seen > l.last_seen
        AND n.first_seen <= l.last_seen + to_hours(getvariable('repost_h')) AND n.price < l.price);

-- At most one sale per item per hour: copies at one price vanishing together
-- are more often one seller's cancel than several buyers.
CREATE TEMP TABLE per AS
  WITH h AS (SELECT item_id, sold_at, min(price) AS price, bool_and(repost_like) AS repost_like, count(*) AS copies
             FROM sales GROUP BY 1, 2)
  SELECT item_id, count(*) AS sales, sum(copies)::BIGINT AS copies, count(DISTINCT sold_at::DATE) AS days,
         -- prices from the sales that are not repost-like
         median(price) FILTER (NOT repost_like)::BIGINT AS sale_med,
         min(price) FILTER (NOT repost_like) AS sale_min, max(price) FILTER (NOT repost_like) AS sale_max,
         count(*) FILTER (repost_like) AS repost_like,
         list(price ORDER BY sold_at) AS prices
  FROM h GROUP BY 1
  HAVING count(*) >= getvariable('min_sales');

-- The destination now: copies listed and the cheapest.
CREATE TEMP TABLE dnow AS
  SELECT item_id, count(*) AS n_now, min(unit_price) AS dst_min, list(unit_price ORDER BY unit_price) AS dst_prices
  FROM d WHERE snapshot_time = getvariable('dst_last') AND item_id IN (SELECT item_id FROM per) GROUP BY 1;

-- The source now: its latest snapshot's copies, cheapest first.
CREATE TEMP TABLE s AS
  SELECT snapshot_time, item_id, unit_price
  FROM read_parquet(getvariable('wowah_root') || '/listings/house=' || getvariable('src') || '/*/auctions-*.parquet',
                    hive_partitioning = true)
  WHERE date >= (getvariable('dst_last') - INTERVAL 1 DAY)::DATE AND unit_price > 0
    AND item_id IN (SELECT item_id FROM per);
SET VARIABLE src_last = (SELECT max(snapshot_time) FROM s);
CREATE TEMP TABLE snow AS
  SELECT item_id, list(unit_price ORDER BY unit_price) AS src_prices
  FROM s WHERE snapshot_time = getvariable('src_last') GROUP BY 1;

-- The source's earlier daily floor: each day's median of its hourly floors,
-- and their median over the days before the last settle_h hours (carry's jump
-- rule; a cheapest copy over JumpRatio times it was bought into a reset).
CREATE TEMP TABLE sh AS
  SELECT snapshot_time, item_id, min(unit_price) AS lo
  FROM read_parquet(getvariable('wowah_root') || '/listings/house=' || getvariable('src') || '/*/auctions-*.parquet',
                    hive_partitioning = true)
  WHERE date >= getvariable('prior_since')::DATE AND snapshot_time >= getvariable('prior_since') AND unit_price > 0
    AND item_id IN (SELECT item_id FROM per)
  GROUP BY ALL;
CREATE TEMP TABLE sprior AS
  SELECT item_id, median(day_floor)::BIGINT AS src_prior_floor, count(*) AS src_prior_days
  FROM (SELECT item_id, snapshot_time::DATE AS day, median(lo) AS day_floor FROM sh GROUP BY ALL)
  WHERE day < (getvariable('src_last') - to_hours(getvariable('settle_h')))::DATE
  GROUP BY 1;

CREATE TEMP TABLE it AS
  SELECT item_id, name, sell_price
  FROM read_parquet(getvariable('wowah_root') || '/items/*/*.parquet', hive_partitioning = true)
  WHERE item_id IN (SELECT item_id FROM per)
  QUALIFY row_number() OVER (PARTITION BY item_id ORDER BY last_modified DESC, fetched_at DESC) = 1;

CREATE TEMP TABLE vend AS
  SELECT v.item_id, list({'npc': n.name, 'subname': coalesce(n.subname, ''), 'spawns': coalesce(sp.spawns, [])}) AS vendors
  FROM gd('vend') v
  LEFT JOIN gd('npc') n USING (npc_id)
  LEFT JOIN (SELECT id AS npc_id, list({'map': map, 'x': x, 'y': y}) AS spawns FROM gd('spz') WHERE kind = 'c' GROUP BY 1) sp
    USING (npc_id)
  WHERE v.item_id IN (SELECT item_id FROM per)
  GROUP BY 1;

SELECT p.item_id, coalesce(i.name, k.name) AS name, k.kind, i.sell_price AS vendor_sell,
       p.sales, p.copies, p.days, p.sale_med, p.sale_min, p.sale_max, p.repost_like, p.prices,
       coalesce(dn.n_now, 0) AS n_now, dn.dst_min, coalesce(dn.dst_prices, []) AS dst_prices,
       coalesce(sn.src_prices, []) AS src_prices,
       coalesce(sp.src_prior_floor, 0) AS src_prior_floor, coalesce(sp.src_prior_days, 0) AS src_prior_days,
       coalesce(v.vendors, []) AS vendors,
       strftime(getvariable('src_last'), '%Y-%m-%dT%H:%M:%SZ') AS src_snapshot,
       strftime(getvariable('dst_last'), '%Y-%m-%dT%H:%M:%SZ') AS dst_snapshot,
       strftime((SELECT min(t) FROM snaps), '%Y-%m-%dT%H:%M:%SZ') AS dst_first
FROM per p
JOIN kinds k USING (item_id)
LEFT JOIN it i USING (item_id)
LEFT JOIN dnow dn USING (item_id)
LEFT JOIN snow sn USING (item_id)
LEFT JOIN sprior sp USING (item_id)
LEFT JOIN vend v USING (item_id)
ORDER BY p.item_id;
