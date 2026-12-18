-- Vendor sell prices from the game client's item data, for items the
-- collector's Battle.net item records lack (most gear: readMarket).
--
-- Set by wow-trade before this file: itemdata (the items.parquet that
-- `wow-addons item-data export` writes into the gear model's itemdata/),
-- ids (INTEGER[]).

SELECT item_id, max(sell) AS sell
FROM read_parquet(getvariable('itemdata'))
WHERE list_contains(getvariable('ids'), item_id) AND sell > 0
GROUP BY 1;
