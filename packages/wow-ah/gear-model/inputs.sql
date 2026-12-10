-- Builds the gear model's item inputs in a directory: gear_items.parquet (stats per gear item), gear_sources.parquet (where it comes from) and gq_item_rolls.parquet (GearQuest random-suffix rolls).
--
-- Needs both init files and the variable gear_dir, which must already hold
-- gq_item_stats.jsonl and gq_item_rolls.jsonl (tools/gearquest_dump.lua):
--
--   WOWAH_ROOT=~/wow-ah WOWGD_ROOT=~/wow-gamedata nix run nixpkgs#duckdb -- \
--     -init packages/wow-ah/duckdb/wow-ah.sql -cmd '.read packages/wow-ah/duckdb/wow-gamedata.sql' \
--     -cmd "SET VARIABLE gear_dir = '$G'" -c '.read packages/wow-ah/gear-model/inputs.sql'
--
-- gear_items: every Armor/Weapon item in forever-db with stats from Battle.net
-- when the collector has the item, else from GearQuest Forever's item table
-- (Battle.net answers 404 for most random-suffix greens and many BoE blues).
-- Battle.net stats are the base item only: random-suffix stats are not in its record.

-- Battle.net item JSON flattened (items.raw -> preview_item).
CREATE OR REPLACE TEMP VIEW gear_stats AS
WITH base AS (
  SELECT item_id, name, quality, level AS item_level, required_level, item_class, item_subclass,
         sell_price, json_extract(raw, '$.preview_item') AS p
  FROM items WHERE item_class IN ('Armor', 'Weapon')
),
st AS (
  SELECT item_id,
         map_from_entries(list({
           'k': coalesce(rtrim(json_extract_string(s, '$.type.type'), ','),
                         CASE WHEN json_extract_string(s, '$.display.display_string') LIKE '%All Resistances%'
                              THEN 'ALL_RESISTANCES' ELSE 'UNKNOWN' END),
           'v': coalesce(json_extract(s, '$.value')::INTEGER,
                         TRY_CAST(regexp_extract(json_extract_string(s, '$.display.display_string'), '\+(\d+)', 1) AS INTEGER))
         })) AS stats
  FROM base, unnest(CAST(json_extract(p, '$.stats') AS JSON[])) AS t(s)
  GROUP BY item_id
),
sp AS (
  SELECT item_id, string_agg(json_extract_string(s, '$.description'), ' | ') AS effects
  FROM base, unnest(CAST(json_extract(p, '$.spells') AS JSON[])) AS t(s)
  WHERE json_extract_string(s, '$.description') IS NOT NULL
  GROUP BY item_id
)
SELECT b.item_id, b.name, b.quality,
       CASE WHEN b.item_class = 'Armor' THEN b.item_subclass END AS armor_class,
       CASE WHEN b.item_class = 'Weapon' THEN b.item_subclass END AS weapon_type,
       json_extract_string(b.p, '$.inventory_type.type') AS slot,
       b.required_level, b.item_level,
       json_extract_string(b.p, '$.binding.type') AS binding,
       json_extract(b.p, '$.armor.value')::INTEGER AS armor,
       json_extract(b.p, '$.weapon.damage.min_value')::INTEGER AS dmg_min,
       json_extract(b.p, '$.weapon.damage.max_value')::INTEGER AS dmg_max,
       json_extract(b.p, '$.weapon.attack_speed.value')::INTEGER / 1000.0 AS speed,
       json_extract(b.p, '$.weapon.dps.value')::DOUBLE AS dps,
       coalesce(st.stats, MAP {}) AS stats,
       sp.effects
FROM base b LEFT JOIN st USING (item_id) LEFT JOIN sp USING (item_id);

CREATE OR REPLACE TEMP TABLE gq_item_stats AS
  SELECT * FROM read_json(getvariable('gear_dir') || '/gq_item_stats.jsonl',
    format = 'newline_delimited', columns = {item_id: 'INTEGER', kind: 'VARCHAR', apVs: 'VARCHAR', stats: 'MAP(VARCHAR, DOUBLE)'});
CREATE OR REPLACE TEMP TABLE gq_item_rolls AS
  SELECT * FROM read_json(getvariable('gear_dir') || '/gq_item_rolls.jsonl',
    format = 'newline_delimited', columns = {item_id: 'INTEGER', roll: 'INTEGER', n: 'VARCHAR', c: 'DOUBLE', id: 'INTEGER', r: 'VARCHAR', stats: 'MAP(VARCHAR, DOUBLE)'});

