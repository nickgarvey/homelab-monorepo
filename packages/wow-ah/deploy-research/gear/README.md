# How much gold gear trading can hold

Research for "could a 5k bankroll be deployed" (about 3,750g after the 25%
buffer): a walk-forward replay of gear trading on houses 110 and 116 with the
XGBoost sell model (`packages/wow-ah/gear-model/nn/xgbsell.py`) and the old
own-record rule. Measured on 2026-12-06 over collector data 2026-11-29 to
2026-12-06 07:00 UTC.

| File | What |
|---|---|
| `sim.py` | Every 8h from 2026-12-02 00:00 UTC: every key with a buyable copy on 110 or 116 and 3+ strict sales of the key on the sell house, routes 110→110, 110→116 and 116→110, list prices at the sales' p25, median, and 1c under the cheapest copy there. XGBoost retrained each day on listings whose 8h label was known; both models' p at each price; each candidate settled on the sales that followed. Writes `cands_<H>.parquet` for H = 24, 48, 72. |
| `strategies.py` | Picks by expected value over the horizon (relisting every 8h, a deposit per listing, unsold marked at the vendor price), one copy per key and sell house held at a time, and reports the gold held and the return, by model, price, deposit rule, price band, route and high-end. |
| `peerbake.py`, `peerreport.py` | The same replay with a peer price (`gear-model/nn/peers.py`) offered as a list price and three sell models compared: today's XGBoost, XGBoost with peer features and no item ids, and a peer-only logistic model; the report gives each model's strategies by price set. Results: gear-model README, "Peer price". Run `$P peerbake.py $D/work.duckdb $D/listings.parquet ~/.cache/wow-trade/gear/suffix_names.parquet $D/sim; $P peerreport.py $D/sim`. |
| `sweep.py` | Stricter selections (expected return of 10-100% of buy + deposit, buy at most 70% of list) to find the most capital held at a positive return. |
| `warmbench.py` | The gear networks warm-started from checkpoints (`gear-model/nn/ckpt.py`) against fresh ones, every 12h, scored on the 12h after. Results: gear-model README, "Warm starts". Run `$P warmbench.py $D/work.duckdb $D/listings.parquet ~/.cache/wow-trade/gear/suffix_names.parquet $D/models`. |
| `level/` | Required level: `describe.py` (listings, sell rate and prices per level), `levelbench.py` (sell models walk-forward, with exact-level and bracket embeddings), `pricelevel.py` (price estimates, with an exact-level embedding), `levelbake.py` + `levelreport.py` (the peerbake replay with both deep models, profit by level), `analyze.py` (the tables). Results: "Required level" below. |

    P=/path/to/gear-model-nn/bin/python3   # nix build .#gear-model-nn
    $P ../../gear-model/nn/dataset.py --gear-dir ~/.cache/wow-trade/gear --out $D --since '2026-11-29 00:00:00+00'
    $P sim.py $D/work.duckdb $D/listings.parquet $D/sim
    $P strategies.py $D/sim; $P sweep.py $D/sim

## Settling a pick

A pick buys the cheapest copy of the key on the buy house at the decision
snapshot and lists it on the sell house (after 1h for 110→116, 8h for
116→110, which is bought at the end of the loop). It sells at the first
strict sale of the same key on the sell house within the horizon, at or
above our price, by a copy that was the cheapest of its key when last seen
(so ours would have been cheaper and bought first). Each 8h listing pays the
deposit (100% of the vendor price on 116, 20% on 110), refunded on the one
that sells; cuts are 15% on 116 and 5% on 110. Unsold at the horizon, the
copy is marked at its vendor price (`profit_g`); `profit_hold_g` is the
other bound, the copy kept at cost and only its deposits lost.

Generous: another seller's sale is taken as ours, the snapshot's buy price
is assumed still there, and our listing changes nobody's behaviour. Strict:
only the exact key's sales count, and an unsold copy is marked at vendor.

## What it found

