-- The item ids listed as commodities on either of the user's houses, for
-- `wow-trade books` to write to commodities.txt, which journalator reads.
--
-- Set by wow-trade before this file: wowah_root, since (TIMESTAMPTZ).

SET TimeZone = 'UTC';

SELECT DISTINCT item_id
FROM read_parquet([
  getvariable('wowah_root') || '/listings/house=110/*/commodities-*.parquet',
  getvariable('wowah_root') || '/listings/house=116/*/commodities-*.parquet'], hive_partitioning = true)
WHERE date >= getvariable('since')::DATE
ORDER BY item_id;
