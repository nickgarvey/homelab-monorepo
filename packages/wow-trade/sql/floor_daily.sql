-- Each item key's daily floor, for `wow-trade books` to value stock that
-- came in at no cost: per house, the median over the day's snapshots of
-- the key's cheapest unit price, then the lower of the two houses.
--
-- Set by wow-trade before this file: wowah_root, ids (INTEGER[]), keys
-- (item keys joined by '|': "<id>", or "<id>:<bonus ids>" for suffixed
-- gear), since (TIMESTAMPTZ).

SET TimeZone = 'UTC';

CREATE TEMP MACRO files(kind) AS [
  getvariable('wowah_root') || '/listings/house=110/*/' || kind || '-*.parquet',
  getvariable('wowah_root') || '/listings/house=116/*/' || kind || '-*.parquet'];

CREATE TEMP TABLE c AS
  SELECT house, snapshot_time, item_id::VARCHAR AS key, unit_price
  FROM read_parquet(files('commodities'), hive_partitioning = true)
  WHERE date >= getvariable('since')::DATE AND unit_price > 0 AND list_contains(getvariable('ids'), item_id)
  UNION ALL
  SELECT house, snapshot_time,
         CASE WHEN len(coalesce(bonus_lists, [])) = 0 THEN item_id::VARCHAR
              ELSE item_id::VARCHAR || ':' || array_to_string(bonus_lists, ',') END AS key,
         unit_price
  FROM read_parquet(files('auctions'), hive_partitioning = true, union_by_name = true)
  WHERE date >= getvariable('since')::DATE AND unit_price > 0 AND list_contains(getvariable('ids'), item_id);

CREATE TEMP TABLE wanted AS SELECT unnest(string_split(getvariable('keys'), '|')) AS key;

CREATE TEMP TABLE snapfloor AS
  SELECT c.house, c.key, c.snapshot_time, min(c.unit_price) AS lo
  FROM c JOIN wanted USING (key) GROUP BY ALL;

SELECT key, strftime(day, '%Y-%m-%d') AS day, min(floor)::BIGINT AS floor
FROM (SELECT house, key, snapshot_time::DATE AS day, median(lo) AS floor FROM snapfloor GROUP BY ALL)
GROUP BY key, day
ORDER BY key, day;
