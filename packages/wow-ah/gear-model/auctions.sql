-- Per-auction outcomes and per-snapshot cheapest prices of gear on houses 110 and 116, the market side of the gear demand model.
--
-- Run by gear_model.py, which sets these variables first:
--   wowah_root  local copy of s3://wow-ah (aws s3 sync), e.g. ~/wow-ah
--   wowgd_root  local copy of s3://wow-gamedata, e.g. ~/wow-gamedata
--   since       first snapshot time to read (TIMESTAMPTZ)
-- and the table item_sell (item_id, sell, sell_source).
-- It leaves four tables for the script: snaps, auctions, snap_var, sale_share.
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
--   cheapest_at_vanish  the cheapest single copy of its item+bonus at its last sighting
--   p_sale        the chance it was bought: for a van_long copy above 1.25x the
--                 vendor price (under it, bots buy to vendor) that was the cheapest
--                 of its key, its group's buy share (sale_share) divided by the
--                 copies at its price that vanished with it (a pulled batch is at
--                 most one buyer's); 0 otherwise. Relists are not evidence either
--                 way: on 110, 82% of van_long copies have a similar copy posted
--                 within the hour, because bots post all the time.
--   p_sale_8h     p_sale for copies gone within 8h of their first sighting
--   sale_strict   p_sale >= 0.5: the yes/no sale the price statistics use
--   sale_8h       sale_strict within 8h of first sighting
--
-- sale_share, per house, quality and price band: of the copies seen with LONG
-- or VERY_LONG left at a snapshot (they can't expire before the next), the
-- share of the cheapest ones gone by the next snapshot above the share of the
-- others (which no buyer takes, so they measure cancelling), as a share of
-- the first: the part of the cheapest copies' vanishing that is buying. Groups
-- with under 2,000 cheapest sightings take the house's figure. Checked against
-- the user's own auctions on 2026-12-06 (deploy-research/sales): copies not
-- the cheapest sold 7% of the time when they vanished, the cheapest 36%; the
-- old relist-based rule had 57% precision and 52% recall.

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


-- Cheapest single-unit buyout per item+bonus per snapshot: what CheapUpgrades
-- keeps from a scan (it ignores stacks > 1).
CREATE OR REPLACE TABLE snap_var AS
  SELECT house, snapshot_time, item_id, bonus,
         min(unit_price) FILTER (quantity = 1) AS min_price,
         count(*) AS n_auctions
  FROM gl GROUP BY ALL;

CREATE OR REPLACE TEMP TABLE band AS
  SELECT e.house, e.auction_id, coalesce(i.quality::VARCHAR, '?') AS q,
         CASE WHEN e.unit_price < 10000 THEN '<1g' WHEN e.unit_price < 50000 THEN '1-5g'
              WHEN e.unit_price < 200000 THEN '5-20g' ELSE '20g+' END AS band,
         vd.vendor_price IS NULL OR e.unit_price > 1.25 * vd.vendor_price AS above_vendor
  FROM ev e LEFT JOIN gd_item i USING (item_id) LEFT JOIN vendor vd USING (item_id);

CREATE OR REPLACE TEMP TABLE sight AS
  SELECT e.house, b.q, b.band, s.snapshot_time = e.last_seen AND e.vanished AS gone,
         e.unit_price <= v.min_price AS cheapest
  FROM ev e
  JOIN band b USING (house, auction_id)
  JOIN snaps s ON s.house = e.house AND s.snapshot_time BETWEEN e.first_seen AND e.last_seen AND s.nxt IS NOT NULL
  JOIN snap_var v ON v.house = e.house AND v.snapshot_time = s.snapshot_time AND v.item_id = e.item_id AND v.bonus = e.bonus
  WHERE b.above_vendor
    AND (CASE WHEN s.snapshot_time = e.last_seen THEN e.last_time_left ELSE e.first_time_left END) IN ('LONG', 'VERY_LONG');

CREATE OR REPLACE TABLE sale_share AS
  WITH g AS (
    SELECT house, q, band, count(*) FILTER (cheapest) AS n_cheap,
           avg(gone::INT) FILTER (cheapest) AS h_cheap, avg(gone::INT) FILTER (NOT cheapest) AS h_other
    FROM sight GROUP BY ALL),
  h AS (
    SELECT house, avg(gone::INT) FILTER (cheapest) AS h_cheap, avg(gone::INT) FILTER (NOT cheapest) AS h_other
    FROM sight GROUP BY ALL)
  SELECT g.house, g.q, g.band, g.n_cheap, g.h_cheap, g.h_other,
         greatest(0, least(1, CASE WHEN g.n_cheap >= 2000 AND g.h_cheap > 0 AND g.h_other IS NOT NULL
                                   THEN (g.h_cheap - g.h_other) / g.h_cheap
                                   ELSE (h.h_cheap - h.h_other) / h.h_cheap END)) AS share
  FROM g JOIN h USING (house);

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
         e.unit_price <= sv.min_price AS cheapest_at_vanish,
         CASE WHEN e.vanished AND e.last_long AND b.above_vendor AND e.unit_price <= sv.min_price
              THEN sh.share / count(*) OVER (PARTITION BY e.house, e.item_id, e.bonus, e.unit_price, e.last_seen,
                                                          e.vanished AND e.last_long)
              ELSE 0 END AS p_sale
  FROM ev e
  JOIN band b ON b.house = e.house AND b.auction_id = e.auction_id
  LEFT JOIN sale_share sh ON sh.house = e.house AND sh.q = b.q AND sh.band = b.band
  LEFT JOIN snap_var sv ON sv.house = e.house AND sv.snapshot_time = e.last_seen AND sv.item_id = e.item_id
                       AND sv.bonus = e.bonus
  LEFT JOIN rel r ON r.house = e.house AND r.auction_id = e.auction_id
  LEFT JOIN pulled p ON p.house = e.house AND p.auction_id = e.auction_id
  LEFT JOIN vendor v ON v.item_id = e.item_id;

ALTER TABLE auctions ADD COLUMN p_sale_8h DOUBLE;
ALTER TABLE auctions ADD COLUMN sale_strict BOOLEAN;
ALTER TABLE auctions ADD COLUMN sale_8h BOOLEAN;
UPDATE auctions SET
  p_sale = coalesce(p_sale, 0),
  p_sale_8h = CASE WHEN last_seen - first_seen < INTERVAL 8 HOUR THEN coalesce(p_sale, 0) ELSE 0 END,
  sale_strict = coalesce(p_sale, 0) >= 0.5,
  sale_8h = coalesce(p_sale, 0) >= 0.5 AND last_seen - first_seen < INTERVAL 8 HOUR;
