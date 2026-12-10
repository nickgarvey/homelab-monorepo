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
- `values.csv`: the bargain table's input (`wow-trade values`): every listed variant with enough history on a route's sell house (3 strict sales on 116, or its item's pooled over its suffixes; 5 on 110), on each route (110->116, 110->110, 116->110), with `list_price` the lower of its peer and network prices (at most its highest strict sale, and 1c under a cheaper copy on 116) and `p_sell_8h` the sell model's chance at that price. The buy is left open: the user's scan finds it.
- `addon_net.lua`: a small price network (`nn/addonnet.py`) that the AuctionatorNeutralHouse addon runs in game for its "Estimate (NN)" tooltip line on sellable green or better gear, listed or not. It learns the price network's prices (`net_fair`'s blend, both houses) from only what the game client tells about a link: levels, vendor sell price, the stats of `C_Item.GetItemStats`, quality, slot, class and subclass, and the suffix. Its inputs come from the item-data export (`$G/itemdata/`); without it there is no file. It carries its own test vectors, which `wow-addons price-net` checks in the addon's Lua before installing it (hourly, from `modules/desktop/wow/bargain-table.nix`). The run log reports its error on items held out of its training, against the teacher and against their own sales.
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

## Deep sell model

`nn/dnnsell.py`, run by `--sell-model dnn` (the default, and wow-trade's):
the XGBoost sell model's training, Platt calibration and recalibration on
replayed candidates (below), with the network of `nn/dnn.py` (the mean of
three trainings, about 40 s together on the RTX 5090) in place of XGBoost,
on the same features plus the peer price features. Why it was chosen:
"Peer price". With it and the price network a gear run takes about 1.5
minutes when the networks train fresh and under a minute when they start
warm (below).

## Warm starts

The two networks, the deep sell model (`nn/dnn.py`, three seeds) and the
price network (`nn/pricenet.py`, two), start each run from the last run's
weights and fine-tune on the current window (a peak rate of 3e-4 for at most
10 or 30 epochs, stopping at the first epoch that does not improve on the
sell model and after 5 on the price network), instead of training from
random weights. The three sell-model seeds share one encoding of the
rows. `nn/ckpt.py` keeps one checkpoint per network and seed in `--models-dir`
(`<gear-dir>/models`, so `~/.cache/wow-trade/gear/models` for wow-trade):
the weights, the input scaling and the id vocabularies, which grow with
keys never seen before (their embedding starts as the "unseen" one). A
run saves its checkpoints only when it finishes. The calibration and the
recalibration on candidates are refit every run as before. The loaded model
is scored on today's validation set before fine-tuning, so the result is
never worse than it on that set. `<out>/training.json` says how each network
was trained, and wow-trade adds it to the gear note.

A network trains fresh instead when:

- there is no checkpoint, or it was saved by different code: a hash of
  `gear_model.py`, `auctions.sql` and the files of `nn/` that build the
  features and networks is stored with it, so any change to them retrains;
- the market moved: the loaded model's validation skill (1 − loss ÷ the loss
  of predicting the mean) is over 10% (`--drift-limit`) under the skill it
  had when saved. Between 12h rounds it moved at most 4%;
- its chain of warm starts began more than 7 days before the data
  (`--max-lineage-days`);
- asked: `--fresh`, or `wow-trade plan --gear-fresh`.

Measured on 2026-12-09 with `deploy-research/gear/warmbench.py`: every 12h
from 12-07 00:00 to 12-09 12:00 UTC, each network trained fresh and warm (the
chain started on 12-07 00:00) on the same 5-day window, scored on the 12h
that followed; mean of the 5 rounds after the first:

| | AUC 110 | Log loss 110 | AUC 116 | Log loss 116 | Price network error | Sell model time | Price network time |
|---|---|---|---|---|---|---|---|
| Fresh | 0.8703 | 0.2549 | 0.8207 | 0.2684 | 0.3248 | 41 s | 32 s |
| Warm | 0.8722 | 0.2536 | 0.8236 | 0.2661 | 0.3265 | 10 s | 7 s |

The warm sell model was better in 8 of the 10 house-rounds (the other two,
both in the first round, 0.0004 and 0.0002 AUC under); waiting 3 epochs
instead of 1 after its best gave the same accuracy. The warm price
network's mean |log error| is 0.002 higher (higher in 4 rounds of 5, lower
in 1); a looser fine-tune (rate 6e-4, 40 epochs) gave the same.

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

## Sale labels

The Battle.net data has no sales, only listings that vanish. `auctions.sql`
gives each vanished copy a chance that it was bought (`p_sale`), and the
models train on that chance. Buyers take the cheapest copy: of the user's
own auctions (2026-11-29 to 12-06, 534 with a known end, matched to
Journalator by `deploy-research/sales/groundtruth.py`), copies that were not
the cheapest of their key sold 7% of the time when they vanished, the
cheapest 36%. So a copy that vanished at LONG or VERY_LONG above 1.25× the
vendor price (under it bots buy to vendor) while the cheapest of its key
gets its group's buy share, and every other vanish gets 0. A group (house,
quality, price band) measures it from copies seen at LONG or VERY_LONG: the
cheapest ones vanish by the next snapshot faster than the others, which no
buyer takes, and the excess is buying. It is 60-88% for most groups, and 0
for uncommon gear over 20g. Copies at one identical price that vanish
together share one buyer's chance.

