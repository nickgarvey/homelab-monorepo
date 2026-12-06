-- Per-auction outcomes and per-snapshot cheapest prices of gear on houses 110 and 116, the market side of the gear demand model.
--
-- Run by gear_model.py, which sets these variables first:
--   wowah_root  local copy of s3://wow-ah (aws s3 sync), e.g. ~/wow-ah
--   wowgd_root  local copy of s3://wow-gamedata, e.g. ~/wow-gamedata
--   since       first snapshot time to read (TIMESTAMPTZ)
-- and the table item_sell (item_id, sell, sell_source).
-- It leaves three tables for the script: snaps, auctions, snap_var.
--
-- Per auction (auction_id is unique within a house): first and last sighting,
-- the time_left at each, unit price. Outcome flags:
--   is_new        first seen after the house's first snapshot (its age is known)
--   vanished      gone before the house's last snapshot
--   van_long      vanished with LONG or VERY_LONG left (> 2h: a sale or a cancel, not an expiry)
--   relist        a new auction of the same item+bonus at +-15% appears in the
--                 snapshot it was last seen in or the next one (cancel/expire and repost)
--   relist_any    the same with any bonus of the item (bots repost suffix items this way)
--   pulled        van_long, and another copy of the same item+bonus at the identical
--                 unit price vanished with LONG or VERY_LONG left in the same
--                 snapshot: one seller pulling a batch, not buyers (four copies of
--                 Mighty Armsplints of the Prophet at 55g 28s 46c on 110, 2026-12-06)
--   sale_strict   van_long, not pulled, no relist of either kind, and (where the
--                 vendor sell price is known) unit price above 1.25x that price
--   sale_8h       sale_strict within 8h of first sighting (a stand-in for "sold
--                 during one 8h listing")

SET TimeZone = 'UTC';

-- forever-db items from the release current.json names.
SET VARIABLE wowgd_version = (SELECT version FROM read_json(getvariable('wowgd_root') || '/current.json', columns = {version: 'VARCHAR'}));
CREATE OR REPLACE TABLE gd_item AS
  SELECT * FROM read_parquet(
    getvariable('wowgd_root') || '/tables/item/version=' || getvariable('wowgd_version') || '/*.parquet', hive_partitioning = false);

-- Vendor sell price: the game client's (item_sell, which gear_model.py loads
-- from the item-data export and the Wowhead supplement) where it has one,
-- else Battle.net's (current version of each item), which lacks most gear.
CREATE OR REPLACE TABLE vendor AS
  WITH bnet AS (
    SELECT item_id, sell_price
    FROM read_parquet(getvariable('wowah_root') || '/items/*/*.parquet', hive_partitioning = true)
    QUALIFY row_number() OVER (PARTITION BY item_id ORDER BY last_modified DESC, fetched_at DESC) = 1)
  SELECT item_id, coalesce(s.sell, b.sell_price) AS vendor_price, b.sell_price AS bnet_vendor_price,
         CASE WHEN s.sell IS NOT NULL THEN s.sell_source WHEN b.sell_price IS NOT NULL THEN 'bnet' END AS vendor_source
  FROM bnet b FULL JOIN item_sell s USING (item_id);

CREATE OR REPLACE TEMP TABLE gl AS
  SELECT l.house, l.snapshot_time, l.auction_id, l.item_id,
         coalesce(l.bonus_lists[1], 0) AS bonus, l.quantity, l.unit_price, l.time_left
  FROM read_parquet([getvariable('wowah_root') || '/listings/house=110/*/auctions-*.parquet',
                     getvariable('wowah_root') || '/listings/house=116/*/auctions-*.parquet'],
                    hive_partitioning = true) l
  JOIN gd_item i USING (item_id)
  WHERE l.snapshot_time >= getvariable('since') AND l.date >= getvariable('since')::DATE
    AND i.class IN (2, 4) AND l.unit_price > 0;

