# Gear demand model (WoW Forever)

Simulates how levelling players pick auction-house gear with the CheapUpgrades
addon, turns that into demand features for every gear item+suffix listed on
houses 110 (Alliance) and 116 (Blackwater, neutral), fits one logistic sell
model per house on them, and lists gear flips (buy on 110, sell on 116 or
relist on 110) for `wow-trade plan`'s gear screen. Tracked in ait epic
nix-iBNDf. The research version, with the backtests and studies behind
"What the research found", is the local git tag `gear-model-research-2026-12`.

| File | What |
|---|---|
| `tools/cheapupgrades_extract.lua` | Loads the CheapUpgrades addon's Lua with stub globals and writes its weights, level/talent adjustments and class rules as `cheapupgrades-weights.json`. |
| `tools/gearquest_dump.lua` | Dumps GearQuest Forever's item-stat and random-suffix-roll tables as JSONL. |
| `inputs.sql` | Builds `gear_items.parquet`, `gear_sources.parquet`, `gq_item_rolls.parquet` from the collector's items, forever-db and the GearQuest dump. |
| `auctions.sql` | Per-auction outcomes (strict sale, sale within 8h) and per-snapshot cheapest prices on 110 and 116; run by the script. |
| `gear_model.py` | Scoring, demand features, the sell model, candidates. |
| `itemdata/wowhead-missing.jsonl` | Wowhead tooltips of the listed items the game client never loaded (see "Item data"). |
| `suffix/whitems.py` | Parses cached Wowhead tooltips into that file's records. |

## Run

Everything runs on talos from the repo root. `$G` is a directory for the inputs,
`$OUT` one for results (neither belongs in git).

The `gear-model` flake output carries the Python environment and the tools
(`gear-model`, `gear-model-inputs`, `gear-model-cheapupgrades`,
`gear-model-gearquest`). `wow-trade plan`'s gear screen runs steps 2-6 itself
with `$G` = `~/.cache/wow-trade/gear`: it regenerates the addon tables, the item
inputs and the item-data export on every run (keeping the earlier file, with
a note, when a refresh fails), and needs `suffix_stats.parquet` copied there
once, since that is built from Wowhead tooltips (step 5). It does not sync
the data (step 1).

1. Local copies of the data (the scripts read local files):

       nix run .#wow-trade -- sync

2. Addon tables, after every addon update (paths are the talos install):

       A="$HOME/.local/share/Steam/steamapps/compatdata/2762441279/pfx/drive_c/Program Files (x86)/World of Warcraft/_forever_/Interface/AddOns"
       nix shell .#gear-model -c gear-model-cheapupgrades "$A/CheapUpgrades" $G/cheapupgrades-weights.json
       nix shell .#gear-model -c gear-model-gearquest \
         "$A/GearQuestForever_ItemStats/Data.ItemStats.generated.lua" $G/gq_item_stats.jsonl $G/gq_item_rolls.jsonl

3. Item inputs:

       WOWAH_ROOT=~/wow-ah WOWGD_ROOT=~/wow-gamedata nix shell .#gear-model -c gear-model-inputs $G

4. The game client's item data, `$G/itemdata/` (see "Item data" below), once per
   patch after Auctionator's Full Scan at an auctioneer and a `/reload` in game:

       nix run .#wow-addons -- item-data export $G/itemdata

   Without it the script falls back to Battle.net sell prices and the suffix
   rule.

5. Random-suffix stats, `$G/suffix_stats.parquet` (see "Random suffixes"
   below). Without it, a suffixed listing is scored with GearQuest's
   chance-weighted mean roll for that item (so every suffix of an item scores
   the same), and suffixed items GearQuest lacks are left unscored (flag
   `unscored` in the features). On the first run the suffix stats were what
   made the demand features useful on 116.

