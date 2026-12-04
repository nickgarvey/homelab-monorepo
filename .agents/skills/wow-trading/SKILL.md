---
name: wow-trading
description: Analyse the user's own World of Warcraft: Forever trading — what they bought, sold, posted and let expire (from the Journalator addon's logs on talos) — against our auction house data and their own fresh Auctionator scans, and find crafting, flipping and cross-house profit for their characters. Use when asked how their auctions are going, what they made or lost, what to craft or flip, where they can compete, or to read their Journalator logs or Auctionator scans.
---

# Analysing the user's WoW Forever trading

Two sources, joined by item id:

1. **The user's own activity**: the Journalator addon's saved variables on
   talos, read with `nix run .#journalator` (`packages/journalator/`), which
   also reads the Auctionator addon's price scans (section 1b).
2. **The market**: our auction collector and game data. Read
   `docs/wow-forever-auction-house.md` first, every time. It has the fees,
   deposits, sell order, houses, resets, the daily cycle, the arbitrage
   method and the DuckDB queries. New market findings go in that doc, not here.

WoW Forever is not WoW Classic. Use the garvey.sh WoW Forever MCP
(`mcp__claude_ai_garvey_sh_WoW_Forever__*`) and DuckDB, not the forever-ah.com
MCP, unless the user agrees to it for history we lack.

## Required input: the budget and when the user can check back

Any request to find opportunities (section 3: flips, crafting, cross-house
carries) needs two things before any analysis (no re-sync, no queries):

1. **The investment budget:** how much gold the user is willing to invest.
   Don't assume it from the logs, their gold balance or an earlier session.
2. **The check interval:** when the user can next check the auction house:
   2h, 8h or 24h. The user can't watch the auction house all day. If they
   don't say, propose the default for the current US Pacific time and ask
   them to confirm it:
   - from 5pm to 9pm: **2h** (after work);
   - any other time: **8h** (the work day, or overnight).

Ask for whatever is missing in one short message, and wait for the answer.
Reviewing past trades (sections 1–2) needs neither.

Every recommendation then fits inside that budget: the total buy cost of all
suggested items, plus deposits, stays at or under it.

The interval sets the listing length, and every pick is scored at that
length:
- **Deposit:** on Blackwater it is 25%, 100% or 300% of the vendor sell price
  for 2h, 8h or 24h; on a faction house 5%, 20% or 60%. It is lost on each
  expiry.
- **Break-even sell-through** = deposit ÷ (deposit + net per unit). Drop an
  item whose break-even is above about 35%, and show the figure in the
  tables.
