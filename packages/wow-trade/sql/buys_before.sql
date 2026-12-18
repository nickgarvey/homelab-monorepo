-- Real buys of items on one house over the lookback before a time per item:
-- the demand a carry was bought on, for carries whose plan record keeps no
-- evidence (doc: "Arbitrage method", Probes). Real buys are counted as in
-- carry.sql: a listing whose quantity went down between two consecutive
-- snapshots of the house.
--
-- Set by wow-trade before this file: wowah_root, house, items (INTEGER[]),
-- untils (BIGINT[], unix seconds, one per item), lookback_h. Rows: item_id,
-- buys, pairs (snapshot pairs started in the item's window).

SET TimeZone = 'UTC';

CREATE TEMP TABLE q AS
  SELECT unnest(getvariable('items')) AS item_id, to_timestamp(unnest(getvariable('untils'))) AS until;
SET VARIABLE lo = (SELECT min(until) - to_hours(getvariable('lookback_h')) FROM q);
SET VARIABLE hi = (SELECT max(until) FROM q);

CREATE TEMP TABLE c AS
  SELECT snapshot_time, auction_id, item_id, quantity
  FROM read_parquet(getvariable('wowah_root') || '/listings/house=' || getvariable('house') || '/*/commodities-*.parquet',
    hive_partitioning = true)
  WHERE date >= getvariable('lo')::DATE AND date <= getvariable('hi')::DATE
    AND snapshot_time >= getvariable('lo') AND snapshot_time <= getvariable('hi');

CREATE TEMP TABLE pairs AS
  SELECT snapshot_time AS t0, lead(snapshot_time) OVER (ORDER BY snapshot_time) AS t1
  FROM (SELECT DISTINCT snapshot_time FROM c);
CREATE TEMP TABLE fills AS
  SELECT a.item_id, a.snapshot_time AS t0, a.quantity - b.quantity AS units
  FROM c a JOIN pairs p ON p.t0 = a.snapshot_time AND p.t1 IS NOT NULL
  JOIN c b ON b.snapshot_time = p.t1 AND b.auction_id = a.auction_id
  WHERE b.quantity < a.quantity AND a.item_id IN (SELECT item_id FROM q);

SELECT q.item_id,
       coalesce((SELECT sum(f.units) FROM fills f
                 WHERE f.item_id = q.item_id AND f.t0 >= q.until - to_hours(getvariable('lookback_h')) AND f.t0 < q.until), 0)::BIGINT AS buys,
       (SELECT count(*) FROM pairs p
        WHERE p.t1 IS NOT NULL AND p.t0 >= q.until - to_hours(getvariable('lookback_h')) AND p.t0 < q.until)::INTEGER AS pairs
FROM q ORDER BY q.item_id;
