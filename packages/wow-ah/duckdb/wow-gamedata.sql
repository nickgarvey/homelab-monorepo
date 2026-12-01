-- DuckDB views over the WoW Forever game data that wow-gamedata keeps
-- (packages/wow-gamedata, k8s/manifests/wow-gamedata/README.md): forever-db
-- releases decoded into Parquet, one partition per release.
--
--   duckdb -init packages/wow-ah/duckdb/wow-gamedata.sql
--
-- With the auction views too (both use the AWS profile wow-ah on talos):
--
--   duckdb -init packages/wow-ah/duckdb/wow-ah.sql -cmd '.read packages/wow-ah/duckdb/wow-gamedata.sql'
--
-- Reads s3://wow-gamedata, or a local copy: WOWGD_ROOT=~/wow-gamedata.
-- The gd_* views show the version current.json names (the one the API
-- serves); gd_*_versions show every release, with its version
-- (published_at) as a column. Each table keeps forever-db's other values in
-- a JSON column, extra. Prices are copper.

INSTALL httpfs; LOAD httpfs;
INSTALL aws; LOAD aws;

CREATE OR REPLACE SECRET wowgd (
  TYPE s3, PROVIDER credential_chain, CHAIN 'config', PROFILE 'wow-ah', VALIDATION 'none',
  ENDPOINT 'rgw.home.garvey.sh', URL_STYLE 'path', REGION 'default', SCOPE 's3://wow-gamedata');

SET TimeZone = 'UTC';

SET VARIABLE wowgd_root = coalesce(nullif(getenv('WOWGD_ROOT'), ''), 's3://wow-gamedata');
SET VARIABLE wowgd_version = (
  SELECT version::TIMESTAMP FROM read_json(getvariable('wowgd_root') || '/current.json'));

-- Every release of a forever-db table, by its name.
CREATE OR REPLACE MACRO gd_table_versions(t) AS TABLE
  SELECT * FROM read_parquet(getvariable('wowgd_root') || '/tables/' || t || '/*/*.parquet', hive_partitioning = true);

-- The current release of a table: SELECT * FROM gd_table('spz').
CREATE OR REPLACE MACRO gd_table(t) AS TABLE
  SELECT * FROM gd_table_versions(t) WHERE version = getvariable('wowgd_version');

-- The release being served, and every release kept.
CREATE OR REPLACE VIEW gd_current AS
  SELECT * FROM read_json(getvariable('wowgd_root') || '/current.json');

CREATE OR REPLACE VIEW gd_item_versions AS SELECT * FROM gd_table_versions('item');
CREATE OR REPLACE VIEW gd_npc_versions AS SELECT * FROM gd_table_versions('npc');
CREATE OR REPLACE VIEW gd_quest_versions AS SELECT * FROM gd_table_versions('quest');

-- Items, NPCs (rank: 0 normal, 1 elite, 2 rare elite, 3 boss, 4 rare),
-- quests, zones (area), from the current release.
CREATE OR REPLACE VIEW gd_items AS SELECT * EXCLUDE (version) FROM gd_table('item');
CREATE OR REPLACE VIEW gd_npcs AS SELECT * EXCLUDE (version) FROM gd_table('npc');
CREATE OR REPLACE VIEW gd_quests AS
  SELECT q.* EXCLUDE (version), x.* EXCLUDE (quest_id, extra, version)
  FROM gd_table('quest') q LEFT JOIN gd_table('qx') x USING (quest_id);
CREATE OR REPLACE VIEW gd_areas AS SELECT * EXCLUDE (version) FROM gd_table('area');

-- Where items drop: from NPCs (drop), objects (odrop) and containers
-- (idrop). chance is in hundredths of a percent (10000 = 100%).
CREATE OR REPLACE VIEW gd_drops AS
  SELECT 'npc' AS source_kind, d.item_id, d.source_id, n.name AS source_name, d.chance / 100.0 AS chance_pct
  FROM gd_table('drop') d LEFT JOIN gd_table('npc') n ON n.npc_id = d.source_id
  UNION ALL
  SELECT 'object', item_id, source_id, NULL, chance / 100.0 FROM gd_table('odrop')
  UNION ALL
  SELECT 'item', d.item_id, d.source_id, i.name, d.chance / 100.0
  FROM gd_table('idrop') d LEFT JOIN gd_table('item') i ON i.item_id = d.source_id;

-- Who sells each item, with the price, stack and requirements where
-- forever-db recorded them in game (vendx; most vendors have none).
CREATE OR REPLACE VIEW gd_vendors AS
  SELECT v.item_id, v.npc_id, n.name AS npc_name, n.subname, x.price, x.stack, x.limited, x.requirements
  FROM gd_table('vend') v
  LEFT JOIN gd_table('npc') n USING (npc_id)
  LEFT JOIN gd_table('vendx') x USING (npc_id, item_id);

-- Quest givers and enders (kind: npc, object or item), and item rewards.
CREATE OR REPLACE VIEW gd_quest_givers AS SELECT * EXCLUDE (version) FROM gd_table('qg');
CREATE OR REPLACE VIEW gd_quest_enders AS SELECT * EXCLUDE (version) FROM gd_table('qe');
CREATE OR REPLACE VIEW gd_quest_rewards AS
  SELECT quest_id, money, xp, fixed_items, choice_items FROM gd_table('qrw');

-- Items a quest needs as an objective, one row each.
CREATE OR REPLACE VIEW gd_quest_items AS
  SELECT quest_id, unnest(item_objectives) AS item_id FROM gd_table('qx');

-- Recipe items: the spell an item teaches (ieff trigger 6) and its skill
-- line (sla: skill_line is the Battle.net profession id; trivial_low and
-- trivial_high are the skill where the recipe turns yellow and grey; min_rank
-- is as recorded, mostly 1, so the skill needed to learn it is not here).
CREATE OR REPLACE VIEW gd_recipe_items AS
  SELECT e.item_id, i.name, e.spell_id, s.skill_line, s.min_rank, s.trivial_low, s.trivial_high
  FROM gd_table('ieff') e
  JOIN gd_table('item') i USING (item_id)
  LEFT JOIN gd_table('sla') s USING (spell_id)
  WHERE e.trigger = 6;
