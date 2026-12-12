-- The gear model's strict sales of some items, each checked for the signs of
-- a cancel rather than a buyer (the doc's "How sales were counted", auctions,
-- and the one-seller repost pattern of "How gear picks are made").
--
-- wow-trade attaches the model's work.duckdb as w first and sets: items (item
-- ids), repost_h (hours), ending (copper). One row per strict sale.
--
--   cheaper_now    a cheaper copy of the same item and suffix was listed when
--                  it was last seen: it was not the cheapest copy
--   cheaper_after  a cheaper copy of the same item and suffix appeared within
--                  repost_h hours after it vanished: a seller walking the
--                  price down
--   same_seller    within repost_h hours either side, another copy of the item
--                  (any suffix) at a very different price (outside ±15%) had
--                  the same price ending to within `ending` copper, and the
--                  ending isn't a common one (x.99.xx or round): one seller
--                  posting the item at several prices, whose vanishes are
--                  cancels (Death Bindings on 116, 2026-12-03: 2.09g, 4.09g,
--                  15.09g, 16.09g); or, the same rule on the ending, another
--                  suffix of the item at the same price (within `ending`
--                  copper): one seller posting many suffixes at one price,
--                  cancelling and reposting them (Vermilion Band on 110,
--                  2026-12-10/12: ten suffixes at 8.15g, most gone within
--                  the hour)

SET TimeZone = 'UTC';

CREATE TEMP TABLE a AS
  SELECT house, auction_id, item_id, bonus, first_seen, last_seen, unit_price, sale_strict,
         unit_price % 10000 AS ending
  FROM w.auctions WHERE list_contains(getvariable('items'), item_id);

SELECT s.house, s.item_id, s.bonus, s.auction_id, s.unit_price,
       strftime(s.last_seen, '%Y-%m-%dT%H:%M:%SZ') AS last_seen,
       EXISTS (SELECT 1 FROM a c WHERE c.house = s.house AND c.item_id = s.item_id AND c.bonus = s.bonus
                 AND c.auction_id <> s.auction_id AND c.unit_price < s.unit_price
                 AND c.first_seen <= s.last_seen AND c.last_seen >= s.last_seen) AS cheaper_now,
       EXISTS (SELECT 1 FROM a c WHERE c.house = s.house AND c.item_id = s.item_id AND c.bonus = s.bonus
                 AND c.unit_price < s.unit_price AND c.first_seen > s.last_seen
                 AND c.first_seen <= s.last_seen + to_hours(getvariable('repost_h'))) AS cheaper_after,
       s.ending > 100 AND s.ending < 9900 AND EXISTS (
         SELECT 1 FROM a c WHERE c.house = s.house AND c.item_id = s.item_id AND c.auction_id <> s.auction_id
           AND ((c.unit_price < s.unit_price * 0.85 OR c.unit_price > s.unit_price * 1.15)
                  AND abs(c.ending - s.ending) <= getvariable('ending')
                OR c.bonus <> s.bonus AND abs(c.unit_price - s.unit_price) <= getvariable('ending'))
           AND c.last_seen >= s.last_seen - to_hours(getvariable('repost_h'))
           AND c.first_seen <= s.last_seen + to_hours(getvariable('repost_h'))) AS same_seller
FROM a s
WHERE s.sale_strict
ORDER BY s.house, s.item_id, s.bonus, s.last_seen;
