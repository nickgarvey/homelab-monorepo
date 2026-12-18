-- The market each of the user's commodity posts met, for the market p fit
-- (calib.go): real buys of the item per interval of the post's length over
-- the lookback before it (every hour), and the units priced under it in the
-- first snapshot after it went up.
--
-- Set by wow-trade before this file: wowah_root, lookback (TIMESTAMPTZ: the
-- earliest post less the lookback), and per post, as parallel lists: idx,
-- houses, items, times (unix seconds), prices (unit, copper), durs (hours).
-- One row per post the collector has data for.

SET TimeZone = 'UTC';

CREATE TEMP TABLE posts AS
  SELECT unnest(getvariable('idx')) AS idx, unnest(getvariable('houses')) AS house,
         unnest(getvariable('items')) AS item_id, to_timestamp(unnest(getvariable('times'))) AS t,
         unnest(getvariable('prices')) AS price, unnest(getvariable('durs')) AS dur;

CREATE TEMP TABLE c AS
  SELECT house, snapshot_time, auction_id, item_id, unit_price, quantity
  FROM read_parquet(getvariable('wowah_root') || '/listings/*/*/commodities-*.parquet', hive_partitioning = true)
  WHERE house IN (SELECT DISTINCT house FROM posts) AND date >= getvariable('lookback')::DATE
    AND snapshot_time >= getvariable('lookback') AND item_id IN (SELECT DISTINCT item_id FROM posts);

-- Snapshot pairs per house (about an hour each), from every item's snapshots.
CREATE TEMP TABLE pairs AS
  SELECT house, snapshot_time AS t0, lead(snapshot_time) OVER (PARTITION BY house ORDER BY snapshot_time) AS t1
  FROM (SELECT DISTINCT house, snapshot_time
        FROM read_parquet(getvariable('wowah_root') || '/listings/*/*/commodities-*.parquet', hive_partitioning = true)
        WHERE house IN (SELECT DISTINCT house FROM posts) AND date >= getvariable('lookback')::DATE
          AND snapshot_time >= getvariable('lookback'));

-- Real buys: a listing whose quantity went down between two snapshots.
CREATE TEMP TABLE fills AS
  SELECT a.house, a.item_id, a.snapshot_time AS t0, a.quantity - b.quantity AS units
  FROM c a JOIN pairs p ON p.house = a.house AND p.t0 = a.snapshot_time AND p.t1 IS NOT NULL
  JOIN c b ON b.house = a.house AND b.snapshot_time = p.t1 AND b.auction_id = a.auction_id
  WHERE b.quantity < a.quantity;

CREATE TEMP TABLE np AS
  SELECT x.idx, count(*) AS pairs
  FROM posts x JOIN pairs p ON p.house = x.house AND p.t1 IS NOT NULL
    AND p.t0 > x.t - INTERVAL 7 DAY AND p.t0 <= x.t
  GROUP BY 1;

CREATE TEMP TABLE nb AS
  SELECT x.idx, sum(f.units) AS buys
  FROM posts x JOIN fills f ON f.house = x.house AND f.item_id = x.item_id
    AND f.t0 > x.t - INTERVAL 7 DAY AND f.t0 <= x.t
  GROUP BY 1;

-- The first snapshot of the house at or after the post.
CREATE TEMP TABLE first_snap AS
  SELECT x.idx, min(p.t0) AS s
  FROM posts x JOIN pairs p ON p.house = x.house AND p.t0 >= x.t
  GROUP BY 1;

CREATE TEMP TABLE na AS
  SELECT x.idx, coalesce(sum(c.quantity), 0) AS ahead
  FROM posts x JOIN first_snap s USING (idx)
  LEFT JOIN c ON c.house = x.house AND c.item_id = x.item_id AND c.snapshot_time = s.s AND c.unit_price < x.price
  GROUP BY 1;

SELECT x.idx, coalesce(nb.buys, 0)::DOUBLE / np.pairs * x.dur AS buys, na.ahead::BIGINT AS ahead, np.pairs::INTEGER AS pairs
FROM posts x JOIN np USING (idx) JOIN na USING (idx) LEFT JOIN nb USING (idx)
-- Commodities only: gear posts have no rows in c.
WHERE EXISTS (SELECT 1 FROM c WHERE c.house = x.house AND c.item_id = x.item_id)
ORDER BY x.idx;
