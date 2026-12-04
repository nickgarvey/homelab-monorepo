-- Market per item and house for items the bank alt holds: the floor on the
-- latest snapshot, the units at it, and real buys over the lookback, for
-- `wow-trade status` (valuing items with no known cost) and `wow-trade flags`
-- (each house's chance to sell).
--
-- Set by wow-trade before this file: wowah_root, ids (INTEGER[]), lookback
-- (TIMESTAMPTZ). Commodities and auctions both count; a commodity buy is a
-- listing whose quantity went down between consecutive snapshots, an auction
-- buy one within 20% of the floor that vanished while it had LONG or VERY_LONG
-- left (over 2h: it cannot have expired within the hour) and was not reposted
-- at the same price.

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
  SELECT house, snapshot_time, auction_id, item_id, unit_price, quantity, NULL::VARCHAR AS time_left, 'commodity' AS kind
  FROM read_parquet(files('commodities'), hive_partitioning = true)
  WHERE date >= getvariable('lookback')::DATE AND snapshot_time >= getvariable('lookback')
    AND unit_price > 0 AND list_contains(getvariable('ids'), item_id)
  UNION ALL
  SELECT house, snapshot_time, auction_id, item_id, unit_price, quantity, time_left, 'auction' AS kind
  FROM read_parquet(files('auctions'), hive_partitioning = true, union_by_name = true)
  WHERE date >= getvariable('lookback')::DATE AND snapshot_time >= getvariable('lookback')
    AND unit_price > 0 AND list_contains(getvariable('ids'), item_id);

CREATE TEMP TABLE latest AS
  SELECT c.house, c.item_id, min(c.unit_price) AS floor, sum(c.quantity)::BIGINT AS units
  FROM c JOIN lastsnap l ON l.house = c.house AND l.t = c.snapshot_time
  GROUP BY ALL;
CREATE TEMP TABLE atfloor AS
  SELECT c.house, c.item_id, sum(c.quantity)::BIGINT AS floor_units
  FROM c JOIN lastsnap l ON l.house = c.house AND l.t = c.snapshot_time
  JOIN latest x ON x.house = c.house AND x.item_id = c.item_id AND c.unit_price = x.floor
  GROUP BY ALL;

-- Each snapshot's floor per item: auction buyers take the cheap ones, so a
-- vanished auction far above it was more likely cancelled than bought.
CREATE TEMP TABLE snapfloor AS
  SELECT house, item_id, snapshot_time, min(unit_price) AS lo FROM c GROUP BY ALL;

CREATE TEMP TABLE fills AS
  SELECT a.house, a.item_id, (a.quantity - b.quantity) AS units
  FROM c a JOIN pairs p ON p.house = a.house AND p.t0 = a.snapshot_time AND p.t1 IS NOT NULL
  JOIN c b ON b.house = a.house AND b.snapshot_time = p.t1 AND b.auction_id = a.auction_id
  WHERE a.kind = 'commodity' AND b.quantity < a.quantity
  UNION ALL
  SELECT a.house, a.item_id, a.quantity AS units
  FROM c a JOIN pairs p ON p.house = a.house AND p.t0 = a.snapshot_time AND p.t1 IS NOT NULL
  JOIN snapfloor f ON f.house = a.house AND f.item_id = a.item_id AND f.snapshot_time = a.snapshot_time
  WHERE a.kind = 'auction' AND a.time_left IN ('LONG', 'VERY_LONG')
    AND a.unit_price <= f.lo * 1.2
    AND NOT EXISTS (SELECT 1 FROM c b WHERE b.house = a.house AND b.snapshot_time = p.t1 AND b.auction_id = a.auction_id)
    -- a repost: a new auction of the item at the same price in the next snapshot
    AND NOT EXISTS (SELECT 1 FROM c b WHERE b.house = a.house AND b.snapshot_time = p.t1 AND b.item_id = a.item_id
                    AND b.unit_price = a.unit_price AND b.auction_id <> a.auction_id
                    AND NOT EXISTS (SELECT 1 FROM c o WHERE o.house = a.house AND o.snapshot_time = p.t0 AND o.auction_id = b.auction_id));
CREATE TEMP TABLE buys AS SELECT house, item_id, sum(units)::BIGINT AS buys FROM fills GROUP BY ALL;
CREATE TEMP TABLE covered AS
  SELECT house, coalesce(sum(epoch(t1) - epoch(t0)) / 3600.0, 0) AS hours FROM pairs WHERE t1 IS NOT NULL GROUP BY 1;

CREATE TEMP TABLE it AS
  SELECT item_id, name, sell_price
  FROM read_parquet(getvariable('wowah_root') || '/items/*/*.parquet', hive_partitioning = true)
  WHERE list_contains(getvariable('ids'), item_id)
  QUALIFY row_number() OVER (PARTITION BY item_id ORDER BY last_modified DESC, fetched_at DESC) = 1;

CREATE TEMP TABLE grid AS
  SELECT h.house, unnest(getvariable('ids')) AS item_id FROM lastsnap h;

SELECT g.house, g.item_id, coalesce(i.name, '') AS name, coalesce(i.sell_price, 0) AS vendor_sell,
       coalesce(x.floor, 0) AS floor, coalesce(f.floor_units, 0) AS floor_units, coalesce(x.units, 0) AS units,
       coalesce(b.buys, 0) AS buys, round(coalesce(v.hours, 0), 2) AS hours,
       strftime(l.t, '%Y-%m-%dT%H:%M:%SZ') AS snapshot
FROM grid g
JOIN lastsnap l USING (house)
LEFT JOIN latest x USING (house, item_id)
LEFT JOIN atfloor f USING (house, item_id)
LEFT JOIN buys b USING (house, item_id)
LEFT JOIN covered v USING (house)
LEFT JOIN it i USING (item_id)
ORDER BY g.item_id, g.house;
