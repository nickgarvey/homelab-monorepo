-- The bargain table's floor: per house, item and suffix, the median of its
-- hourly lowest listed price over the 24h before that house's newest snapshot
-- in the gear model's snap_var. A copy is a bargain only well under it: a
-- price at the floor of a deep market is the market, not a misprice (the
-- user's 2026-12-06 review of the first bargain list).
--
-- wow-trade attaches the model's work.duckdb as w first and sets: items (item
-- ids). One row per house, item and bonus listed in those 24h.

SET TimeZone = 'UTC';

WITH t AS (SELECT house, max(snapshot_time) AS newest FROM w.snap_var GROUP BY house)
SELECT s.house, s.item_id, s.bonus, median(s.min_price)::BIGINT AS floor24, count(*) AS hours
FROM w.snap_var s JOIN t USING (house)
WHERE s.snapshot_time > t.newest - INTERVAL 24 HOUR
  AND list_contains(getvariable('items'), s.item_id)
  AND s.min_price IS NOT NULL
GROUP BY ALL;
