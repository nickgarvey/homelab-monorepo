-- DuckDB views over the WoW Forever auction data the collector saves
-- (packages/wow-ah, k8s/manifests/mcp-wow-ah/README.md, "Bulk analysis").
--
--   duckdb -init packages/wow-ah/duckdb/wow-ah.sql
--
-- Reads s3://wow-ah with the read-only key (AWS profile wow-ah on talos), or
-- a local copy: WOWAH_ROOT=~/wow-ah duckdb -init ... (made with aws s3 sync).
-- Prices are copper (1g = 100s = 10000c). Every query lists the files it
-- globs; filter on house and date (the path partitions) to read fewer.

INSTALL httpfs; LOAD httpfs;
INSTALL aws; LOAD aws;

-- The profile is in ~/.aws/credentials only, so skip the check that looks
-- for it in ~/.aws/config. RGW wants path-style URLs.
CREATE OR REPLACE SECRET wowah (
  TYPE s3, PROVIDER credential_chain, CHAIN 'config', PROFILE 'wow-ah', VALIDATION 'none',
  ENDPOINT 'rgw.home.garvey.sh', URL_STYLE 'path', REGION 'default', SCOPE 's3://wow-ah');

-- Every time shown in UTC, like the collector's (status.json, snapshot names).
SET TimeZone = 'UTC';

SET VARIABLE wowah_root = coalesce(nullif(getenv('WOWAH_ROOT'), ''), 's3://wow-ah');

-- Every listing of every snapshot. house and date come from the path.
CREATE OR REPLACE VIEW listings AS
  SELECT * FROM read_parquet(getvariable('wowah_root') || '/listings/*/*/*.parquet', hive_partitioning = true);

-- Every version of every item's details, as fetched.
CREATE OR REPLACE VIEW item_versions AS
  SELECT * EXCLUDE (date) FROM read_parquet(getvariable('wowah_root') || '/items/*/*.parquet', hive_partitioning = true);

-- The current version of each item.
CREATE OR REPLACE VIEW items AS
  SELECT * FROM item_versions
  QUALIFY row_number() OVER (PARTITION BY item_id ORDER BY last_modified DESC, fetched_at DESC) = 1;

-- The tooltip text of each current item's spells (raw's
-- preview_item.spells[].description), one row per spell: what a consumable
-- does or an equip effect gives.
CREATE OR REPLACE VIEW item_effects AS
  SELECT i.item_id, i.name, json_extract_string(s.spell, '$.spell.id')::INTEGER AS spell_id,
         json_extract_string(s.spell, '$.description') AS description
  FROM items i,
       unnest(CAST(json_extract(i.raw, '$.preview_item.spells') AS JSON[])) AS s(spell)
  WHERE json_extract_string(s.spell, '$.description') IS NOT NULL;

-- The houses and how fresh each one's data is, from the collector's status.
CREATE OR REPLACE VIEW houses AS
  SELECT h.id AS house, h.name, h.auctions_last_modified, h.commodities_last_modified
  FROM (SELECT unnest(houses) AS h FROM read_json(getvariable('wowah_root') || '/status.json'));

-- Each house's newest snapshot of each kind.
CREATE OR REPLACE VIEW latest AS
  SELECT * FROM listings
  QUALIFY snapshot_time = max(snapshot_time) OVER (PARTITION BY house, kind);

-- Every version of every crafting recipe, as fetched from the profession
-- index: one row per recipe, its reagents a list of {item_id, quantity}.
-- crafted_item_id is null for recipes that make no item (enchants).
-- With no recipes/ file yet (before the first crawl) the three recipe views
-- fail to create with "No files found"; the others are unaffected.
CREATE OR REPLACE VIEW recipe_versions AS
  SELECT * EXCLUDE (date) FROM read_parquet(getvariable('wowah_root') || '/recipes/*/*.parquet', hive_partitioning = true);

-- The current version of each recipe.
CREATE OR REPLACE VIEW recipes AS
  SELECT * FROM recipe_versions
  QUALIFY row_number() OVER (PARTITION BY recipe_id ORDER BY last_modified DESC, fetched_at DESC) = 1;

-- One row per current recipe and reagent.
CREATE OR REPLACE VIEW recipe_reagents AS
  SELECT recipe_id, name AS recipe, profession, crafted_item_id, crafted_quantity,
         reagent.item_id, reagent.quantity
  FROM (SELECT recipe_id, name, profession, crafted_item_id, crafted_quantity, unnest(reagents) AS reagent FROM recipes);
