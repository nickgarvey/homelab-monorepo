-- Carry screen: per commodity, what wow-trade carry needs to judge buying on
-- the source house and selling on the destination (the doc's "Arbitrage
-- method", steps 2-5). The Go side does the rules, sizing and tiers.
--
-- Set by wow-trade before this file: wowah_root, wowgd_root, src, dst, cut,
-- min_net (copper), lookback (TIMESTAMPTZ), settle_h, hours (UTC hours of the
-- listing window). Rows come back as JSON, one per candidate.

SET TimeZone = 'UTC';

CREATE TEMP TABLE c AS
  SELECT house, snapshot_time, auction_id, item_id, unit_price, quantity
  FROM read_parquet([
      getvariable('wowah_root') || '/listings/house=' || getvariable('src') || '/*/commodities-*.parquet',
      getvariable('wowah_root') || '/listings/house=' || getvariable('dst') || '/*/commodities-*.parquet'],
    hive_partitioning = true)
  WHERE date >= getvariable('lookback')::DATE AND snapshot_time >= getvariable('lookback') AND unit_price > 0;

-- Hourly floor per house and item.
CREATE TEMP TABLE fl AS
  SELECT house, item_id, snapshot_time, min(unit_price) AS lo FROM c GROUP BY ALL;
CREATE TEMP TABLE lastsnap AS SELECT house, max(snapshot_time) AS t FROM c GROUP BY 1;

-- Destination floors since the market settled.
CREATE TEMP TABLE settled AS
  SELECT f.item_id, min(f.lo) AS settled_min, max(f.lo) AS settled_max,
         arg_max(f.lo, f.snapshot_time) AS now_floor, count(*) AS settled_hours
  FROM fl f JOIN lastsnap l ON l.house = f.house
  WHERE f.house = getvariable('dst') AND f.snapshot_time > l.t - to_hours(getvariable('settle_h'))
  GROUP BY 1;

-- Cheapest unit on the source now; a candidate pays at that price.
CREATE TEMP TABLE srcnow AS
  SELECT f.item_id, f.lo FROM fl f JOIN lastsnap l ON l.house = f.house AND l.t = f.snapshot_time
  WHERE f.house = getvariable('src');
CREATE TEMP TABLE cand AS
  SELECT s.* FROM settled s JOIN srcnow n USING (item_id)
  WHERE s.settled_min * (1 - getvariable('cut')) - n.lo >= getvariable('min_net');

-- Real buys on the destination: a listing whose quantity went down between
-- two consecutive snapshots.
CREATE TEMP TABLE pairs AS
  SELECT snapshot_time AS t0, lead(snapshot_time) OVER (ORDER BY snapshot_time) AS t1
  FROM (SELECT DISTINCT snapshot_time FROM c WHERE house = getvariable('dst'));
CREATE TEMP TABLE fills AS
  SELECT a.item_id, a.snapshot_time AS t0, a.quantity - b.quantity AS units
  FROM c a JOIN pairs p ON p.t0 = a.snapshot_time AND p.t1 IS NOT NULL
  JOIN c b ON b.house = a.house AND b.snapshot_time = p.t1 AND b.auction_id = a.auction_id
  WHERE a.house = getvariable('dst') AND b.quantity < a.quantity
    AND a.item_id IN (SELECT item_id FROM cand);
CREATE TEMP TABLE buys AS
  SELECT item_id, sum(units)::BIGINT AS buys, count(*) AS fills, count(DISTINCT t0) AS fill_hours,
         coalesce(sum(units) FILTER (list_contains(getvariable('hours'), hour(t0))), 0)::BIGINT AS window_buys,
         count(*) FILTER (list_contains(getvariable('hours'), hour(t0))) AS window_fills
  FROM fills GROUP BY 1;
CREATE TEMP TABLE npairs AS
  SELECT count(*) FILTER (t1 IS NOT NULL) AS pairs,
         count(*) FILTER (t1 IS NOT NULL AND list_contains(getvariable('hours'), hour(t0))) AS window_pairs
  FROM pairs;

-- Daily floor on the destination: the median of the day's hourly floors.
CREATE TEMP TABLE daily AS
  SELECT item_id, list({'day': strftime(d, '%Y-%m-%d'), 'floor': floor} ORDER BY d) AS days
  FROM (SELECT item_id, snapshot_time::DATE AS d, median(lo)::BIGINT AS floor FROM fl
        WHERE house = getvariable('dst') AND item_id IN (SELECT item_id FROM cand) GROUP BY ALL)
  GROUP BY 1;

-- The latest listings per price on both houses: the source's to walk for the
-- buy, the destination's to count what sits below the list price.
CREATE TEMP TABLE ladders AS
  SELECT c.house, c.item_id, list({'price': c.unit_price, 'qty': c.q} ORDER BY c.unit_price) AS ladder
  FROM (SELECT c.house, c.item_id, c.unit_price, sum(c.quantity)::BIGINT AS q
        FROM c JOIN lastsnap l ON l.house = c.house AND l.t = c.snapshot_time
        WHERE c.item_id IN (SELECT item_id FROM cand) GROUP BY ALL) c
  GROUP BY ALL;

-- Item details: name and vendor sell price (what deposits are a share of).
CREATE TEMP TABLE it AS
  SELECT item_id, name, sell_price, item_class, item_subclass
  FROM read_parquet(getvariable('wowah_root') || '/items/*/*.parquet', hive_partitioning = true)
  WHERE item_id IN (SELECT item_id FROM cand)
  QUALIFY row_number() OVER (PARTITION BY item_id ORDER BY last_modified DESC, fetched_at DESC) = 1;

-- Vendors from forever-db's current release, with every spawn.
SET VARIABLE gdv = (SELECT version FROM read_json(getvariable('wowgd_root') || '/current.json'));
CREATE TEMP MACRO gd(t) AS TABLE
  SELECT * FROM read_parquet(getvariable('wowgd_root') || '/tables/' || t || '/*/*.parquet', hive_partitioning = true)
  WHERE version::TIMESTAMP = getvariable('gdv')::TIMESTAMP;
CREATE TEMP TABLE vend AS
  SELECT v.item_id, list({'npc': n.name, 'subname': coalesce(n.subname, ''), 'spawns': coalesce(sp.spawns, [])}) AS vendors
  FROM gd('vend') v
  LEFT JOIN gd('npc') n USING (npc_id)
  LEFT JOIN (SELECT id AS npc_id, list({'map': map, 'x': x, 'y': y}) AS spawns FROM gd('spz') WHERE kind = 'c' GROUP BY 1) sp
    USING (npc_id)
  WHERE v.item_id IN (SELECT item_id FROM cand)
  GROUP BY 1;

SELECT x.item_id, coalesce(i.name, '') AS name, coalesce(i.sell_price, 0) AS vendor_sell,
       coalesce(i.item_class, '') AS item_class, coalesce(i.item_subclass, '') AS item_subclass,
       x.settled_min, x.settled_max, x.now_floor, x.settled_hours,
       coalesce(b.buys, 0) AS buys, coalesce(b.fills, 0) AS fills, coalesce(b.fill_hours, 0) AS fill_hours,
       coalesce(b.window_buys, 0) AS window_buys, coalesce(b.window_fills, 0) AS window_fills,
       n.pairs, n.window_pairs,
       coalesce(d.days, []) AS days,
       coalesce(ls.ladder, []) AS src_ladder,
       coalesce(ld.ladder, []) AS dst_ladder,
       coalesce(v.vendors, []) AS vendors,
       strftime((SELECT t FROM lastsnap WHERE house = getvariable('src')), '%Y-%m-%dT%H:%M:%SZ') AS src_snapshot,
       strftime((SELECT t FROM lastsnap WHERE house = getvariable('dst')), '%Y-%m-%dT%H:%M:%SZ') AS dst_snapshot,
       strftime((SELECT min(snapshot_time) FROM c WHERE house = getvariable('dst')), '%Y-%m-%dT%H:%M:%SZ') AS dst_first
FROM cand x
CROSS JOIN npairs n
LEFT JOIN buys b USING (item_id)
LEFT JOIN daily d USING (item_id)
LEFT JOIN ladders ls ON ls.item_id = x.item_id AND ls.house = getvariable('src')
LEFT JOIN ladders ld ON ld.item_id = x.item_id AND ld.house = getvariable('dst')
LEFT JOIN it i ON i.item_id = x.item_id
LEFT JOIN vend v ON v.item_id = x.item_id
ORDER BY x.item_id;