The labels describe an average seller's copy. The user's own copies sell
more often: from 2026-12-04 to 12-09, 202 on 110 sold 62% against 35% by
their labels (cheapest copies vanishing at LONG were sales 105 times in 107,
and buyers took 15 of 20 that vanished while not the cheapest), so wow-trade
scales the model's p for our copies (`GearOwnCopyFactor`; the auction
doc, "Own copies sell above the market"). The labels are left as they are.

The rule this replaced (vanished at LONG with no similar copy posted within
the hour) had 57% precision and 52% recall on the user's auctions, and on
110, where bots post all the time, 82% of vanished copies have a similar
copy posted within the hour, so it dropped most of 110's sales. Over
2026-11-29 to 12-06 the new labels give 288k expected gear sales on 110
(the old rule: 110k) and 19.5k on 116 (17.7k); 9% of new listings on
either house sell within 8h.

## Peer price

`nn/peers.py` prices a key against similar gear, as of any time, and
`candidates_all.csv` carries it (`peer_fair`, `peer_level`, `peer_n_key`,
`peer_dropped`) for wow-trade's gear screen, which drops a pick listed
above 1.25× it. The group is the finest of these with enough sold keys: the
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
`peerreport.py`: the screen replayed every 8h from 12-02 to 12-05 (11
rounds), models retrained daily on the sale chances of [Sale
labels](#sale-labels), picks needing a 10% expected return and the deposit
rule, each pick settled on 10 draws of the sales that followed (every sale
happens with its chance), unsold copies marked at vendor. Profit is the
mean over draws; the range is the 5th-95th percentile of the return over
items.

| Picks listed at most | Model | 24h profit | 24h per gold-day | 48h profit | 48h per gold-day |
|---|---|---|---|---|---|
| any price | XGBoost (today's) | −201g | −15% | −674g | −25% |
| any price | deep model | −34g | −3% | −462g | −21% |
| 1.5× peer price | XGBoost | +43g | +6% | +104g | +16% (+6% to +27%) |
| 1.5× peer price | deep model | +46g | +7% | +134g | +21% (+10% to +35%) |
| 1.25× peer price | XGBoost | +79g | +15% (+3% to +27%) | +120g | +29% |
| 1.25× peer price | XGBoost + peer features | +73g | +14% | +133g | +34% |
| 1.25× peer price | deep model | +81g | +15% (+3% to +29%) | +143g | +36% (+21% to +56%) |
| 1.25× peer price | peer features only | +60g | +11% | +118g | +29% |
| 1.25× peer price | own record | +64g | +12% | +111g | +28% |

The list price decides most of the outcome: uncapped picks list far above
what similar gear sells for (a 1,000g list against a 101g peer price), and
a tighter limit is better at both horizons. Among the sell models the deep
model is best or tied everywhere. Nine rounds before the raids open on
2026-12-09, so noisy.

**A CheapUpgrades price** (`nn/cuprice.py`) was tried too and not adopted:
for each spec, level and slot group where the key is an upgrade, the most
it could cost and still be the top pick against the copies listed now,
weighted by the players there. 78% of candidates are the top pick for half
their players at no price (a cheaper similar upgrade is listed for most
buyers). Limits on it leave 25-200 picks that mostly lose (24h: −14g to
+29g by model at the 10% share), and added to the 1.5× peer limit they
cut profit.

**The deep model** (`nn/dnn.py`) is a residual MLP over the same features
plus the peer features, with embeddings of the item, key, suffix, slot,
type, quality, level band and house; the item and key ids are dropped 80%
of the time in training so it learns from the kind of gear (at 30% it was
worse than XGBoost, with no ids at all much worse). On held-out listings
(`deploy-research/gear/listingbench.py`, 12-04/05) its AUC is 0.884 on 110
and 0.843 on 116, against XGBoost's 0.876 and 0.827.

## Price network

`nn/pricenet.py` learns a key's sale price from what it is: its in-game
stats (suffix included), DPS, levels, vendor price, and for each of the 28
specs the share of players it is an upgrade for and their mean gain, with
embeddings of slot, type, quality, suffix name and house, and of the item
and key, which are dropped 80% of the time in training so items with few or
no sales are priced from their stats and who wants them. The network price
of a key is its own median sale shrunk toward the network's estimate:
(n × own + 3 × network) ÷ (n + 3).

Measured on 2026-12-06 with `deploy-research/gear/pricebench.py`: fit on
likely sales before 12-05 00:00 UTC, scored on the 94k after (median error
of the log price, weighted by p_sale):

| Sales of the key before | 110: peer price | 110: own median | 110: network price | 116: peer price | 116: own median | 116: network price |
|---|---|---|---|---|---|---|
| none | 25.0% | - | 21.3% | 29.6% | - | 25.5% |
| 1-2 | 23.6% | 21.9% | 21.0% | 26.7% | 28.8% | 25.5% |
| 3-9 | 24.0% | 21.1% | 20.4% | 28.5% | 28.0% | 27.1% |
| 10+ | 21.6% | 20.4% | 20.2% | 26.2% | 25.7% | 25.7% |

Sales of one key spread about 20% around their median, so busy keys are
near the floor; the network's gain is on thin and unseen keys. As a list
limit in the replay it adds little to the peer limit: at 1.25× of both,
the deep sell model makes +88g at 24h and +135g at 48h against +83g and
+132g with the peer limit alone (XGBoost +83g and +127g against +79g and
+120g); the network limit alone needs 1.0× to match it, since the peer
price runs about 3% low on 110.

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
- **Sales:** see [Sale labels](#sale-labels).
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
