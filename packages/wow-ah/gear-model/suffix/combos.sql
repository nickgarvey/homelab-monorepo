-- The random-suffix item+bonus combos listed on houses 110 and 116, with the item's
-- slot and item level: the input of fit.py and build.py.
-- Needs wow-ah.sql and the variable gear_dir holding gear_items.parquet (from ../inputs.sql):
--   WOWAH_ROOT=~/wow-ah nix run nixpkgs#duckdb -- -init packages/wow-ah/duckdb/wow-ah.sql \
--     -cmd "SET VARIABLE gear_dir = '$G'" -c '.read packages/wow-ah/gear-model/suffix/combos.sql'
CREATE OR REPLACE TEMP TABLE combos AS
  SELECT l.item_id, l.bonus_lists[1] AS bonus, any_value(g.name) AS name, any_value(g.slot) AS slot,
         any_value(g.item_level) AS ilvl, any_value(g.quality) AS quality,
         any_value(g.item_class) AS item_class, any_value(g.armor_class) AS armor_class,
         any_value(g.weapon_type) AS weapon_type,
         count(DISTINCT (l.house, l.auction_id))::DOUBLE AS auctions, list(DISTINCT l.house) AS houses
  FROM listings l JOIN read_parquet(getvariable('gear_dir') || '/gear_items.parquet') g USING (item_id)
  WHERE l.house IN (110, 116) AND l.kind = 'auctions' AND len(l.bonus_lists) > 0
  GROUP BY ALL;
COPY combos TO (getvariable('gear_dir') || '/combos.parquet');
