-- Carry screen: per commodity, what wow-trade plan needs to judge buying on
-- the source house (110) and selling on the destination (116) (the doc's
-- "Arbitrage method", steps 2-5 and 7). The Go side does the rules and
-- sizing.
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

-- Item details: name, vendor sell price (what deposits are a share of) and
-- max_count, the most a character may carry ("Unique (4)"; 0: no limit).
CREATE TEMP TABLE it AS
  SELECT item_id, name, sell_price, item_class, item_subclass, quality, max_count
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

-- Who uses each candidate: quests that need it and recipes that take it,
-- with the factions each serves, from forever-db's nfac (an NPC's
-- reaction: "A", "H" or "AH"). Sides are bit sets: 1 Alliance, 2 Horde,
-- 3 both or unknown. A quest serves its givers' factions (an object giver,
-- or none recorded: both); a recipe serves the factions that can get it: its
-- recipe items' vendors and the quests rewarding them (a drop serves both;
-- with a chance above 0 serves both; no recipe item means a trainer: both).
CREATE TEMP TABLE nside AS
  SELECT TRY_CAST(key AS INTEGER) AS npc_id,
         CASE trim(value, '"') WHEN 'A' THEN 1 WHEN 'H' THEN 2 ELSE 3 END AS side
  FROM gd('nfac');
CREATE TEMP TABLE qside AS
  SELECT q.quest_id, bit_or(coalesce(n.side, 3)) AS side
  FROM gd('quest') q LEFT JOIN gd('qg') g USING (quest_id)
  LEFT JOIN nside n ON g.kind = 'c' AND n.npc_id = g.id
  GROUP BY 1;
CREATE TEMP TABLE quses AS
  SELECT o.item_id, 'quest' AS kind, q.name, s.side
  FROM (SELECT quest_id, unnest(item_objectives) AS item_id FROM gd('qx')) o
  JOIN gd('quest') q USING (quest_id) JOIN qside s USING (quest_id)
  WHERE o.item_id IN (SELECT item_id FROM cand);
CREATE TEMP TABLE ruse AS
  SELECT DISTINCT recipe_id, name, profession_id, crafted_item_id, re.item_id AS item_id
  FROM (SELECT recipe_id, name, profession_id, crafted_item_id, unnest(reagents) AS re
        FROM read_parquet(getvariable('wowah_root') || '/recipes/*/*.parquet', hive_partitioning = true)
        QUALIFY row_number() OVER (PARTITION BY recipe_id ORDER BY last_modified DESC, fetched_at DESC) = 1)
  WHERE re.item_id IN (SELECT item_id FROM cand);
CREATE TEMP MACRO normname(s) AS regexp_replace(lower(s), '[^a-z0-9]+', '', 'g');
CREATE TEMP TABLE teach AS
  SELECT DISTINCT u.recipe_id, t.ritem_id
  FROM ruse u LEFT JOIN gd('item') ci ON ci.item_id = u.crafted_item_id
  JOIN (SELECT e.item_id AS ritem_id, s.skill_line, normname(regexp_replace(i.name, '^[^:]+:\s*', '')) AS n
        FROM gd('ieff') e JOIN gd('item') i USING (item_id) JOIN gd('sla') s USING (spell_id)
        WHERE e.trigger = 6) t
    ON t.skill_line = u.profession_id AND (t.n = normname(u.name) OR t.n = normname(ci.name));
CREATE TEMP TABLE rsrc AS
  SELECT v.item_id AS ritem_id, coalesce(n.side, 3) AS side
  FROM gd('vend') v LEFT JOIN nside n USING (npc_id)
  WHERE v.item_id IN (SELECT ritem_id FROM teach)
  UNION ALL
  SELECT x.ritem_id, s.side
  FROM (SELECT quest_id, unnest(list_concat(coalesce(fixed_items, []), coalesce(choice_items, []))) AS ritem_id FROM gd('qrw')) x
  JOIN qside s USING (quest_id)
  WHERE x.ritem_id IN (SELECT ritem_id FROM teach)
  UNION ALL
  SELECT item_id, 3 FROM gd('drop') WHERE chance > 0 AND item_id IN (SELECT ritem_id FROM teach)
  UNION ALL
  SELECT item_id, 3 FROM gd('odrop') WHERE chance > 0 AND item_id IN (SELECT ritem_id FROM teach)
  UNION ALL
  SELECT item_id, 3 FROM gd('idrop') WHERE chance > 0 AND item_id IN (SELECT ritem_id FROM teach);
CREATE TEMP TABLE ruses AS
  SELECT u.item_id, 'recipe' AS kind, u.name, bit_or(coalesce(ri.side, 3)) AS side
  FROM ruse u LEFT JOIN teach t USING (recipe_id)
  LEFT JOIN (SELECT ritem_id, bit_or(side) AS side FROM rsrc GROUP BY 1) ri ON ri.ritem_id = t.ritem_id
  GROUP BY u.item_id, u.recipe_id, u.name;
CREATE TEMP TABLE demand AS
  SELECT item_id, bit_or(side) AS side, count(*) AS n,
         list({'kind': kind, 'name': name, 'side': side} ORDER BY kind, name)[1:5] AS uses
  FROM (SELECT * FROM quses UNION ALL SELECT * FROM ruses)
  GROUP BY 1;

SELECT x.item_id, coalesce(i.name, '') AS name, coalesce(i.sell_price, 0) AS vendor_sell,
       coalesce(i.item_class, '') AS item_class, coalesce(i.item_subclass, '') AS item_subclass,
       coalesce(i.quality, '') AS quality, coalesce(i.max_count, 0) AS max_count,
       x.settled_min, x.settled_max, x.now_floor, x.settled_hours,
       coalesce(b.buys, 0) AS buys, coalesce(b.fills, 0) AS fills, coalesce(b.fill_hours, 0) AS fill_hours,
       coalesce(b.window_buys, 0) AS window_buys, coalesce(b.window_fills, 0) AS window_fills,
       n.pairs, n.window_pairs,
       coalesce(d.days, []) AS days,
       coalesce(ls.ladder, []) AS src_ladder,
       coalesce(ld.ladder, []) AS dst_ladder,
       coalesce(v.vendors, []) AS vendors,
       dm.side AS demand_side, coalesce(dm.n, 0) AS uses_n, coalesce(dm.uses, []) AS uses,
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
LEFT JOIN demand dm ON dm.item_id = x.item_id
ORDER BY x.item_id;
