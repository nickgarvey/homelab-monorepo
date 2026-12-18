-- Stack sizes from the game client's item data: how many of an item fit in
-- one bag slot (slots.go).
--
-- Set by wow-trade before this file: itemdata (the items.parquet that
-- `wow-addons item-data export` writes into the gear model's itemdata/),
-- ids (INTEGER[]).

SELECT item_id, max(stack)::INTEGER AS stack
FROM read_parquet(getvariable('itemdata'))
WHERE list_contains(getvariable('ids'), item_id) AND stack > 0
GROUP BY 1;
