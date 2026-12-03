# Gear demand model (WoW Forever)

Simulates how levelling players pick auction-house gear with the CheapUpgrades
addon, turns that into demand features for every gear item+suffix listed on
houses 110 (Alliance) and 116 (Blackwater, neutral), backtests the features
against sales and price moves, and lists gear flips (buy on 110, sell on 116 or
relist on 110). Tracked in ait epic nix-iBNDf.

| File | What |
|---|---|
| `tools/cheapupgrades_extract.lua` | Loads the CheapUpgrades addon's Lua with stub globals and writes its weights, level/talent adjustments and class rules as `cheapupgrades-weights.json`. |
| `tools/gearquest_dump.lua` | Dumps GearQuest Forever's item-stat and random-suffix-roll tables as JSONL. |
| `inputs.sql` | Builds `gear_items.parquet`, `gear_sources.parquet`, `gq_item_rolls.parquet` from the collector's items, forever-db and the GearQuest dump. |
| `auctions.sql` | Per-auction outcomes (strict sale, sale within 8h) and per-snapshot cheapest prices on 110 and 116; run by the script. |
| `gear_model.py` | Scoring, demand features, backtest, candidates. |

## Run

Everything runs on talos from the repo root. `$G` is a directory for the inputs,
`$OUT` one for results (neither belongs in git).

1. Local copies of the data (the scripts read local files):

       aws --profile wow-ah --endpoint-url https://rgw.home.garvey.sh s3 sync s3://wow-ah ~/wow-ah
       aws --profile wow-ah --endpoint-url https://rgw.home.garvey.sh s3 sync s3://wow-gamedata ~/wow-gamedata

   (`--exclude`/`--include` to the current forever-db version and the listing
   dates you want keeps this small.)

2. Addon tables, after every addon update (paths are the talos install):

       A="$HOME/.local/share/Steam/steamapps/compatdata/2762441279/pfx/drive_c/Program Files (x86)/World of Warcraft/_forever_/Interface/AddOns"
       nix shell nixpkgs#lua -c lua packages/wow-ah/gear-model/tools/cheapupgrades_extract.lua "$A/CheapUpgrades" $G/cheapupgrades-weights.json
       nix shell nixpkgs#lua -c lua packages/wow-ah/gear-model/tools/gearquest_dump.lua \
         "$A/GearQuestForever_ItemStats/Data.ItemStats.generated.lua" $G/gq_item_stats.jsonl $G/gq_item_rolls.jsonl

3. Item inputs:

       WOWAH_ROOT=~/wow-ah WOWGD_ROOT=~/wow-gamedata nix run nixpkgs#duckdb -- \
         -init packages/wow-ah/duckdb/wow-ah.sql -cmd '.read packages/wow-ah/duckdb/wow-gamedata.sql' \
         -cmd "SET VARIABLE gear_dir = '$G'" -c '.read packages/wow-ah/gear-model/inputs.sql'

4. Optional: `$G/suffix_stats.parquet` with columns `item_id, bonus_id,
   suffix_name, stats (MAP), source` gives the stats of each random-suffix
   bonus list (suffix stats only, base item excluded), keyed by the
   suffix-resolution names (`stamina`, `healing_power`, `fire_spell_power`,
   `dodge_pct` in % …); Battle.net- (`STAMINA`, `CRIT_RATING`) or
   GearQuest-style (`sta`, `crit` in %) keys work too. It was built from
   Wowhead Forever tooltips plus a fitted item-level scaling rule (see
   `suffix-resolution.md` beside it). Without it, a suffixed listing is
   scored with GearQuest's chance-weighted mean roll for that item (so every
   suffix of an item scores the same), and suffixed items GearQuest lacks are
   left unscored (flag `unscored` in the features).

5. The model (about a minute):

       nix-shell -p 'python3.withPackages (p: with p; [duckdb numpy pandas scikit-learn scipy pyarrow])' \
         --run "python3 packages/wow-ah/gear-model/gear_model.py --gear-dir $G --out $OUT \
                --since '2026-11-29 00:00:00+00' --split '2026-12-01 16:00:00+00'"

   `--split` is the train/test boundary (train before it); put it about 60% into
   the window you synced. `--help` lists the other knobs (owned-gear window and
   quantile, drop-chance cut-off for free gear, level window, budget, margin).

## What it writes to `$OUT`

- `candidates.md`: the picked flips; `candidates_all.csv`: every candidate that passed the break-even margin.
- `backtest.json`: all backtest numbers (per-listing AUC and top-decile sale rates, single-feature
  rank correlations, calibration, prior sensitivity, item-level Poisson, 24h price moves, model coefficients).
- `variants.parquet`: per item+bonus: stats source, `d_any_<prior>`, `n_classes`, `gain_pct`, `top_spec`.
- `owned_baseline.parquet`: the assumed owned score per spec, level and slot.
- `listing_features.parquet`: one row per new auction with its features and outcomes.
- `work.duckdb`: the intermediate tables (`auctions`, `snap_var`, `U` upgrade rows, `dtop`, `cell_best`).

## Model in short

- Score = Σ stat × CheapUpgrades' per-level weight (`effective_by_level`, the no-talent table below 10)
  for 29 spec tables; percent stats from ratings (crit 14, hit/haste/expertise 10, dodge 12, parry 15,
  block 5 per 1 %); weapon DPS by slot (DPS, OFFHAND_DPS, RANGED_DPS). Procs, set bonuses and hit caps are
  ignored.
- Owned gear at level L, per spec and slot: the median positive score of free gear (quest rewards, drops at
  >= 10 %, not random-suffix items) wearable by the spec with required level in [L-6, L]; with nothing in
  the window the character keeps what it had at the level below; a slot never filled (early neck, rings,
  trinkets, off-hand) is empty. Weapons: owned set = max(two-hander, main hand + off hand); two-hander gains
  are against the set, one-handers against the main hand (or the worn two-hander), off hands only when no
  two-hander is worn, dual wield for rogues, Fury warriors and hunters from 20; no two-handers for Prot.
- CanUse, strict armor (non-casters), mail/plate at 40, polearms at 20, class masks: from the addon's rules.
- An item+suffix is an upgrade for (spec, L), L from its required level to +10, when gain > 0 and gain >= 2 %
  of the owned score (or the slot is empty).
- Population weight = class share × spec share(level) × level prior (`CLASS_SHARE`, `spec_share`,
  `level_prior` at the top of `gear_model.py`; edit them after a patch or a new census).
  Priors tested: `default` (median level 22 among level 10+, 5 % at 60, exponential fall-off),
  `flat`, `steep`, `shallow`, `at60_15`.
- `d_any` = population share for which the item is an upgrade; `d_top` = share for which it is the
  headline pick (best gain per gold, CheapUpgrades' ranking, price <= 50g) among what is listed on that house
  at that snapshot. A listing only gets its item's `d_top` if it is the cheapest of that item+suffix.

## After a game patch

Re-sync the data, re-run steps 2-5, and check `spec_share`/`CLASS_SHARE` against current census numbers.
If the addon adds stat keys, `map_stats` in `gear_model.py` needs the new Battle.net/GearQuest names.
