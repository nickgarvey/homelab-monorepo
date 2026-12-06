-- The cheapest copy of each item and bonus list on each house's latest
-- auctions snapshot, for the gear screen: a one-copy pick must still be
-- listed there (gear.go, liveDrop). Auctionator keeps one entry per item a
-- day, so a copy seen by an earlier scan today stays in it after it sold.
--
-- Set by wow-trade before this file: wowah_root, ids (INTEGER[]), since
-- (TIMESTAMPTZ: how far back to look for the latest snapshot).

SET TimeZone = 'UTC';

CREATE TEMP TABLE a AS
  SELECT house, snapshot_time, item_id, coalesce(bonus_lists, []) AS bonus_lists, unit_price
  FROM read_parquet([getvariable('wowah_root') || '/listings/house=110/*/auctions-*.parquet',
                     getvariable('wowah_root') || '/listings/house=116/*/auctions-*.parquet'],
                    hive_partitioning = true, union_by_name = true)
  WHERE date >= getvariable('since')::DATE AND snapshot_time >= getvariable('since');

CREATE TEMP TABLE last AS SELECT house, max(snapshot_time) AS t FROM a GROUP BY 1;

SELECT a.house, a.item_id, a.bonus_lists, min(a.unit_price) AS price,
       strftime(any_value(l.t), '%Y-%m-%dT%H:%M:%SZ') AS snapshot
FROM a JOIN last l ON l.house = a.house AND l.t = a.snapshot_time
WHERE list_contains(getvariable('ids'), a.item_id) AND a.unit_price > 0
GROUP BY a.house, a.item_id, a.bonus_lists
UNION ALL
-- One row per house with a snapshot, item 0, so a house with none of the
-- items still says it was checked.
SELECT house, 0, []::INTEGER[], 0, strftime(t, '%Y-%m-%dT%H:%M:%SZ') FROM last;