- **Size:** what sells within one interval, not a day. Count real buys on
  the destination over the same hours of the day, and buy at most 30% of
  them, minus what the user already has listed there (the user's rule).
- **Advice:** never tell the user to reprice or relist more often than the
  interval.

## 1. Read the user's logs

```bash
cd ~/homelab-monorepo
nix run .#journalator -- summary                      # sections, time range, AH spent/received/deposits/net
nix run .#journalator -- summary --since 7d
nix run .#journalator -- dump --section Invoices,Posting,Failures --since 2026-11-28 > /tmp/j.jsonl
nix run .#journalator -- stats                        # per-item bought/sold totals (Journalator_Statistics.lua)
```

`dump` writes one JSON line per entry, with `section`, `item_id` (parsed from
`itemLink`), `time_utc`, `source.character` and the raw fields. Money is in
copper:

| Section | What it is | Key fields |
|---|---|---|
| Invoices | completed AH trades | `invoiceType` buyer/seller, `value` (stack total), `consignment` (the cut), `deposit` (refunded), `count`, `playerName` (the other party) |
| Posting | listings the user created | `buyout` (per unit for commodities), `count`, `deposit` |
| Failures | expired or cancelled listings | `failedType`, `count`; no deposit recorded |
| Vendoring, VendorRepairs, Taxis, TrainingCosts | gold to and from NPCs | `unitPrice`, `count`, `vendorType` |
| BasicMailSent/Received, Trades | gold and items moved between characters | `items[]`, `money`, `recipient` |
| LootContainers, Questing | income from play | |

What the logs leave out, so ask the user or say so:
- **The gold balance.** Journalator records gold moving, not how much the user has.
- **Which house.** An entry doesn't say whether it was 110 or 116. Infer the
  house from the price (Blackwater asks run far higher), from the cut
  (`consignment`/`value` ≈ 0.05 on faction houses, 0.15 on Blackwater), or
  from where the user said they were.
- **Anything after the last logout or `/reload`.** WoW writes saved variables
  only then, so check `summary`'s last time before trusting "today".

The character names, the bank alt and the realm are in `source`. Read them
from the data; don't assume them.

## 1b. Read a fresh Auctionator scan

The Auctionator addon's in-game scan is current to the minute, where our
collector can be an hour old. Use it for **buy-side prices right before the
user buys**: what a reagent or flip costs on the house they are standing at.
Use the collector for everything else: the other house, history, depth,
listing-level behaviour and demand. The doc's "The user's Auctionator scans"
section explains what a scan holds.

1. Ask the user to run the scan, then `/reload` (WoW saves the file only on
   /reload or logout). Unless our AuctionatorNeutralHouse addon is in
   (below), also ask which house they scanned at.
2. Check the save landed:
   ```bash
   nix run .#journalator -- auctionator scan-info
   ```
   `saved` should be a minute or two old and the newest day today, with
   many items seen that day. If not, the /reload hasn't happened yet.
3. Read the prices:
   ```bash
   nix run .#journalator -- auctionator prices --items 10560,9061   # last minimum, today's available/low/high
   nix run .#journalator -- auctionator prices --day today > /tmp/scan.jsonl
   nix run .#journalator -- auctionator history 10560              # per day
   ```
   `last_min` is the cheapest unit price at the last scan that saw the item;
   check `last_seen_date` before trusting it. Prices are copper per unit.

The scan holds only the cheapest unit price and total units per item, so
walk the listings in the collector for a batch bigger than the cheapest
listing. Which table is which house depends on our AuctionatorNeutralHouse
addon (`nix run .#wow-addons -- companion status`; details in the doc):
- installed: `PvP Neutral` is Blackwater (116) and `PvP Alliance` is 110;
- not installed: the table is keyed by the character's faction, so a
  Blackwater scan by an Alliance character goes into `PvP Alliance` too.
  The 116 side comes from the collector unless the user says they scanned
  in Booty Bay.

`auctionator posts` lists the user's own posts with prices.

## 2. Judge the user's trades against the market

For each item the user bought or posted:
- **Sell-through.** Posting entries matched by `item_id` and time to seller
  Invoices (sold) or Failures (expired). A high failure rate means a wrong
  price or a dead market.
- **Price vs. floor.** Compare the posted price with the house's floor at that
  hour from our snapshots (the doc's "Hourly floor of chosen items" query,
  with `snapshot_time` near the post time). For a commodity, posting above the
  floor means waiting in line behind every cheaper listing; matching the
  floor puts the user first (the sell order rule).
- **Realised margin** for flips. Pair buyer and seller invoices of one
  `item_id`: `(value − consignment) − cost − deposits lost`. Price deposits
  lost from the matching Posting entry, because Failures don't carry one.
- **Demand.** Use `item_demand` for units gone on both houses, so the user's
  sales can be read against the whole market's volume.

## 3. Find opportunities for the user's characters

Start from the investment budget (see "Required input" above) and what the
user has: level, faction, professions and skill, and where they can travel. Then use the doc's arbitrage method and the MCP's
`crafting_cost`, `item_demand`, `game_item`, `npc` and `zone`.

### Cross-house flips: the proven recipe

Use this for "what should I carry to Booty Bay" (or back). On 2026-11-29 it
picked Unstable Trigger, Goblin Rocket Fuel and First Aid Kit, and all three
sold within hours at the recommended prices. Follow the doc's "Arbitrage
method", steps 1–9:

1. Re-sync `~/wow-ah` (the doc's "Bulk analysis" command) and note how old
   the newest snapshot is.
2. Run the doc's query "Cross-house flips with real buys". Set `since` to the
   first hour after the last reset on the destination.
3. For the top rows, check the vendors (`gd_vendors`; a vendor in the
   destination town caps the price), the size (at most 30% of the real buys over the listing
   interval, minus what the user already has listed, and within the
   budget, spread over the best items rather than all on one), who buys it
   (`item_demand`), and the deposit at the agreed check interval (see
   "Required input").
4. Give the user a table: buy limit on the source house, quantity, list
   price at the destination (its lowest settled floor, never the current
   ask after a jump), net each, and the evidence (real buys, floor range).
5. Once the user picks a plan, load it into the game as a buy list. Write a
   TSV to the scratchpad, one item per line: item id, exact item name, quantity,
   buy limit per unit and list price per unit at the destination (copper;
   tab-separated; lines starting with # are skipped). Then run
   `nix run .#wow-addons -- buy-list <file> --name "<Type>: <Date>, <Time>"`,
   named by the kind of plan and the user's local time (US Pacific), never
   UTC: e.g. `"Recipes: Dec 3, 8:01pm"`, `"Carry: Dec 4, 6:15pm"` (the user's
   rule). A rewritten list gets the new time, so it imports again. After a
   `/reload`, the next auctioneer the user opens turns it into an
   Auctionator shopping list: an exact-name search per item, capped at the
   buy limit, with the quantity filled in the buy dialog. Tooltips get a
   "Buy list" line with the cap and the list price. The cap checks only the
   cheapest listing, so tell the user to check the dialog's price per unit.
   A new list replaces the old one; `buy-list clear` removes it.
6. When the user is at the source AH, have them scan and `/reload`, read
   the scan for the buy prices, and drop anything whose price rose past the
   limit or whose cheap listings are gone. Rewrite the buy list without
   them, so the same `/reload` loads the corrected list.
7. Remind them of the listing rules: match the floor on commodities,
   undercut slightly on auctions, and list for the agreed check interval.

Afterwards, check the outcome in Journalator (Posting → Invoices), and add
what you learn to the doc's method.

Checks that caught errors before:

- **Price reagents by walking the listings** for the batch size, not from the
  single lowest listing.
- **Count only reachable vendors.** forever-db lists "Mister Graphed, Agent of
  the Black Market" (level 60, Riverglades) as a vendor of herbs such as
  Frilled Lichen. His price made Cerulean Dye look like 97s profit; at AH
  prices it breaks even.
- **For gear auctions, "units gone" is mostly expiries.** Listings last seen
  at MEDIUM time left have mostly expired. Count only LONG and VERY_LONG
  disappearances as possible sales.
- **Blackwater margins on a few listings** are usually one seller's reposts
  or a reset. Require the floor to hold all day and some partial fills.
- **Set the list price from what sold, not from the current ask.** On
  2026-11-29 a recommendation listed Greater Magic Essence at 47.95s and Blue
  Power Crystal at 20.90s on 116. Those were the asks right after the 00:26
  reset, which the same analysis had identified. By 14:00 the floors were 8s
  and 7s, and nothing sold. Recommend the pre-reset floor, or the price
  where the units-gone actually happened. Drop items that only pay at the
  reset price. List for the agreed check interval; never plan on repricing
  more often than that.
- **forever-ah's sales estimate and our units gone both count cancels.** One
  seller cancelling and relisting 5–8 writs at a time looked like 4–5 sales a
  day. Before calling it demand, check for same-hour relists: listings that
  vanish while new ones appear at the same price.
- **Recipe source and gate.** Many Forever recipes cost Merchant's Favor or
  supply-faction reputation, not gold (Nina Surefire's alchemy recipes in
  Redridge; Vayn Moongaze's Stormsewn patterns on Zephras Isle, for Nightclaw
  Druids reputation). Some forever-db vendors are leftover Season of
  Discovery data and sell nothing (Phoenix Bindings). Check Wowhead
  `/forever/` pages when a source looks odd.
- **Skill.** forever-db's `trivial_low`/`trivial_high` are where a recipe turns
  green and grey, not the skill needed to learn it.

### Gear flips: an experiment in progress

Gear is single-item auctions, so there are no partial fills to count, and
we are still learning what sells. Treat every gear trade as an experiment:
record the prediction, then check the outcome (doc: "Gear demand" and its
experiment log; ait epic nix-iBNDf).

1. Re-sync `~/wow-ah` and run the gear model
   (`packages/wow-ah/gear-model/README.md`, step 5, with a fresh `--out`). Its
   `candidates_all.csv` has every pick that beats the 8h deposit's
   break-even by the margin, with route, buy, list price, net, deposit,
   p(sell/8h) and the destination's own sale history.
2. Keep only picks that **net at least 50s per sale** after the cut, and
   that fit the 5–10g gear budget. To clear 50s, list at the item's median
   past sale price rather than its 25th percentile if that is still within
   its sale range.
3. Check every pick against a fresh scan of 110 before loading it. Gear
   prices move within the hour: cheap copies sell, and the model's buy
   price can be gone. For a suffixed item, read the exact suffix
   (`gr:<item>:<index>`, below): the cheap copies of an item are usually
   other suffixes.
4. Give the gear table with, per item: buy limit, list price, net if sold,
   ROI if sold, 8h deposit, sell chance per 8h, break-even, expected profit
   per 8h listing and expected ROI per 8h, plus the destination evidence
   (sales, price range, listed now).
5. After the user picks, load a buy list with only those items and add them
   to the doc's experiment log with the prediction. When the user next
   checks, read Journalator for the outcome and fill it in.

Forever suffix keys in Auctionator's price database are
`gr:<item>:<index into Auctionator.Utilities.SuffixLabels>`
(`Data_Forever/Suffixes.lua` in the Auctionator addon, which also maps bonus
ids to indices: of the Eagle 5, of the Tiger 12, of the Monkey 51).
`journalator auctionator` prints the suffix name and index for each.

Edges our tools give the user over other players. Look for these:
- **Restock gaps.** Hourly snapshots show items that sell out and stay
  empty for hours. Refill them first.
- **Thin markets.** Identical-price walls suggest one or two sellers. A
  newcomer can sell beside them without a price war.
- **Cross-faction demand.** Horde can't use 110. Items cheap there and needed
  by Horde sell on 116.
- **Bind-on-pickup patterns.** Few players can make those crafts, so
  competition is thin.

## 4. Report

- Lead with the answer: what to do, with item names, ids, prices, net per
  unit after the cut and deposit, and how many a day the market absorbs.
- Keep within the investment budget: show each item's buy cost and a total
  row against the budget, and say what each step costs to start.
- Always give three tables, each a complete plan for the whole budget on its
  own (the user picks one; they are alternatives, not added together):
  1. **High risk, high reward**: the biggest net and ROI, accepting thin
     evidence (few real buys, few fill hours), a floor that moved, or pricey
     single units.
  2. **Balanced**: good ROI with solid demand (real buys in many hours) and a
     floor that held.
  3. **Conservative**: the strongest evidence only: many real buys, a floor
     flat since the last reset, cheap units, near-zero deposits, no vendor
     cap, and the budget spread over several items so one bad market costs
     little.
  Each table has, per item: buy limit, quantity, buy cost, list price, net
  per unit, total net, ROI %, the deposit and break-even sell-through at the
  agreed listing length, and the evidence (real buys a day, floor
  range); then a totals row (investment, total net, ROI %) against the
  budget. An item may appear in more than one table. If a tier has nothing
  that qualifies, say so rather than pad it.
- Give the age and span of every snapshot and log you used. With under a
  week of data, say that the weekday and hour cycle is untested.
- For a long result, publish a page (Artifact) and give the link.