CREATE OR REPLACE TEMP TABLE gear_items AS
SELECT g.item_id, coalesce(b.name, g.name) AS name,
       coalesce(b.quality, ['POOR','COMMON','UNCOMMON','RARE','EPIC','LEGENDARY','ARTIFACT'][g.quality + 1]) AS quality,
       CASE g.class WHEN 2 THEN 'Weapon' ELSE 'Armor' END AS item_class,
       CASE WHEN g.class = 4 THEN coalesce(b.armor_class,
              ['Miscellaneous','Cloth','Leather','Mail','Plate','Cosmetic','Shield','Libram','Idol','Totem','Sigil'][g.subclass + 1]) END AS armor_class,
       CASE WHEN g.class = 2 THEN coalesce(b.weapon_type,
              ['Axe','Axe','Bow','Gun','Mace','Mace','Polearm','Sword','Sword','Warglaive','Staff','Claw','Claw',
               'Fist Weapon','Miscellaneous','Dagger','Thrown','Spear','Crossbow','Wand','Fishing Pole'][g.subclass + 1]) END AS weapon_type,
       coalesce(b.slot, CASE g.inventory_type WHEN 1 THEN 'HEAD' WHEN 2 THEN 'NECK' WHEN 3 THEN 'SHOULDER' WHEN 4 THEN 'BODY'
              WHEN 5 THEN 'CHEST' WHEN 6 THEN 'WAIST' WHEN 7 THEN 'LEGS' WHEN 8 THEN 'FEET' WHEN 9 THEN 'WRIST'
              WHEN 10 THEN 'HAND' WHEN 11 THEN 'FINGER' WHEN 12 THEN 'TRINKET' WHEN 13 THEN 'WEAPON' WHEN 14 THEN 'SHIELD'
              WHEN 15 THEN 'RANGED' WHEN 16 THEN 'CLOAK' WHEN 17 THEN 'TWOHWEAPON' WHEN 19 THEN 'TABARD' WHEN 20 THEN 'ROBE'
              WHEN 21 THEN 'WEAPONMAINHAND' WHEN 22 THEN 'WEAPONOFFHAND' WHEN 23 THEN 'HOLDABLE' WHEN 25 THEN 'THROWN'
              WHEN 26 THEN 'RANGEDRIGHT' WHEN 28 THEN 'RELIC' END) AS slot,
       coalesce(b.required_level, g.required_level) AS required_level,
       coalesce(b.item_level, g.item_level, (q.stats['ilvl'])::INTEGER) AS item_level,
       b.binding,
       coalesce(b.armor, (q.stats['armor'])::INTEGER) AS armor,
       b.dmg_min, b.dmg_max,
       coalesce(b.speed, q.stats['spd']) AS speed,
       coalesce(b.dps, q.stats['dps']) AS dps,
       b.stats AS bnet_stats,
       b.effects,
       map_from_entries(list_filter(map_entries(q.stats), lambda e: e.key NOT IN ('ilvl', 'armor', 'dps', 'spd'))) AS gq_stats,
       CASE WHEN b.item_id IS NOT NULL THEN 'bnet' WHEN q.item_id IS NOT NULL THEN 'gearquest' END AS stats_source,
       g.allowable_class, g.required_skill, g.required_skill_rank
FROM gd_items g
LEFT JOIN gear_stats b USING (item_id)
LEFT JOIN gq_item_stats q USING (item_id)
WHERE g.class IN (2, 4);

-- Where each gear item comes from: quest rewards (forever-db rew + qrw), drops
-- (chance in %), vendors, Battle.net crafting recipes.
CREATE OR REPLACE TEMP TABLE gear_sources AS
WITH gear AS (SELECT item_id FROM gd_items WHERE class IN (2, 4)),
qr AS (
  SELECT item_id, quest_id FROM gd_table('rew')
  UNION
  SELECT unnest(list_concat(coalesce(choice_items, []), coalesce(fixed_items, []))) AS item_id, quest_id FROM gd_quest_rewards),
q AS (
  SELECT qr.item_id, count(DISTINCT qr.quest_id) AS quest_count, min(qq.level) AS quest_level_min,
         list(DISTINCT qq.name) AS quest_names,
         CASE WHEN bool_or(coalesce(qq.required_races, 0) = 0) THEN 'any'
              WHEN bool_or((qq.required_races & 1101) <> 0) AND bool_or((qq.required_races & 690) <> 0) THEN 'both'
              WHEN bool_or((qq.required_races & 1101) <> 0) THEN 'alliance'
              WHEN bool_or((qq.required_races & 690) <> 0) THEN 'horde' ELSE 'other' END AS quest_faction
  FROM qr LEFT JOIN gd_quests qq USING (quest_id) GROUP BY 1),
d AS (
  SELECT item_id, count(*) AS drop_sources, max(chance_pct) AS drop_max_chance_pct
  FROM gd_drops GROUP BY 1),
v AS (SELECT item_id, count(DISTINCT npc_id) AS vendor_npcs FROM gd_vendors GROUP BY 1),
c AS (SELECT crafted_item_id AS item_id, string_agg(DISTINCT profession, ', ') AS crafted_by FROM recipes
      WHERE crafted_item_id IS NOT NULL GROUP BY 1)
SELECT gear.item_id, q.quest_count, q.quest_level_min, q.quest_faction, q.quest_names,
       d.drop_sources, d.drop_max_chance_pct, v.vendor_npcs, c.crafted_by
FROM gear LEFT JOIN q USING (item_id) LEFT JOIN d USING (item_id) LEFT JOIN v USING (item_id) LEFT JOIN c USING (item_id);

COPY gear_items TO (getvariable('gear_dir') || '/gear_items.parquet');
COPY gear_sources TO (getvariable('gear_dir') || '/gear_sources.parquet');
COPY gq_item_rolls TO (getvariable('gear_dir') || '/gq_item_rolls.parquet');