- **XGBoost ranks expensive gear about as well as cheap gear** (held-out
  days 12-03 to 12-05, cheapest copies): on 110 AUC 0.82 under 1g, 0.76 at
  20-100g, 0.77 at 100g+, 0.80 for high-end; on 116 0.80, 0.72, 0.74 and
  0.82. The own record falls to 0.57 and 0.54 on 116 at 20g+.
- **But it is overconfident on hypothetical picks.** Candidates are chosen
  for a gap between today's cheapest copy and past sale prices, which real
  listings do not represent: the top eighth of candidates by model p said
  31% per 8h listing and 15% sold, 110→110 candidates 12% and 6%. Strategies
  therefore use p recalibrated walk-forward on earlier candidates' first
  listings (logit p, route, price option); after that XGBoost and the own
  record select about equally well.
- **Nothing holds much gold at a positive return.** With every candidate an
  expected 10%+ return admits (no deposit rule, any price), XGBoost's picks
  would hold about 360g at 24h, 1,700g at 48h and 4,300g at 72h, losing
  61%, 45% and 38% per gold-day with unsold copies at vendor, and 0%, −7%
  and −13% even if kept at cost. Most of that capital is 110→116, 20g+ and
  high-end gear: 20-100g picks sold 7-14%, 100g+ picks 0-11%.
- **The positive variants are small.** The most capital any variant held at
  a positive return (vendor mark) was about 150g (48h, XGBoost, listed at
  the median sale, deposit rule: +5% per gold-day, 5th-95th percentile over
  items −25% to +51%, 14g of profit). The 24h variants that do best hold
  15-35g. No variant's 5th percentile is above zero.
- **Routes:** 116→110 (bought at Booty Bay, sold on 110) is the only route
  near break-even at 24h (+12%/gold-day, −26% to +64%) and holds about 45g;
  110→116 and 110→110 lose at every horizon.

The data are seven days before the raids open on 2026-12-09, with 2-7
decision rounds per horizon after the recalibration warm-up, so every
figure is noisy. Gear demand on these two houses can absorb tens of gold,
not thousands.

## Required level

Does gear at some required levels behave differently enough that the models
should treat those levels on their own (the twink levels 19/29/39/49, the
endgame 58-60)? Measured on 2026-12-12 over collector data 2026-11-29 to
12-12, with the scripts in `level/`.

- **The market differs by level, the models already follow it.** New
  listings on 110 sell within 8h 8-17% of the time depending on level (10:
  17%, 57-58: 13-15%, 13 and 19: 8%); 52-60 carries about 60% of the gold
  sold. On held-out days (12-05, 07, 09, 10, 11) the deep sell model's
  sold / predicted is 0.95-1.05 in every 110 group from 10 to 60, twink
  levels included. It overpredicts levels 0-11 by 5-14% (cheap gear).
- **An exact-level embedding does not help.** Overall AUC: 110 0.8739
  (today's) against 0.8736 (exact level) and 0.8742 (twink/endgame bracket);
  116 0.8247, 0.8239, 0.8232. Day-to-day differences change sign. For the
  price network it lowers the raw error at 50-57 (0.127 against 0.140 on
  110) but not the shrunk network price the screen uses (0.099 against
  0.104, peer price 0.095).
- **Level 60 prices are the weakest:** 35% of its sales on 110 are keys
  never sold before, and every estimate errs 24-30% (peer price 12% high).
- **Replay** (29 rounds 12-02 to 12-11, list at most 1.25x peer, mean of 10
  sale draws): 24h, today's deep model +362g (+27%/gold-day), with the
  exact level +353g (+25%). No level group loses in both halves except 39
  (-7g). At 48h the totals are negative (-151g) because of one pick: an
  epic (item 3475, level 60) bought at 626g on 12-10, listed at 1,125g,
  unsold and marked at its 2.60g vendor price. Without it 48h is +476g.
- **Not modelled at all:** 58 keys on 110 are missing from the gear model's
  variant table (vmap): Forever's level-60 relics (Libram of Fervor, Totem of
  the Storm, Idols), two level 53-54 off-hands with no slot, shirts and
  tabards. 22k of 1.81M gold sold on 110, about 19k of it relics.
