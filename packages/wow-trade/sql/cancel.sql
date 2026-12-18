-- Where each of the bank alt's live auctions stands on its house's latest
-- snapshot, for the cancel advice (cancel.go): its price and units there,
-- the units ahead of it in the commodity queue (cheaper, or the same price
-- and newer: the newest listing at a price sells first), and the cheapest
-- other seller's copy of the same key (the same item, and for auctions the
-- same bonus lists) with how many copies are under our price.
--
-- Set by wow-trade before this file: wowah_root, ids (BIGINT[]: our
-- auction ids), since (TIMESTAMPTZ: how far back to look for the latest
-- snapshot).

SET TimeZone = 'UTC';

CREATE TEMP TABLE a AS
  SELECT house, snapshot_time, kind, auction_id, item_id, quantity,
         coalesce(unit_price, buyout // greatest(quantity, 1)) AS price,
         list_sort(coalesce(bonus_lists, [])) AS b
  FROM read_parquet([getvariable('wowah_root') || '/listings/house=110/*/*.parquet',
                     getvariable('wowah_root') || '/listings/house=116/*/*.parquet'],
                    hive_partitioning = true, union_by_name = true)
  WHERE date >= getvariable('since')::DATE AND snapshot_time >= getvariable('since');

CREATE TEMP TABLE last AS SELECT house, kind, max(snapshot_time) AS t FROM a GROUP BY ALL;
CREATE TEMP TABLE cur AS
  SELECT a.*, list_contains(getvariable('ids'), a.auction_id) AS ours
  FROM a JOIN last l ON l.house = a.house AND l.kind = a.kind AND l.t = a.snapshot_time
  WHERE a.price > 0;

SELECT m.house, m.auction_id, m.kind, m.item_id, m.b AS bonus_lists, m.price, m.quantity,
       -- every other listing ahead in the queue, ours included: they sell first
       coalesce((SELECT sum(o.quantity) FROM cur o
                 WHERE o.house = m.house AND o.kind = 'commodities' AND o.item_id = m.item_id
                   AND o.auction_id <> m.auction_id
                   AND (o.price < m.price OR (o.price = m.price AND o.auction_id > m.auction_id))), 0)::BIGINT AS ahead,
       -- other sellers' copies only: never reprice under our own
       coalesce((SELECT min(o.price) FROM cur o
                 WHERE o.house = m.house AND o.kind = m.kind AND o.item_id = m.item_id AND NOT o.ours
                   AND (m.kind = 'commodities' OR o.b = m.b)), 0) AS cheapest,
       (SELECT count(*) FROM cur o
        WHERE o.house = m.house AND o.kind = m.kind AND o.item_id = m.item_id AND NOT o.ours
          AND (m.kind = 'commodities' OR o.b = m.b) AND o.price < m.price) AS below,
       strftime(m.snapshot_time, '%Y-%m-%dT%H:%M:%SZ') AS snapshot
FROM cur m WHERE m.ours
UNION ALL
-- One row per house and kind with a snapshot, auction 0, so a listing
-- missing from it reads as posted after it, or gone.
SELECT house, 0, kind, 0, []::INTEGER[], 0, 0, 0, 0, 0, strftime(t, '%Y-%m-%dT%H:%M:%SZ') FROM last;