CREATE OR REPLACE TABLE snaps AS
  SELECT house, snapshot_time,
         lead(snapshot_time) OVER (PARTITION BY house ORDER BY snapshot_time) AS nxt,
         min(snapshot_time) OVER (PARTITION BY house) AS first_snap,
         max(snapshot_time) OVER (PARTITION BY house) AS last_snap
  FROM (SELECT DISTINCT house, snapshot_time FROM gl);

CREATE OR REPLACE TEMP TABLE life AS
  SELECT house, auction_id, any_value(item_id) AS item_id, any_value(bonus) AS bonus,
         min(snapshot_time) AS first_seen, max(snapshot_time) AS last_seen,
         arg_min(time_left, snapshot_time) AS first_time_left,
         arg_max(time_left, snapshot_time) AS last_time_left,
         arg_min(unit_price, snapshot_time) AS unit_price,
         count(*) AS sightings
  FROM gl GROUP BY 1, 2;

CREATE OR REPLACE TEMP TABLE ev AS
  SELECT l.*, s.nxt,
         l.first_seen > s.first_snap AS is_new,
         l.last_seen < s.last_snap AS vanished,
         l.last_time_left IN ('LONG', 'VERY_LONG') AS last_long
  FROM life l JOIN snaps s ON s.house = l.house AND s.snapshot_time = l.last_seen;

-- Each vanished auction appears twice, at its last snapshot and the next, so the
-- join on first_seen is an equality (a hash join; IN (a, b) is not).
CREATE OR REPLACE TEMP TABLE rel AS
  WITH v AS (
    SELECT house, auction_id, item_id, bonus, unit_price, last_seen AS t FROM ev WHERE vanished
    UNION ALL
    SELECT house, auction_id, item_id, bonus, unit_price, nxt FROM ev WHERE vanished AND nxt IS NOT NULL)
  SELECT v.house, v.auction_id,
         bool_or(n.bonus = v.bonus) AS relist,
         true AS relist_any
  FROM v
  JOIN ev n ON n.house = v.house AND n.item_id = v.item_id AND n.first_seen = v.t AND n.is_new
           AND n.auction_id <> v.auction_id
           AND n.unit_price BETWEEN v.unit_price * 0.85 AND v.unit_price * 1.15
  GROUP BY 1, 2;

CREATE OR REPLACE TEMP TABLE pulled AS
  SELECT house, auction_id FROM ev
  WHERE vanished AND last_long
  QUALIFY count(*) OVER (PARTITION BY house, item_id, bonus, unit_price, last_seen) >= 2;

CREATE OR REPLACE TABLE auctions AS
  SELECT e.house, e.auction_id, e.item_id, e.bonus, e.first_seen, e.last_seen,
         e.first_time_left, e.last_time_left, e.unit_price, e.sightings, e.is_new, e.vanished,
         e.vanished AND e.last_long AS van_long,
         coalesce(r.relist, false) AS relist, coalesce(r.relist_any, false) AS relist_any,
         v.vendor_price,
         p.auction_id IS NOT NULL AS pulled,
         e.vanished AND e.last_long AND r.auction_id IS NULL AND p.auction_id IS NULL
           AND (v.vendor_price IS NULL OR e.unit_price > 1.25 * v.vendor_price) AS sale_strict,
         e.vanished AND e.last_long AND r.auction_id IS NULL AND p.auction_id IS NULL
           AND (v.vendor_price IS NULL OR e.unit_price > 1.25 * v.vendor_price)
           AND e.last_seen - e.first_seen < INTERVAL 8 HOUR AS sale_8h
  FROM ev e
  LEFT JOIN rel r USING (house, auction_id)
  LEFT JOIN pulled p USING (house, auction_id)
  LEFT JOIN vendor v USING (item_id);

-- Cheapest single-unit buyout per item+bonus per snapshot: what CheapUpgrades
-- keeps from a scan (it ignores stacks > 1).
CREATE OR REPLACE TABLE snap_var AS
  SELECT house, snapshot_time, item_id, bonus,
         min(unit_price) FILTER (quantity = 1) AS min_price,
         count(*) AS n_auctions
  FROM gl GROUP BY ALL;