6. The model (about a minute):

       nix run .#gear-model -- --gear-dir $G --out $OUT \
         --since '2026-11-29 00:00:00+00' --split '2026-12-01 16:00:00+00'

   The sell model trains on listings first seen before `--split`; put it about
   60% into the window you synced. `--help` lists the other knobs (owned-gear
   window and quantile, drop-chance cut-off for free gear, level window,
   margin).

## What it writes to `$OUT`

- `candidates_all.csv`: every candidate whose sell chance clears its break-even, with the logistic model's sell chance as a column. With `--sell-model xgb` (the default, and what `wow-trade` runs unless `WOW_TRADE_GEAR_SELL=market`) the chance is the recalibrated XGBoost model's (`xgb_p_sell_8h` at the list price, `xgb_p_sell_8h_med` at `xgb_med_price`, the median sale); with `--sell-model market` it is the candidate's own record on the destination (8h sales ÷ new listings). With `--margin`, the logistic model's chance must beat break-even by it too. `wow-trade` reads it and applies its own rules.
- `sell_model.txt`: which sell model the run used; `wow-trade` reuses an output only from the same one.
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
  `level_prior` at the top of `gear_model.py`; edit them after a patch or a new census). The level
  prior has a median of level 22 among level 10+, 5 % at 60, and an exponential fall-off.
- Sell model, per house: logistic regression for a strict sale within 8h of listing, on price,
  levels, quality, slot, listing counts, the price against the cheapest copy (`price_rel`) and the
  demand features below.
- `d_any` = population share for which the item is an upgrade; `d_top` = share for which it is the
  headline pick (best gain per gold, CheapUpgrades' ranking, price <= 50g) among what is listed on that house
  at that snapshot. A listing only gets its item's `d_top` if it is the cheapest of that item+suffix.

## XGBoost sell model

`nn/xgbsell.py`, run by `--sell-model xgb`: one XGBoost model for both
houses (eta 0.1, 128 bins, early stopping after 50 rounds; on the GPU about 5 s, several times that on the CPU when no GPU is usable or `WOW_GEAR_XGB_DEVICE=cpu`) on every new gear listing of the window, label a
strict sale within 8h, with the logistic model's features, the item id as
a category, and history as of the listing: the key's and the item's 8h
sales, new listings and mean log sale price, over everything and the last
72h, and the item's on the other house, counting only listings first seen
10h+ before (so their outcome was known). It early-stops on the last 24h
of labelled listings and is Platt-calibrated per house on them. A
candidate is scored as the cheapest copy at its list price, with history
as of each house's latest snapshot, and again at its median sale.

That p is too high on candidates, which are picked for a gap between the
cheapest copy and past sales. So `nn/candreplay.py` replays the gear
candidates every 4h over those last 24h (every buyable copy on 110 or 116
with 3+ strict sales of its key on the sell house, routes 110→110, 110→116
and 116→110, listed at the sales' p25, median, or 1c under the cheapest
copy), scores them with history as of each time, and settles each on
whether its first 8h listing would have sold (the key's first strict sale
at or above its price, by a copy that was the cheapest when last seen). A
logistic fit of that outcome on logit(p), the route and log(list ÷ median
sale) recalibrates the p of every candidate scored; with fewer than 500
replayed candidates it is skipped and a warning logged. The run logs each
route's replayed candidates, how many sold, and what the model and the
recalibration said.

The research tools beside it, run with `nix build .#gear-model-nn` (CUDA
torch and XGBoost):

- `nn/dataset.py`: the per-listing features as Parquet.
- `nn/bakeoff.py`: the own record, the logistic model (with and without
  history), XGBoost and an MLP with item embeddings on a time split
  (`--val`, `--test`, `--test-end`), with a shuffled-label leak check.
- `nn/replay.py`: 110→116 carries over the test listings, picked by each
  model, with a bootstrap over items.

Measured on 2026-12-05 over 2026-11-29 to 12-06, four test days each
trained only on the days before (116 cheapest copies of keys with 3+
sales; XGBoost then at eta 0.05, 256 bins, early stop 100. On 2026-12-06 the
faster settings above gave calibration-day AUC 0.003 lower on 110, 0.002 on 116, and
candidate p within 0.005 median):

| Test day | Own record AUC | Logistic | Logistic + history | XGBoost | MLP |
|---|---|---|---|---|---|
| 12-02 | 0.650 | 0.701 | 0.734 | 0.730 | 0.727 |
| 12-03 | 0.668 | 0.691 | 0.729 | 0.750 | 0.753 |
| 12-04 | 0.687 | 0.705 | 0.737 | 0.770 | 0.773 |
| 12-05 | 0.696 | 0.694 | 0.721 | 0.752 | 0.757 |

In the carry replay over those days (2,847 carries that cleared the gear
filters, one per key per 4h, 7.1% sold within 8h), the own record picked
1,286 expecting 27% and sold 7.8% (69g realised); calibrated XGBoost picked
637 expecting 14% and sold 9.7% (293g), the MLP 650 at 11.2% (355g); both
beat the own record in 95-98% of resamples by item, and neither beat the
other. Held-out listings XGBoost put at 60%+ sold 66%. The MLP grid
(learning rate, dropout, weight decay, id dropout, embedding size, width
and depth) moved AUC by under 0.005, so XGBoost, which needs no GPU, is the
one in use.

## Peer price

`nn/peers.py` prices a key against similar gear, as of any time, and
`candidates_all.csv` carries it (`peer_fair`, `peer_level`, `peer_n_key`,
`peer_dropped`) for wow-trade's gear screen, which drops a pick listed
above 1.5× it. The group is the finest of these with enough sold keys: the
item's other suffixes (3 keys); slot, armor or weapon type, quality,
5-level band and suffix (5); the same without the suffix (5); slot,
quality and 10-level band (3). Its price is the median over its keys of
each key's median strict sale over 7 days. The key's own sales pull the
price toward theirs by n ÷ (n + 3), and own sales over 3× the group count
only when they fall on 2+ days.

Mighty Armsplints of the Prophet on 110 (2026-12-06): four copies pulled
together at 55g 28s 46c had set a 55g list price; its peer price, from the
item's other suffixes, was 3g 36s, against real sales at 1g 90s-3g.

Measured on 2026-12-06 with `deploy-research/gear/peerbake.py` and
`peerreport.py` (the screen replayed every 8h from 12-02 to 12-05, 11
rounds, models retrained daily, picks settled on the key's strict sales
with the `pulled` rule, unsold copies marked at vendor, picks needing a
10% expected return and the deposit rule), at the 24h horizon:

| Picks listed at most | Model | Picks | Sold | Profit | Per gold-day (5th-95th pct over items) |
|---|---|---|---|---|---|
| any price | XGBoost (today's) | 909 | 19% | −440g | −46% (−61% to −25%) |
| any price | XGBoost + peer features, no item ids | 921 | 18% | −445g | −47% |
| any price | peer features only (logistic) | 939 | 18% | −455g | −46% |
| 3× peer price | XGBoost | 578 | 27% | +15g | +4% (−16% to +28%) |
| 1.5× peer price | XGBoost | 382 | 35% | +62g | +28.5% (−1% to +60%) |
| 1.5× peer price | XGBoost + peer features | 382 | 33% | +54g | +24% |
| 1.5× peer price | peer features only | 382 | 33% | +21g | +9% |
| 1.25× peer price | XGBoost | 285 | 36% | +25g | +17% |

The list price decides the outcome, not the sell model: about 40% of the
uncapped picks listed over 3× their peer price, most at 1c under a far
too dear cheapest copy (a 1,000g list against a 101g peer price). At 48h
the 1.5× cap gives XGBoost +25g (+7%). XGBoost stays best or tied at every
cap. Nine rounds before the raids open on 2026-12-09, so noisy.

Two alternatives were tried in the same replay (2026-12-06) and not
adopted:

- **A CheapUpgrades price** (`nn/cuprice.py`): for each spec, level and
  slot group where the key is an upgrade, the most it could cost and still
  be the top pick against the copies listed now, weighted by the players
  there. Limiting picks to the price that wins 10% of those players gave
  XGBoost +46% per gold-day at 24h, but on 78 picks and 27g against the
  peer limit's 382 and 62g, and lost 21% at 48h. Combined with the peer
  limit it added nothing robust. 78% of candidates win half their players
  at no price: a cheaper similar upgrade is listed for most buyers.
- **A deep sell model** (`nn/dnn.py`: a residual MLP with embeddings of the
  item, key, suffix, slot, type, quality, level band and house, the item
  and key ids dropped 80% of the time in training). On held-out listings
  (`deploy-research/gear/listingbench.py`) its AUC was 0.871 on 110 and
  0.819 on 116 against XGBoost's 0.870 and 0.812, but its picks did no
  better: +19.5% per gold-day at 24h under the 1.5× peer limit against
  XGBoost's +28.5%, tied at 48h (+6.6% and +6.7%).

## Suffixed items on 116

A 110->116 candidate needs at least 3 strict sales on 116 to take its list
price (sale p25) and its own sell-through from. Most suffixes never get
there: on 116 over 2026-11-29 to 12-04, suffixed gear made 4,963 strict
sales (40 % of gear sales) spread over 19,857 item+suffix variants, and only
118 variants had 3 or more. Such a variant uses its item's 116 history over
all suffixes instead (`hist_source` "item (n suffixes, xS)"):

- **Sell-through** is pooled over the item's suffixes. Checked out of sample
  (history before 12-02, outcomes after), it ranks: items pooled under 5 %
  sold 4.7 % in 8h, 10-20 % sold 10.0 %, over 20 % sold about 19 %.
- **Price**: each sale is divided by its suffix's premium before taking
  p25/median, and the result is multiplied by this suffix's premium. The
  premium is a suffix's mean log price against its item's mean over strict
  sales on both houses (items with at least 5 suffixed sales; of Shadow
  Wrath 3.8x, of Frozen Wrath 2.0x, of the Tiger 1.4x, of Stamina 0.6x).
  The suffix explains 55-64 % of the price spread within an item; the
  model's own value of a suffix (d_any, gain_pct) explains about 1 %, so it
  is not used here. Learned before 12-02 and tested after, the premium
  gives r 0.48 (R² 0.23) on 110 and r 0.32 with slope 0.5 on 116, so 116
  uses half of it (`SUFFIX_PREMIUM_116`).

## What the research found

Measured on 2026-12-02 over 2026-11-29 to 12-03 with the research version
(tag `gear-model-research-2026-12`, which also writes the full numbers to
`backtest.json`):

- **Data:** Battle.net has records for about a third of the gear ids that
  get listed (1,594 of 4,759); GearQuest's item-stat table fills in almost
  all the rest. About 43 % of gear listings carry a random suffix.
- **Who plays what:** the 60.tools census (2.58M characters at level 10+)
  and Raider.IO talent shares put Hunter (15 %, Beast Mastery) first, then
  Paladin (14 %, Retribution), Druid (12 %, Feral) and Warrior (11 %,
  Protection to about 40). The median character was level 22, about 5 % 60.
- **CheapUpgrades** lists an item if the gain is at least 2 %, caps price
  at 50g by default, and ranks by gain ÷ (price + 0.15 × max(50s, L² ×
  2.5s)). Unless the player picks a spec it uses the class's first, so
  Paladins default to Holy and Priests to Discipline.
- **Sales:** on 110 bots cancel and repost gear every hour, often under a
  different suffix, and vendor-flippers buy near the vendor price. A strict
  sale is a listing that vanishes at LONG or VERY_LONG time left, with no
  listing of the same item (any suffix) reappearing within ±15 % of its
  price, at above 1.25× vendor: about 85k on 110 and 13k on 116 over the 4
  days. Of new gear listings, 10.8 % on 116 and 5.0 % on 110 sold within 8h.
  A copy that vanished together with another copy of the same key at the
  identical price, in the same snapshot, is a seller pulling a batch and
  not a sale (`pulled`): over 2026-12-01 to 12-06 that was 24.6 % of 110's
  strict sales (98k of 555k gold) and 16.2 % of 116's.
- **What predicts a sale:** being CheapUpgrades' headline pick for many
  players at its price. Trained before 12-01 16:00 and tested after, it
  raised 116's per-listing AUC from 0.723 to 0.740 (gradient boosting 0.727
  to 0.764) over price, levels, quality, slot and listing counts; on 110 it
  added almost nothing (0.004). Without the suffix stats it added nothing.
- **Price moves:** the model barely helps (24h R² 0.145 to 0.160 on 116);
  reversion to the item's own median does most of the work.

## Item data

`wow-addons item-data export DIR` writes what our AuctionatorNeutralHouse
addon recorded from the game client (during any full scan at an auctioneer,
such as Auctionator's Full Scan, once per patch; nix-iBNDf.4) as `items.parquet` (vendor sell price, item level,
required level, quality, class, bind) and `variants.parquet` (one row per
item+bonus with the client's own stats, `ITEM_MOD_*_SHORT` keys, ratings as
ratings, and tooltip lines). The script reads it from `<gear-dir>/itemdata`
(`--item-data` to change) and uses it ahead of everything else:

- **Sell price** (the deposit base, and the floor in `sale_strict`): client,
  then `itemdata/wowhead-missing.jsonl`, then Battle.net, then an estimate.
  Battle.net has no sell price for most gear (3,976 of 5,189 armor items the
  client recorded on 2026-12-03) and 0 for some (Blue Suede Shoes: 0 there,
  96s65c in game); the estimate it fell back to was a median 21 % low.
- **Stats**: a variant the client recorded is scored with its exact stats,
  replacing the base stats plus suffix estimate; items without Battle.net or
  GearQuest stats take the plain item's client stats. They cover 85 % of gear
  sightings on 110 and 83 % on 116 over 2026-11-29 to 12-03.

Why the sell price matters: it is the deposit. On the first gear listings
(2026-12-03) the estimate was well under what the game charged (Lei of
Lilies 1g30s against 75s, Scarlet Gauntlets 34s against 19s; 66 % under at
the 90th percentile of candidates), and Lei of Lilies and Blue Suede Shoes
drop out at their real deposits. Wowhead's Forever tooltip
(`https://nether.wowhead.com/forever/tooltip/item/<id>`, "Sell Price")
equalled the deposit charged to the copper for all four items listed that
day (also Shadoweave Robe 57s38c), which confirms the 8h deposit on
Blackwater is exactly 100 % of the vendor sell price. Auctionator's vendor
price cache had none of them.

The suffix rule below was checked against 19,142 client-recorded variants on
2026-12-03: every stat exact on 83 % of them, 98.7 % of stat values within ±1.

`itemdata/wowhead-missing.jsonl` covers the 344 listed items the client
never loaded on 2026-12-03 (plain items only, no suffixes; nix-iBNDf.8 is the
addon bug). It was fetched with `suffix/whfetch.py --max-requests 344` and
parsed with `suffix/whitems.py <tooltip dir> suffix/whparse.py`. Rebuild it
only for items the client still cannot load after a patch.

## Random suffixes

A gear listing's random suffix ("of the Bear") is its one `bonus_lists` id.
Battle.net has no record of suffix stats, the CheapUpgrades addon asks the game
client, and forever-db has none. The game client's item data (above) is the
primary source of suffix stats; the rule below covers variants it has not
seen. Wowhead is a last-resort fallback for a handful of items; its Forever tooltip endpoint
applies bonus ids:

    https://nether.wowhead.com/forever/tooltip/item/<item_id>?bonus=<bonus_id>

It returns the suffixed name and stat lines. We do not scrape Wowhead in bulk
(www.wowhead.com's robots.txt disallows AI crawlers), so `suffix/whfetch.py`
is polite: it sends the generic User-Agent `homelab-gear-model/1.0`, makes one
request at a time at least 3 s apart, never refetches a cached tooltip, stops
the run on the first HTTP 403, 429 or 5xx, prints how many uncached requests
the CSV needs, and refuses more than 50 in one run unless `--max-requests N`
is passed. The rule below was measured on 2026-12-02 from 415 tooltips:

- Each of the 112 bonus ids (12688–13181) has one suffix name on every item.
  12718–12761 is the main set, 12737–12739 jewelry only, 12905–12920
  weapon-only (separate ids for one- and two-handers), 13002–13181 a few
  specific items.
- Each suffixed item has an integer point value k (what "of Stamina" gives on
  it), and a suffix gives `round_half_up(alloc[stat] × k)` per stat: single
  stats 1.0, two-stat suffixes about 0.664 each, of Power 2.0 attack power, of
  Magic 1.178 spell power, of Healing 2.2 healing and 0.734 spell damage.
- k follows item level and slot group: head/chest/legs about ilvl/2 − 3.5,
  shoulders/hands/waist/feet about 0.74 of that, back/wrist/off-hand/shield
  and rings/necks about 0.55; weapons and ranged have their own curves
  (`suffix/rule.json`). Two items of one level and slot can differ by 1.
- On 50 held-out combos the result was exact on 42 and within ±1 on every
  stat on 49.
- "of X Protection" and "of X Resistance" add a resistance the tooltip does
  not show; those rows carry only their stamina.

To rebuild after a patch (`$G` as above, with `gear_items.parquet` and
`gq_item_rolls.parquet` from step 3):

    WOWAH_ROOT=~/wow-ah nix run nixpkgs#duckdb -- -init packages/wow-ah/duckdb/wow-ah.sql \
      -cmd "SET VARIABLE gear_dir = '$G'" -c '.read packages/wow-ah/gear-model/suffix/combos.sql'
    P='python3.withPackages (p: [p.duckdb])'
    for f in packages/wow-ah/gear-model/suffix/samples/sample*.csv; do   # 3 s a request, cached; over 50 uncached needs --max-requests
      nix-shell -p "$P" --run "python3 packages/wow-ah/gear-model/suffix/whfetch.py $f $G/wh/tt"
    done
    nix-shell -p "$P" --run "python3 packages/wow-ah/gear-model/suffix/whparse.py $G/wh/tt > $G/wh/parsed.jsonl"
    nix-shell -p "$P" --run "python3 packages/wow-ah/gear-model/suffix/build.py $G packages/wow-ah/gear-model/suffix/samples/sample4.csv"

The sample lists name which (item, bonus) tooltips to fetch: one item per
bonus id (sample1), the same items without a bonus (sample0), "of Healing"
and others across slots and levels for the scaling (sample2, sample3), and
50 random combos kept out of the fit as a holdout (sample4, the second
argument of `build.py`, which writes its check to `$G/wh/validation.json`).
A patch that adds bonus ids needs those ids added to sample1.
`suffix/gqcheck.py $G` compares the result with GearQuest's roll ranges.

`build.py` writes `suffix_names.parquet` (bonus id, name, allocation) and
`suffix_stats.parquet` (item_id, bonus_id, suffix_name, `stats` keyed
`stamina`, `healing_power`, `fire_spell_power` …, `stats_bnet` with
Battle.net keys, k, and `source`: wowhead_exact, wowhead_item_scaled,
gearquest or scaled_rule).

## After a game patch

Re-sync the data (`wow-trade sync`), run Auctionator's Full Scan at an auctioneer and `/reload` in game (`wow-addons item-data status` then says "full scan: read on this build"), re-run steps 2-6 (with the suffix rebuild in step 5), and check `spec_share`/`CLASS_SHARE` against current census numbers.
If the addon adds stat keys, `map_stats` in `gear_model.py` needs the new Battle.net/GearQuest names.
