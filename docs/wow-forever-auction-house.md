# WoW Forever auction house: how it works and how to analyse it

Notes for analysing the auction data that `k8s/manifests/mcp-wow-ah/`
collects, and the game data that `k8s/manifests/wow-gamedata/` keeps: game
mechanics, our houses, the data sources, and queries that proved useful.
Mechanics that Blizzard has not published were measured by players or by us;
each says how it was measured and when.

## WoW Forever is not WoW Classic

World of Warcraft: Forever (2026) reuses Classic-era content, but it is a
separate game. It has:

- new item IDs and items, e.g. Elixir of Intellect 250354, Savory Turtle Stew
  250068 and Bear Bruscitti 250070;
- new zones such as Mount Hyjal, reached from Winterspring;
- new systems: Craftsman's Writs and supply factions;
- changed recipes: several Classic enchants now take Lesser Magic Essence
  instead of Greater.

For game data, use the WoW Forever MCP's game tools ("Game data" below) first.
On Wowhead, use the Forever pages (`https://www.wowhead.com/forever/item=<id>`),
not `/classic`. Where only Classic information exists, say so and treat it as
an assumption.

## Our houses

The full list comes from the MCP's `status` tool. The ones we trade on:

| House | Name | Kind |
|---|---|---|
| 110 | Alliance Auction House | the user's faction house |
| 116 | Blackwater Auction House | neutral; reached from Booty Bay, Gadgetzan and Everlook, open to both factions |

## Fees

Blizzard has not published Forever's fees. These figures are player
measurements, as of 2026-11-29.

- **Cut on a sale:** 5% on faction houses and 15% on Blackwater. This comes
  from wowfah addon data: of 8,119 sales, 7,659 paid exactly 5% and 460 paid
  exactly 15%. Medium-high confidence.
- **Deposit:** paid when listing, lost when the listing expires or is
  cancelled, refunded in full when it sells. It is a share of the item's vendor
  sell price:

  | Duration | Faction house | Blackwater, single auctions | Blackwater, commodities |
  |---|---|---|---|
  | 2h | 5% | 25% | 5% |
  | 8h | 20% | 100% | 20% |
  | 24h | 60% | 300% | 60% |

  The faction rates come from 8,746 postings (medium-high confidence), the
  Blackwater rate of single auctions (gear, recipes, bags) from 57 (low-medium
  confidence). The minimum deposit dropped from 1s to 1c on 2026-11-17 (US).
- **The game overquotes commodity deposits on Blackwater:**
  `C_AuctionHouse.CalculateCommodityDeposit` gives the 25/100/300% of a single
  auction there, and the purse is charged a fifth of it. Measured in gold: on
  2026-12-15, 28 relists quoted at 5.2675g between two saves took 1.0537g; and
  with the charge at a fifth, the bank alt's gold readings from 2026-12-05 to
  12-15 fit its logs to within 0.21g, against a drift of 256g at the quote.
  Journalator logs the quote. `journalator` turns it into the charge (`deposit`,
  with the quote as `deposit_quoted`), telling commodities from the collector's
  list in `~/.local/share/wow-trade/commodities.txt`, and our addon records the
  charge. Results in this doc dated before 2026-12-15 counted commodity deposits
  on Blackwater at the quote, so they understate commodities there.
  The fifth may be the game's mistake and be patched: the addon compares each
  such post's quote with the gold it took, and says in chat when two in a row
  took all of it (`Deposits.lua`). The rates here, in journalator, wow-trade and
  the addon would then need changing by hand.
- Listings last at most 24h.

So on Blackwater the deposit matters only for items with a real vendor sell
price. Relisting an item with a vendor sell price of 0–6c (writs, essences,
crystals, most new Forever foods) costs almost nothing. A Great Rage Potion
(1s 50c vendor sell price) costs about 4.5s per 24h listing.

Sources: <https://wowfah.com/guides/wow-forever-auction-house-cut-and-deposit>,
<https://wowfah.com/guides/booty-bay-auction-house-wow-forever>,
<https://www.wowhead.com/forever/news/auction-house-minimum-deposit-reduced-to-1-copper-in-wow-forever-383917>.

## Which listing sells first

There are two kinds of listing, and they sell differently:

- **Commodities** (stackable goods) sell cheapest price first. Within one
  price, the **newest** listing sells first.
- **Auctions** (gear and other single items) are chosen by the buyer.

The commodity rule was measured on 2026-11-29 from about 49 hourly snapshots
across all US houses:

- At price levels with two or more listings where exactly one was partly
  bought and the rest were untouched, the partly bought one was the newest in
  1,322 of 1,324 cases.
- Auction IDs only go up: every newly seen listing had a higher ID than every
  earlier one. That held on houses 110 and 116 for all ~96,000 new commodity
  listings.

In practice, on a commodity, matching the lowest price puts you next in line,
so there is no need to undercut by 1c. Anyone who posts later at the same
price goes ahead of you, and a seller who reposts at the floor would match
a 1c undercut at the next repost just the same.

Measured on 2026-12-14 over the bank alt's 1,874 commodity posts on 116
from 12-07 to 12-13, each followed in the collector's hourly snapshots from
the first one after it: undercut posts (alone at the bottom, others listed
above) sold 61% of their units (33 posts) and posts matching the floor 57%
(1,072), but the undercuts met markets buying 3.5 times as much against
the queue ahead of them (median 0.59 of the queue over the listing, against
0.17); the user undercuts at busy times. At the same ratio of the market's
buys during the listing to the queue, undercuts sold no more than matched
posts (under 0.1: 18% against 43%; 0.3-1: 53% against 69%; 1 and over:
100% against 76%; 6-14 undercut posts each). 459 small posts sold out
before the first snapshot (91% of their units), so their position is
unknown. A first pass that took such posts for undercuts showed undercuts
at 83-91%: a post's own listing must be found in the snapshot before its
position is judged.

## Data sources

| Source | What it gives | Limits |
|---|---|---|
| Our collector: the WoW Forever MCP's auction tools, plus DuckDB over `s3://wow-ah` | Every listing of every snapshot with its `auction_id`, so partial fills, disappearances and stack depth | Starts 2026-11-29 04:26 UTC |
| The forever-ah MCP (forever-ah.com) | 14-day hourly or daily lowest and median per house (`us-110`, `us-116`, …); `sold_per_day_estimate`; 14-day `market_value`; lowest price on every house | Its sales estimate probably counts cancellations as sales |
| Game data: the WoW Forever MCP's game tools, plus DuckDB over `s3://wow-gamedata` | What items are for: recipes, quests, drops, vendors (see "Game data") | forever-db has no reagents; vendor prices are rare |
| The knowledge corpus: DuckDB over `s3://wow-corpus` (`packages/wow-ah/duckdb/wow-corpus.sql`, `k8s/manifests/wow-corpus/README.md`) | What Forever changed from Classic Era per client build (items, spells, talents, zones), and forum and Warcraft Tavern text labelled Forever, stale or Classic | Client tables only: quest text and hidden items are missing; the labels are heuristics with their evidence |
| The user's Auctionator scans: `journalator auctionator`, on talos | Per item, the minimum price and units available at the user's last in-game scan, and the low and high minimum for each day of the last few weeks | Only the house the user scanned, which the file does not record; saved only after /reload or logout |
| Item data from the game client: our addon's `ItemData.lua` (`AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA`), on talos; `nix run .#wow-addons -- item-data status`, and `item-data export DIR` for Parquet | Per item, the vendor sell price (what deposits are a share of), item level, required level, quality, class and slot; per gear item and random suffix, the suffixed name, `GetItemStats` and the tooltip lines | Gathered once per game build, whenever a full scan runs (`C_AuctionHouse.ReplicateItems`, which works only with the auction house open and once per 15 minutes): the user presses Full scan on the auction house's Homelab tab (Auctionator's own Scan button runs a browse scan, which fills nothing, unless "Use alternate slower scan mode by default" is ticked), then `/reload`. A new game build starts the data over, except each item's vendor sell price (`sells`, the last one seen on any build since 2026-12-04), which journalator uses for an item not yet seen on the new build, so posts still get their houses from their deposits. `item-data status` says "full scan: read on this build" or "not read on this build yet", and a chat line at login and after each full scan counts listed items still without data. Saved only after /reload or logout |

Use ours for everything: what is listed now, listing-level behaviour,
whether a price gap is normal or a spike (the hourly floor over the days we
have), and demand (`item_demand`'s units gone). Use forever-ah only when a
question needs history from before our collector started, and ask the user
first. Where our data covers too short a window to judge, say so.

### The user's Auctionator scans

The Auctionator addon scans the auction house in game when the user asks it
to, and keeps the results in its SavedVariables, `Auctionator.lua`, on talos.
`journalator auctionator` (`nix run .#journalator -- auctionator --help`)
reads it:

- `scan-info`: when the file was saved, and per realm the number of items
  and the newest scan day, with how many items were seen that day;
- `prices [--items 10560,9061] [--day latest|today|N|DATE]`: per item, the
  minimum unit price at the last scan that saw it, and the chosen day's units
  available and low and high minimum;
- `history ITEM`: the same, per day, for one item.

What a scan is:

- It is current to the minute it ran, where our collector is up to an hour
  old (Blizzard publishes about hourly).
- It holds only the cheapest unit price and the total units of each item,
  not the listings. A day's low and high are the lowest and highest of the
  minimums that day's scans saw, not a price range of the listings.
- It keeps one entry per item a day, and a scan that doesn't see an item
  leaves that day's entry alone. A copy an earlier scan saw today stays in
  the table after it sold: on 2026-12-05 the Booty Bay table still held
  Infiltrator Boots of the Monkey at 50s from an evening scan, while the
  collector's snapshots showed it gone an hour before the 10:13pm scan. So
  `plan` buys a one-copy pick (gear, recipes, writs) only when the
  collector's latest snapshot of the buy house still lists that exact copy
  at or under its limit; the scan may remove copies, never add one.
- It covers one house: the one the user stood at. Upstream Auctionator keys
  the database by ruleset and the character's faction (`PvP Alliance`), not
  by house, so a scan at Blackwater (116) by an Alliance character lands in
  the same table as one at the Alliance house (110). Our companion addon
  AuctionatorNeutralHouse (`packages/wow-addons/`, in use since 2026-11-29)
  files neutral-house scans under `PvP Neutral` instead; home-manager installs
  it (`modules/desktop/wow/addons.nix`). Check it with
  `nix run .#wow-addons -- companion status` (the user can also untick it in
  game; its chat line on opening an auctioneer shows it is running):
  - installed: `PvP Neutral` is 116 and `PvP Alliance` is 110, but days
    before 2026-11-29 in `PvP Alliance` may mix both houses. Auctionator
    saves the other house's table as CBOR parts; before version 1.15.0 the
    addon wrote neutral scans beside those parts, where Auctionator doesn't
    read them. journalator reads them, and the addon merges them in the next
    time it loads the table (a neutral auctioneer or an item tooltip);
  - not installed: ask the user where they scanned.
- WoW writes SavedVariables only on /reload or logout. Until then the file
  holds the previous save; `scan-info` shows when it was saved.
- Scan day N is the date 2020-01-01 + N days in the game client's time zone.
  Auctionator fixes the day when it loads, so a scan made after midnight
  without a /reload is filed under the day before.
- Gear with a random suffix is kept under `gr:<id>:<n>` as well as under
  the plain item id; `--items <id>` matches both. n is an index into
  Auctionator's suffix list (`Data_Forever/Suffixes.lua`); the output gives
  the suffix name too. Realms saved before Auctionator 358 use
  `gr:<id>:<suffix name>`.

The two complement each other. A fresh scan is the price to buy at right
now, on the house the user is at, so use it for buy-side prices just before
a purchase. Our collector covers every house every hour, with each listing,
so use it for the other house, for history and depth, and for demand.

In game, the item tooltip shows both: AuctionatorNeutralHouse replaces
Auctionator's Auction line with `Auction (Alliance)` and `Auction (Booty
Bay)` from the user's scans, each with a `collector` line beneath it. The
collector lines come from the AuctionatorNeutralHouse_Data addon, which a
user timer on talos (`modules/desktop/wow/addon-data.nix`) rewrites hourly
from the newest 110 and 116 snapshots: the lowest unit price per item, and
"none listed" when the snapshot has none. WoW reads it only at login or
/reload, so its age is the snapshot's age as of the user's last reload.
`nix run .#wow-addons -- collector-data status` shows how fresh the file is.

A buy list goes into the game the same way. `wow-trade plan` writes one (its
name is under [Plan records](#plan-records-and-attribution)); a list made by
hand uses `nix run .#wow-addons -- buy-list FILE.tsv --name "<Type>: <Mon D>,
<HH:MM>"`, e.g. "Recipes: Dec 3, 20:01". Both write the
AuctionatorNeutralHouse_BuyList addon. After a /reload, the first
auctioneer opened turns it into an Auctionator shopping list, once per
list, and deletes the dated lists ("<Type>: <Mon D>, ...") from earlier
days; lists without a date are left alone. Each item is an exact-name
search, capped at the buy limit, and the
quantity is filled in Auctionator's commodity buy dialog. Item tooltips
show the cap and the planned list price. The cap is Auctionator's price
filter, which checks only an item's cheapest listing. Buying more units
goes up the price ladder, so the dialog's price per unit is what to
check.

For bulk work, `nix run .#wow-trade -- sync` copies `s3://wow-ah` (without
`raw/`, which is most of its size) to `~/wow-ah` and `s3://wow-gamedata` to
`~/wow-gamedata`. Then:

```sh
WOWAH_ROOT=~/wow-ah nix run nixpkgs#duckdb -- -init packages/wow-ah/duckdb/wow-ah.sql
```

## Game data

What an item is for (who buys it) comes from game data, not prices. The
WoW Forever MCP serves it next to the auction data, and DuckDB reads it from
`s3://wow-gamedata`.

- **forever-db** (<https://github.com/foreverfraddons/forever-db>) is an open
  database of WoW Forever, rebuilt from the game client and players' addon
  data and published as a GitHub release about daily, sometimes several times
  a day. It covers:
  - items, NPCs (level, rank, spawns per zone map), objects and zones;
  - quests: givers, enders, objectives, rewards, chains;
  - drops: from NPCs, objects and containers, with rates;
  - vendors: which NPC sells what, with price, stack and requirements only
    where an addon recorded them in game (few vendors);
  - recipe items: the spell an item teaches and its profession.
  It has no recipe reagents and no item effects: its `ieff` links an item to
  the spell it casts, but its spell table (`seff`) lacks most buff spells.
  Its licences are mixed (GPL, MIT, CC BY-SA): fine for our private use, not
  for republishing.
- **Item effects** (what an item does) are the tooltip text in the Battle.net
  item record the collector stores (`raw`, `preview_item.spells[].description`):
  the `effects` of `search_items` and `item`, and the DuckDB view
  `item_effects`. Use them, not Classic knowledge: Forever changed many
  items. Every Well Fed food, for one, also adds 5% to experience from kills,
  and some give a profession skill (Rockscale Cod: +12 Fishing) instead of a
  stat.
- **Recipes** come from the Battle.net API through our collector
  (`recipes/` in `s3://wow-ah`, about daily): each recipe's reagents, crafted
  item and quantity. Enchants have no crafted item. Battle.net recipe IDs are
  not spell IDs; a recipe item is linked to its recipe by name within the
  profession (about 97% of recipe items match; the rest are not in
  Battle.net's index).
- **Skill levels:** forever-db's `sla` gives the skill at which a recipe turns
  yellow (`trivial_low`) and grey (`trivial_high`); green is halfway between.
  It does not give the skill needed to learn it (orange), which is usually
  about `trivial_low` − 20. Checked on 2026-12-01 against Wowhead Forever,
  e.g. Runecloth Reagent Bag: `sla` 230/260, Wowhead 215/230/245/260.
  Skill-up chance from yellow to grey is about (grey − skill) / (grey − yellow).
- **Updates:** wow-gamedata (`k8s/manifests/wow-gamedata/README.md`) checks
  for a new release every 15 minutes and keeps every release, raw and as
  Parquet. It switches to a new one only if every table keeps at least 90% of
  the current one's entries; otherwise it keeps the old one and alerts
  (`WowGamedataReleaseRejected`).

The WoW Forever MCP (`k8s/manifests/mcp-wow-forever/README.md`) puts the
sources together:

| Tool | Sources | Gives |
|---|---|---|
| `game_item`, `npc`, `quest`, `zone`, `game_search` | forever-db, recipes | An item's sources (drops, vendors, quest rewards, the recipe that makes it) and uses (recipes, quest objectives); NPCs, quests, zones |
| `crafting_cost` | recipes, the latest snapshot | Reagent cost at a house's lowest prices (and a vendor price where one sells it), against the crafted item's price there after the cut |
| `item_demand` | forever-db, recipes, snapshots | Uses and sources, plus per house the listings now and, over a window, units listed and units gone (an upper bound on sales) |
| `status`, `search_items`, `item`, `snapshots`, `listings`, `item_listings` | the collector's snapshots and item details | Listings and prices |

`search_items` and `item` are Battle.net's item details (vendor sell price,
class, effects); `game_search` and `game_item` are forever-db's.

## Market behaviour

- **Blackwater is thin and volatile.** It has far fewer listings than the
  faction houses, and its asks run several times higher. Of about 2,400 items
  listed on both 110 and 116 on 2026-11-29, about 1,160 were cheap
  (≤ 30s) and more profitable to sell on 116; only about 150 were worth taking
  the other way.
- **Markets get reset.** Someone buys out chosen markets: at 00:26 UTC on
  2026-11-29 many items on 116 jumped 4–8× within one hour (Greater Magic
  Essence 8s to 48s), while others fell 80–99% the same day. Auctions get the
  same treatment: on 2026-11-30 the biggest cross-house gaps on recipes and
  gear were buyout leftovers. Price a commodity from its floor over days, and
  an auction from the prices at which listings left, not from the current
  ask.
- **Vendors do not cap prices.** Buyers pay well over a vendor's price
  rather than walk to it, even when the vendor is in Booty Bay. Measured
  2026-12-12 over partial fills (certain buys) from 2026-11-29 to 12-12,
  against Battle.net's `purchase_price` for items forever-db lists a vendor
  for: on 116 about 740g a day of vendor-sold commodities were bought at or
  over the vendor price (350g of items from reagent and trade-goods
  vendors, 355g from other vendors, 32g from food, drink and general-goods
  vendors). Sly Garrett in Booty Bay sells Dust of Deterioration for 94c,
  and 116 bought 2,741 units at a median 5.7× that; Rune Thread sold at
  1.4×, Hot Spices at 3× (about 11,000 units), Junglevine Wine at 3.2×
  (165 units a day in stacks of 5-20, with no recipe and one quest),
  Enchanted Leather from the Darkmoon Faire at 13×. The bank alt's own
  carries of vendor-sold items (Enchanted Leather, Schematic: Thorium
  Widget, cooking recipes, Darkmoon scrolls) sold far over the vendor price
  too. Even Cheap Beer, 10c at bartenders, sold 2 units at 69s and 1 at 15s
  in the same 13 days. So a vendor is not a reason to drop a carry, and
  `purchase_price` alone is not a vendor (crafted goods carry one too).
  Carry flags vendors and drops none for them ([Arbitrage
  method](#arbitrage-method), Vendors and faction).
- **Faction-only demand stays on the faction house.** For example, Tough
  Condor Meat and Redridge Goulash are for an Alliance-only quest and recipe.
  Blackwater asks for them can be high without anyone buying.
- **Common goods have no weekly cycle.** forever-ah's 14 days on 110
  (2026-11-15 to 11-29, two weekends): the daily median of common cloth,
  ore, dust, essences, leather and herbs was no lower on weekends than
  midweek. Wool was about 5–10% lower, which the 5% cut and the capital tied
  up eat. Buying common goods at the weekend to resell midweek does not pay.
  Weekday effects in our own data need weeks of it; check them with
  [Hourly floor of chosen items](#hourly-floor-of-chosen-items), grouped by
  weekday and hour.
- **A price that falls all day is not a mispricing to flip.** It is either a
  new Forever item finding its price as supply grows, a slide over days or
  weeks (new patterns, recipes and charms on 2026-11-29), or a reset wearing
  off. Buy a dip only where the price held for hours and a few cheap listings
  sit below a wall at the old level, and judge a price against the item's own
  days-long history (its floor before any reset, and its trend), not the last
  few hours.
- **Craftsman's Writs are cheap on faction houses and dear on Blackwater.**
  Sealed writs drop widely and open into a random order. Players turn an
  order in for supply-faction reputation, which unlocks profession recipes,
  and dump the orders they can't fill. On 2026-11-30 most writs left 110 at
  40s–1.5g and 116 at 1–4g, a few a day each (listings that vanished at LONG
  or VERY_LONG time left, so cancels are not ruled out).

## The daily cycle

Measured over 2026-11-29 04:26 to 12-02 01:04 UTC (about three days): every
commodity listed in at least 90% of hourly snapshots (1,320 items on 110, 846
on 116). Each hourly floor is taken relative to the item's median over the 24
hours around it, which removes trends, then averaged over items per hour. The
shape repeats from day to day: the hourly profiles of different days
correlate 0.82–0.88 on 110 and 0.64–0.84 on 116, and the standard error per
hour is about 1%. Hours below are US Pacific (UTC − 8).

| Pacific time | 110 floor | 116 floor | Units listed (both) |
|---|---|---|---|
| 8–11pm | lowest, about 0% | about 0% | highest, +5–12% |
| midnight–4am | +0.5–3% | lowest, about −1% | falling |
| 5–9am | +3–4% | about 0% | lowest, −17 to −24% |
| 9am–3pm | highest, +4–5% | rising to +3–4% | recovering |
| 4–7pm | +1–4% | 0–4% | back to average |

- **Why:** new listings peak in the US evening (about 31,000 an hour on 110
  at 8pm, against 15,000 at 3am) and expire overnight unreposted, while
  buying stays flat on 110 (375–450 partial fills an hour all day). On 116,
  buying runs from about 125 fills an hour at 2–4am to about 195 at 4–7pm.
- **For carries, 110 → 116:** buy on 110 in the US evening, about 5% cheaper
  than midday. Post on 116 in the morning, when about a quarter fewer units
  sit ahead of you, so that your listings are up through the afternoon and
  early evening, when prices and buying peak.
- **The swing is wider for some types:** reagents, elemental, herbs, Consumable
  Other, parts and enchanting materials swing 15–30% over the day; food,
  elixirs, potions, cloth and junk 2–10%.
- **Single items do not cycle reliably.** The median item's floor is about
  1% lower in the evening than at midday, less than the cut. The biggest
  evening–midday gaps are buyouts, mostly in the thin Pacific morning, whose
  floors decay over the next hours as sellers undercut. Selling into such a
  decay pays; buying in the evening to resell at midday on the same house
  does not.

## Effort by item type

How much relisting an item needs depends mostly on its type. No commodity
market on 116 is quiet: every type had more units posted below the floor in a
day than were bought. The types still differ by up to tenfold.

Measured on 116 from 2026-11-30 06:00 to 12-02 00:04 UTC (42 hours), over
every commodity with real buys. The ratio is units in new listings priced
below the previous hour's floor, per day, divided by units really bought
(partial fills) per day. Median per subclass:

| Type | Undercut volume ÷ buys | Median vendor sell |
|---|---|---|
| Explosives | 3.9 | 4.25s |
| Elixirs | 4.3 | 75c |
| Permanent (enchants, shield spikes) | 5.2 | 2.25s |
| Parts | 5.3 | 2.5s |
| Food & Drink | 5.9 | 30c |
| Potions, Bandages, Consumable Other | 7–8 | varies |
| Cooking materials, Metal & Stone | 11–13 | |
| Leather, Cloth, Quest | 14–16 | |
| Herb | 19 | 1s |
| Elemental | 34 | 4s |

110 ranks the types the same way, at similar levels. The ratio overstates
types listed in tiny stacks, whose 1–3 unit listings are mostly bought whole
and so never show a partial fill: counting whole-listing buys, elementals
are about 3–5, not 34, and herbs are inflated the same way.

Single-item auctions on 116 (gear, recipes, bags, pets) mostly expire: in the
same window only 20–35% of listings, by subclass, disappeared at LONG or
VERY_LONG time left, an upper bound on sales. wowfah's data for 24–30 Nov
agrees (recipes 22.5% bought, trade goods 51%, consumables 40%;
<https://wowfah.com/reports/wow-forever-auctions-sold-or-expired>).

So the least work is crafted food and elixirs with a vendor sell price under
about 10c to 1s. They get little undercutting, and relisting them costs next
to nothing. Explosives and parts get little undercutting too, but their
vendor prices make every expiry on 116 cost several silver: at 8h or 24h
listings, they pay only where the margin is wide.

A commodity undercut by a small stack does not need relisting. Buyers take
the cheaper stack first, and then yours is at the front again. Relist only
when the units priced below yours add up to more than a few hours of real
buys. wowfah reports that a partly sold commodity listing refunds the deposit
in proportion to the units sold
(<https://wowfah.com/guides/wow-forever-commodities-and-items>).

## Booty Bay: gold flow and who buys

### How sales were counted

- **Commodities:** a partial fill is a certain buy. A whole listing that
  vanished at LONG or VERY_LONG priced at or below the next hour's floor is a
  buy or a cancel. Listings priced *above* the next floor can't have been
  bought, so their vanish rate is the cancel rate: for herbs 4–8% an hour,
  against 60% an hour at or below the floor, so about 85% of those floor
  vanishes are buys. MEDIUM vanishes are left out (they may be expiries).
- **Auctions:** count a vanish at LONG or VERY_LONG only when the listing was
  the cheapest copy of that item (and suffix), and no cheaper copy appeared
  within 2–6h. The cheapest copy vanishes unreplaced at 4.1% an hour, any
  other copy at 0.44%, so about 90% of what passes is a buy. Without the
  cheapest-copy rule, sellers walking a price down (Flask of the Titans
  recipe 800 → 500 → 666 → 275 → 217g) count as a string of sales. Two or
  more copies of one item and suffix at the identical price that vanish in
  the same snapshot are one seller pulling a batch, never sales: four Mighty
  Armsplints of the Prophet at 55g 28s 46c on 110 (2026-12-06) set a 55g
  gear pick before the gear model left them out (about a quarter of 110's
  strict gear sales were such batches; gear-model README, "Sale labels").
  One seller posting many suffixes of an item at one unusual price is a
  wall, and its vanishes are cancels and reposts: on 110 from 2026-12-10 to
  12-12, Vermilion Bands of 10 suffixes were listed 16 times at exactly 8g
  15s, most gone within the hour with hours left and a new 8g 15s copy up
  soon after, while about 20 copies sold at 3g 88s-4g across the suffixes
  in 48h. Five of the 8g 15s vanishes passed the strict rule and priced the
  Bandit suffix at 7g 36s, so the bargain list offered a 3g 34s copy.
  `sql/gear_sales.sql` marks such a sale `same_seller` (another suffix at
  the same price within 6h, the price ending not round or x.99).
- **Cross-house moves:** a seller clearing a market to post it on another
  house looks like a buy-out. Wool lots of 640–1,000 vanished from 116 and the
  same lot sizes appeared on the Horde house (113) that hour at a higher price.
  Check other houses before calling a sweep demand.
- **Repricing bots:** goods in many small stacks (cooking meats, bulk leather,
  cheap parts, ammo) are cancelled and reposted constantly; take the low end.
  Goods listed one at a time (Refined Deeprock Salt, Delicate Arcanite
  Converter, Arcanite Bar, gems, pets) can't show partial fills; take the
  middle or above.
- **Checked against the user's own auctions** (2026-12-04; little data: one
  seller, 56 items, 2026-11-29 to 12-04). Each single-item posting in
  Journalator was matched to its listing in the collector's snapshots by
  item, price and house within 70 minutes of posting (349 of 366), and its
  true end taken from Journalator: a cancel logged before the next
  snapshot, an expiry at the listing's end, else a sale where the seller
  invoices cover it. 208 listings had a clear end:

  | True end | Listings | Auction rule above (flags, advice, market.sql) | Gear model's strict sale |
  |---|---|---|---|
  | Cancelled | 159 | 0 | 1 of 14 gear listings |
  | Expired | 11 | 0 | 0 of 4 |
  | Sold | 38 | 18 (47%) | 5 of 10 |

  The user's cancels (to reprice) were never counted as sales: they are
  reposted cheaper or at the same price at once, which the cheaper-copy and
  repost tests catch. The rule missed half the real sales: 16 because
  another seller's cheaper copy appeared within 6h after it, 13 because the
  listing sold in its last 2h, at MEDIUM or SHORT (some missed for both).
  So on this sample the market sell chance of single items runs low, not
  high. Other sellers' cancels may look different (cancelled without a
  repost, or moved to another house), and this sample can't test them.
  Rerun the check as the user's listings accumulate before changing the
  rule.

### What was found

Measured on 116 from 2026-11-29 to 12-04, before the raids that open on
2026-12-09: about 30–34k g a day changes hands there, led by levelling gear,
quest goods and profession skill-up materials. 116 does about 15–20% of the
Alliance house's trade in most categories, and its buyers pay a median
1.3–1.8× 110's prices for convenience, the most on cheap goods. Its share is
highest for gear at levels 30–49 and for quests near Booty Bay and
Gadgetzan; raid and PvP consumables and faction-only goods stay on the
faction houses. The category table, the demand model and what should change
once raids open are in
[wow-forever-booty-bay-gold-flow.md](wow-forever-booty-bay-gold-flow.md).

## Gear demand

Gear buyers on our houses look like players using the CheapUpgrades addon:
upgrades for their spec and level, ranked by gain per gold.
`packages/wow-ah/gear-model/` re-implements that scoring for the popular
levelling specs, gives every listed gear item and suffix demand features,
and fits a sell model per house on them. Its README has the data, how a
gear sale is counted, the suffix premiums, what the research found and how
to re-run it after a patch.

So gear flips are a selective trade. Take items with their own history of
sales on the destination, list just under the cheapest, and keep the
deposits small against the net.

### Where the gear money is

Measured on 2026-12-04 over the gear model's window (2026-11-29 to 12-05,
`auctions` in its `work.duckdb`, strict sales):

- Gear sold about 105k gold a day on 110 and 12k on 116. Most of the gold
  is in items over 20g: on 110, 3,456 sales at 20-100g (145k gold) and 692
  over 100g (178k) in five days, against a model built for levelling
  players with CheapUpgrades' 50g cap.
- 1,978 of 116's sales were of an item and suffix listed on 110 at 60% of
  the sale price or less, worth about 1,800g a day of net to whoever
  carried them in hindsight. Finding the gap is easy; knowing which copies
  will sell is the work.
- A simple rule, replayed every 4h from 12-01 20:00 to 12-04 04:00 UTC with
  only the data known at each time: 3+ strict sales of the exact key in the
  72h before on the selling house, list at their 25th percentile capped 1c
  under the cheapest copy there, buy the cheapest copy if it costs at most
  70% of that and nets 35s, count it sold if a strict sale of the key at or
  above the list price came within 24h, else lose three 8h deposits:

  | Route | Kind | Deposits | Opportunities (items) | Sold in 24h | Return after deposits |
  |---|---|---|---|---|---|
  | 110→116 | plain | 3 deposits ≤ half the net | 267 (50) | 48% | +25% |
  | 110→116 | plain | over that | 863 (162) | 63% | −1% |
  | 116→110 | plain | low | 84 (41) | 67% | +46% |
  | 116→110 | suffixed | low | 327 (198) | 39% | +21% |
  | 110→110 | suffixed | low | 677 (446) | 26% | +7% |
  | 116→116 | plain | high | 34 | 38% | −43% |

  The deposit rule separates the winners on 110→116 though the
  high-deposit items sold more often: Blackwater's 8h deposit is the whole
  vendor price. 116→110 pays a 5% cut and a 20% deposit; `plan` takes it since
  2026-12-04. Suffixed 110→116 almost never has 3 sales of one suffix.
- Buying gear under its vendor price to vendor it is taken by bots: 55,510
  such listings on 110 in five days, 47g of margin in all.
- Buyers split by quality more than level: rares and epics requiring
  level 45+ (Devilsaur, Lightforge, Shadowcraft) sold at a 10-18g median,
  greens of level 50+ at 1-5g like levelling gear. Both sides returned
  about 25% in the replay, but a losing trade cost 3g55s on the first and
  32s on the second, which is why high-end gear is its own method.

These are ceilings more than forecasts: one overlapping week, a strict
sale is a proxy that can hold cancels, and the replay assumes our copy
stays the cheapest for the whole 24h.

An unsold gear copy relists after each expiry at a discount off its
expected sale price ([In-game advice](#in-game-advice)): a first price
above the sales is the user's call when the asks are high or nothing is
listed, but the relists don't depend on it.

### How gear picks are made

`wow-trade plan`'s gear screen runs the model on refreshed inputs (reusing
its output while under an hour old) and applies these rules to its
candidates, for two methods: **highend** (every epic, and rares or items of
unknown quality requiring level 45+, or item level 50+ when they require no
level, as engineering items; disabled since 2026-12-05) and **gear** (the
rest). The rules, and why:

- **No grey items** (the user's rule, 2026-12-06). Poor-quality gear is
  vendor trash and starter gear; its few high sales are one-offs, not
  demand. The bargain screen already left greys out; on 2026-12-06 the gear
  screen picked Apprentice's Pants (grey) at 25s to relist on 110 at 74s.
- **No white items** (the user's rule, 2026-12-08), in the gear screen and
  the bargain table. White gear is mostly merchant stock, so its price can't
  hold over the vendor's, and stock from the other faction's merchants is
  carried over through Booty Bay by any reseller. Buckled Harness, sold for
  14s 22c by two Horde vendors (Thunder Bluff, Orgrimmar), first appeared on
  110 on 2026-12-03 at 100g and was walked down to 2g 89s by 12-08, its
  vanishes mostly reposts and same-price batches; the screen picked it to
  buy at Booty Bay and list on 110 at 4g. Battered Leather Harness (six
  Horde merchants, 3s 77c) held 2-3g on 110 while copies listed there rose
  from about 3 to 11-13 and Booty Bay's new copies from 3-7 to 40-51 a day.
  What white gear gives up: the bank alt's 3 white lots from 12-03 to 12-08
  made about 51s in all (green: 276 lots, 139g), and 19 of 661 gear and
  bargain picks were white, at 80s-4g.

- **The sell chance comes from the deep sell model, recalibrated on
  candidates.** p per listing is its chance of a sale within 8h at the list
  price (`packages/wow-ah/gear-model/nn/dnnsell.py`; the gear-model README,
  "Sale labels" and "Peer price"), scaled to the interval; the user's own
  sell-through replaces it when it counts. The model is a network trained on
  every gear listing on both houses, labelled with the chance each was sold
  within 8h, on price, levels, quality, slot, competition, the demand
  features, the key's, item's and other house's expected 8h sales and
  listings, and the peer price, with learned embeddings of the item, its
  suffix, slot, type, quality and level band (the item's own id hidden 80%
  of the time in training, so it judges an item as gear of its kind). It
  was chosen on 2026-12-06: AUC 0.884 on 110 and 0.843 on 116 on held-out
  listings against XGBoost's 0.876 and 0.827, and the best or tied sell
  model in the 8h replay. Its p is then recalibrated on the screen's own
  candidates of the last 24h, replayed every 4h and settled on whether their
  first 8h listing would have sold, by route and list price ÷ median sale. A
  candidate needs that p at or above its break-even. The network and the
  price network start each run from the last run's weights and fine-tune on
  the window; they train fresh after a code change, when the market moves
  (validation skill over 10% under what it was), after 7 days, or with
  `plan --gear-fresh` (gear-model README, "Warm starts").
  `WOW_TRADE_GEAR_SELL=xgb` uses the XGBoost sell model instead (`nn/xgbsell.py`),
  `market` the key's own 8h sales ÷ new listings, times the share of sales
  that look real, capped at 60%. The gear screen marks p's source `dnn`,
  `xgb` or `market`.
- **Why the recalibration** (measured 2026-12-06: the screen replayed every
  8h from 12-02 to 12-06 on collector data, XGBoost retrained daily, each
  candidate settled on the sales that followed, 11 rounds and 18.6k
  candidates scored walk-forward). Candidates are chosen for a gap between
  the cheapest copy and past sale prices, which ordinary listings rarely
  show, so both raw rules are too sure on them. The top eighth of
  candidates by the own record said 44% per 8h listing and 12% sold (AUC
  0.55 over all candidates); by raw XGBoost 34% and 14% (AUC 0.60); by
  recalibrated XGBoost 22% and 19% (AUC 0.66). Recalibrated on 24h of
  candidates it does as well as on all earlier ones. Picking at the p25
  list price over 24h with the deposit rule, the own record made 469 picks
  and lost 362g (−51% per gold-day, unsold copies at vendor); raw XGBoost
  473 picks, −87g (−20%); recalibrated XGBoost 269 picks, −45g (−22%),
  the least gold lost and held. Every rule loses in that strict replay and
  gains only if unsold copies are kept at cost (deploy research,
  2026-12-06).
- **On ordinary listings XGBoost is the better model** (2026-12-05, four
  test days from 12-02 to 12-05, each trained only on the days before): on 116's
  cheapest copies of keys with 3+ sales, its AUC was 0.73-0.77 against
  0.65-0.70 for the own record and 0.69-0.71 for the logistic model; the
  own record was overconfident at the top (its top tenth said 38%, 22%
  sold; XGBoost's said 37%, 34% sold). Replaying 110→116 carries over those
  days (the 116 listings that cleared the gear rules, one per key per 4h,
  7% sold within 8h), picks by the own record expected 27% and sold 8%
  (69g realised); calibrated XGBoost picks expected 14% and sold 10%
  (293g), better than the own record in 95% of resamples by item. An MLP
  with item embeddings on a GPU tied XGBoost and was not adopted.
- **The list price is judged against similar gear, twice.** Each candidate has a
  peer price: what the item's other suffixes, or failing enough of them
  gear of the same slot, type, quality, level band (and suffix), sold for,
  with the key's own sales weighed in by their number and one-off sales
  far above the group left out (gear-model README, "Peer price"). A pick
  listed above 1.25× it is dropped. In the 8h replay of 12-02 to 12-05
  (unsold copies at vendor, sales as chances: gear-model README, "Sale
  labels") the screen lost 15% per gold-day at 24h with no limit; at 1.25×
  it made +15% at 24h and +29% at 48h, the tightest limit tried and the
  best at both. It also has a network price (`nn/pricenet.py`): what a
  network trained on likely sales prices it at from its stats (suffix
  included), levels and the specs that want it, with the key's own sales
  weighed in by their number; on held-out sales it was the closest
  estimate, most of all for items with few or no sales (gear-model README,
  "Price network"). A pick listed above 1.25× it is dropped too; with both
  limits the deep model made +88g at 24h and +135g at 48h in the replay.
  The evidence column shows both prices and which group set the peer price.
- **Expected profit over the selling horizon**, as carries: the chance to
  sell within the horizon's listings (3 at 8h) × net, less the deposits of
  the listings expected to expire; at least 10% of buy plus deposit.
- **Deposits:** the horizon's deposits (listings × deposit) may be at most
  half the net ([Where the gear money is](#where-the-gear-money-is)).
- **The buy limit** is the most that still clears the 35s net, the deposit
  rule, a 10% ROI and the 10% expected return.
- **Routes:** 110 → 116 (the item's 116 sales, 3+), 110 → 110 resale and
  116 → 110 (bought at Booty Bay, its 110 sales, 5+ real ones, bought at
  70% of the list price or less, listed 1c under 110's cheapest copy). A
  116 → 110 buy goes on a second shopping list, "<plan name> (Booty Bay)".
- **The loop, with one flight** (the user's choice, 2026-12-04; the hearth
  covers the other direction once an hour): in Booty Bay, mailbox and
  relists, then hearth; in Stormwind, mailbox, scan, `/reload`, plan, buy
  the Stormwind list and post what lists on 110 (the Booty Bay gear of the
  last loop too), then fly; in Booty Bay, post the carries and buy the
  "(Booty Bay)" list on its caps. No plan runs at Booty Bay (the user's
  rule, 2026-12-14): the hourly advice already prices the relists at login
  (In-game advice, Step-down, lapsed listings), and the "(Booty Bay)" list
  is the last Stormwind plan's. A plan covers the house the user is at
  (`plan --at`, by default the bank alt's last auctioneer visit), so one
  run at Booty Bay buys only the 116 → 110 gear: it rewrites the "(Booty
  Bay)" list from fresh prices and refreshes the advice. The Booty Bay list
  then waits up to a loop; on 2026-12-14 it had made 3.6% of realised
  profit since 12-03 (70.6g of 1,959g; `journalator ledger` joined to the
  plan records), and its cost is to be measured on 2026-12-21
  (nix-g01HJ.15). No plan needs a scan (the user's rule, 2026-12-14): buy
  prices come from the collector (under an hour old), or a house's
  Auctionator table when it is newer (carry, recipes) or saved within 30
  minutes (gear), and the plan bar buys only units and copies at or under
  each line's limit. The caps stop any overpaying; a pick gone above its
  cap is skipped and the gold stays cash. The bar goes
  from the bargains to the plan on its own only while the plan is under 15
  minutes old; an older one opens from its "Buy list" button. In past plans the scan dropped
  1-5 lines of 17-98 (scratch reports of 2026-12-04 to 12-13). The user
  still scans at the Stormwind auctioneer, for the bargain list, and that
  scan starts the plan: on talos `wow-trade autoplan` runs after every game
  save and, when the bank alt has scanned 110 since the plan it last
  wrote (and under 30 minutes ago), writes the plan at 110 with its report
  beside the record (`modules/desktop/wow/auto-plan.nix`; idle CPU and IO
  priority beside the game). Every other save rewrites the advice, so
  whatever was bought since the plan is priced at the next `/reload`. So
  at Stormwind: mailbox, auctioneer, scan, `/reload`; buy the bargains
  while the plan is written (about 15s, the gear model rerun hourly by the
  bargain-table timer); `/reload` at the "WoW plan written" notification
  (the bargains bought by then are priced); buy the list; `/reload` to
  price the rest, and list. A Booty Bay buy waits one
  interval before its first listing, so the plan ranks it per gold over
  that time too (`WaitH`: at 8h, three quarters of its expected profit per
  gold).
- **The click-worth minimum per sale** ([Allocation](#allocation)); and
  no item over 8% of the bankroll (the item cap), so a 30g high-end piece
  waits for a bigger bankroll.
- **Enough real sales of the exact key:** 3 on 116 for a 110 → 116 carry
  (the model's own minimum), 5 on 110 for a resale there.
- **Check the buy price against a fresh scan.** On 2026-12-03, about an
  hour after the model ran, 4 of its 7 picks had moved. Horizon Choker's
  1g55s copy had sold, leaving 4g38s (7g38s at the user's scan). Three
  suffixed picks (Feral Harness of the Monkey, Robust Tunic of the Tiger,
  Ritual Leggings of the Eagle) had cheap copies on 110, but those copies
  were other suffixes. The wanted suffix cost 1g67s, 2g30s and 92s, against
  model buys of 88s, 50s and 20s.
- **The buy list's exact-name search handles suffixes correctly.** It
  searches the base name, and the cap hides the item while its cheapest
  copy of the wanted suffix is above the cap. So "not on the shopping list"
  means "not available at the price".
- **The logistic model's sell chance is optimistic** (shown as "model p"
  in the evidence). For Lei of Lilies it predicted 56% per 8h, where the
  item's own history on 116 was 25%.

### Experiment log

The first gear trades, with the model's prediction per 8h listing on the
destination and the 8h deposit the game charged on 116. Plan records tag
every gear buy a plan makes; read the outcome of those (the last row
included) with `journalator ledger`, whose `--plans` defaults to the plan
records, rather than adding rows here.

| Listed (UTC) | Item | Route | Bought at | Listed at | 8h deposit | Predicted sell / 8h | Break-even | Net if sold | Outcome |
|---|---|---|---|---|---|---|---|---|---|
| 2026-12-03 06:18 | Shadoweave Robe | 110→116 | 1g33s | 4g30s90c | 57s38c | not scored (picked by hand from vanish prices) | 20% | 2g33s | sold 14:23 (8h05m); net 2g33s27c, as predicted |
| 2026-12-03 07:02 | Scarlet Gauntlets | 110→116 | 3g00s | 7g54s | 34s03c | 26% | 9% | 3g41s | expired unsold after 8h (mail collected 2026-12-04 00:58; lost 34s03c); relisted on 116 at 10g00s |
| 2026-12-03 07:02 | Lei of Lilies | 110→116 | 6g70s | 11g10s | 1g30s | 56% (own history 25%) | 32% | 2g74s | expired unsold after 8h (mail collected 2026-12-04 00:58; lost 1g30s); held |
| 2026-12-03 07:03 | Blue Suede Shoes | 110→116 | 96s79c | 2g45s | 96s65c | 14% | 46% | 1g11s | sold 14:23 (7h20m); net 1g11s46c, as predicted, despite the 14% forecast |
| 2026-12-03 07:04 | Minor Recombobulator | 110→116 | 69s98c | 1g50s | 6s | about 25% | 9% | 58s | expired unsold after 8h (mail collected 2026-12-04 00:58; lost 6s); 4 listed under it at 1g43s by then |
| 2026-12-04 17:40 | Selenium Chain of the Boar | 110→116 | 99s | 3g29s (plan said 2g79s08c, the 25th percentile; the user took about the median, 3g27s) | 52s82c | 41% at 2g79s (model; sales pooled over 8 suffixes, none listed on 116) | 23% at 3g29s | 1g81s | pending |

## Recipes, pets and bags

Recipes sell steadily on both houses (on 110 about 15.7k g a day; on 116
about 2.6k), and 116 pays a median 2–5× 110's sale price for the same recipe.
The user's own recipe posts sold 0 of 34 because they were priced above
what the item sold for on 116, or the item hardly sold there: Pattern:
Mender's Leather Shoes was posted at 1.9–4.9g where 116's 3 sales went at a
median 1g; Prairie Wolf Pup Carrier at 4.2–5.7g against a 2g median;
Recipe: Redridge Goulash (an Alliance recipe) at 44s against 30s.

`wow-trade plan`'s recipes screen applies this rule. It counts a sale as the cheapest copy
vanishing at LONG or VERY_LONG time left with no cheaper copy within 6h, at
most one per item per hour, and leaves out repost-like sales (another copy
at a price outside ±15% with the same price ending within 6h).

A rule that worked, backtested with a split at 2026-12-01 20:00 UTC:

- take items with at least 8 cheapest-copy sales on 116 in the ~60h before,
  on 2+ days;
- buy the cheapest copy on 110 (at most 10g); list on 116 at the median of
  those sales;
- require net (list × 0.85 − buy) ≥ 50s, and the 8h deposit ≤ a third of
  it. The live rule takes the click-worth minimum
  ([Allocation](#allocation)) in place of 50s.

15 items qualified. 9 sold within 24h and 11 within 48h, at or above 95% of
the list price: 13.7g net on 23.7g invested, less 3.5g of deposits lost on
8h listings, 43% over 48h. A looser rule (3+ sales) picked 55 items and
returned 6%: thin recipes rarely sell twice. Each pick is one unit; the next
unit of the same recipe waits for the next buyer.

The live rule also skips a buy into a reset on 110 (carry's jump rule,
`JumpRatio`): a recipe, bag or writ whose cheapest copy there is over 1.35x
its earlier daily floor (each day's median hourly floor over the 7 days, the
last 24h left out) is not bought. Pets are left out of the rule, as every
species shares one item id. On 2026-12-08 Schematic: Thorium Shells was
bought on 110 at 5g 50s, after its floor there went from 1g 60s-2g (every
day of Dec 2-6) to 4g 50s; the day the rule went in it dropped four more.

An unsold recipe follows the same step-down as gear
([In-game advice](#in-game-advice)).

### Craftsman's Writs

The recipes screen also takes Craftsman's Writs (forever-db class 0,
subclass 8, named "Craftsman's Writ: …"), on the same rule but with 5 sale
hours on 2+ days in place of 8 (`RecipeMinSalesWrit`). A writ starts a
level-60 quest and has no drop or vendor source in forever-db; its vendor
sell price is 1c, so relisting on 116 costs nothing.

Writs cost gold little and labour a lot: they sell slowly and each one is
relisted by hand. So at most 6 are held or listed at once (the user's rule,
2026-12-05; `RecipeMaxWrits`): the screen counts the writs the bank alt
holds or has listed and keeps the best writ picks by expected profit per
gold up to the cap, dropping the rest as "writ cap".

Measured on 2026-12-04 (replay every 8h from 11-30 20:00 to 12-04 04:00
UTC, sales known only up to the decision, a sale counted as above): about
40 writs sold 5-21 times each on 116 at 2-4× 110's floor (Azure Silk Hood
2g against 45s, Quickdraw Quiver 79s against 22s). With 5+ sales on 2+
days, listed at the median, 75 writ picks returned +20.9g, 55% on the
buys, 49% sold within 24h; an average pick cost about 50s and netted 82s.
No writ dominated (the top 8 made about half). The 8-sale minimum would
have cut writ picks about fivefold. Expect less live: other sellers will
undercut a 2-4× gap, and demand depends on the level-60 quests a patch
can change.

### Ideas tested and dropped

Replayed on 2026-12-04 over the week's data (decisions every 4-8h, only
data known at each decision, sales from partial fills or the strict auction
rule), so they need not be tested again on this data:

- **Other single-item auctions 110 ↔ 116** (enchanting rods and oils, ammo
  pouches and quivers, engineering devices, Salt Shaker, Document Box,
  keys). Counted from real sales rather than vanished listings, the gaps
  mostly fall under 35s or below 110's floor: Truesilver Rod nets about 27s
  and lost 60s in the replay; pouches, quivers, Field Repair Bot and
  Salt Shaker sell on 116 at or under 110's floor. 116 → 110: under 7g in
  all. Darkmoon cards and decks (50-150g) are over the item cap.
- **Reverse carry (commodities 116 → 110).** A snapshot showed 48 items 25%
  cheaper on 116 (Yellow Power Crystal 18s50c against 66s), but 110's
  latest floors were spikes: over the 24h before, Yellow Power Crystal's
  110 floor ran 4s-66s (median 5s40c). With carry's rules reversed it made
  +3.5g over nine 8h decisions on a 15g cap, mostly from Winterfall
  Firewater and Green Power Crystal; the spread flips direction within days
  (Green Power Crystal: 53h open one way, 47h the other). Worth at most a
  small experiment later.
- **Same-house commodity flips** (buy under the 48h median floor, relist on
  the same house). Three quarters of the cheap floors were still low 24h
  later (the price had fallen), and where it recovered, about half the
  cheap units were bought within the hour, so what remains at an 8h check
  is mostly falling markets. Buying at 0.86 × the settled price lost about
  6% per decision on 110 and 9% on 116; buying only stray units in front of
  a holding floor on 110 made about 0.5-1g a day, half of it on items that
  pay more carried to 116.
- **High-end gear bought under its sales median** (resold on 110, or
  carried from 116; measured 2026-12-08 on the gear model's `auctions`
  table, 2026-12-04 to 12-09, strict sales and its sale labels). The
  market is large: on 110, 626 strict sales of level-55+ epics (242k g,
  median 290g, 33 keys), 1,162 of level 40-54 epics (125k g, median 61g)
  and 1,275 of level-55+ rares (87k g, median 36g) in five days. Copies
  well under a key's recent sales are listed often: from 12-05 to 12-09,
  423 new listings on 110 were at or under 0.7 × the median of the key's
  strict sales in the 72h before (about 29k g; 55 at or under 0.5 ×). But
  few sold: the sale labels say 15-17% of them did,
  against 9% of listings over 0.85 ×, and most ended at SHORT or MEDIUM time
  left (expired, not sniped). A few sales of a dear item overstate its
  value: Staff of Hale Magefire had a 30g median on 6 sales while one
  seller relisted it at 17-20g for days without a sale, and its peer price
  is 17g 10s; The Needler's median was 18g 70s, its peer price 8g 60s.
  So the sales median is no buy signal here. The bargain table already
  prices these keys by their peer price (60 epic and 58 rare high-end keys
  on 110 → 110 on 2026-12-08) and lists copies at half of it. On 116 no
  copy of those keys was under 0.7 × 110's median in nine 8h snapshots
  (250 of 263 were over it). The gear model's levelling-only candidates
  (`--max-price` 50g, CheapUpgrades' top picks) are why the highend method
  saw only 16 candidates on 2026-12-08, 15 of them routed to 116.
- **Day-to-day and intraday moves on 110** (price-taking, bought and
  sold on 110; measured 2026-12-08 over 2026-11-29 to 12-09, 8h checks at
  6am, 2pm and 10pm Pacific, exits on partial fills only, cut and deposits
  paid). Buying every floor and holding 24h lost 11.6% (about 2,000g a
  check). After a day's 15-30% fall the floor rebounds about 3% the next
  day, under the cut; buying at 0.7-0.8x the floor of a day before and
  selling within 24h made +0.5% to +0.9% on 86-203g a check, the best of 12
  threshold cells and not stable across the two halves, and lost 6-8% held
  48-72h. Momentum and category trends lost 11-16%, buying after a dump
  (788 events; the floor came back to 0.93-0.95x, and little cheap volume
  was left by the next check) 5-13%, an evening buy for a midday sale 5-10%
  in every category. Elixirs, potions and herbs stepped up 15-33% twice
  (11-30/12-01 and 12-07/08, before the raids); no rule on past prices
  caught either.
- **Resets** (clearing a market's cheap supply and relisting higher;
  measured 2026-12-08 by three separate replays over 2026-11-29 to 12-09,
  walk-forward at 8h checks, the 48g item cap, cut and deposits, sales
  only to real buys while our units are the cheapest). Other sellers reset
  often (860-1,396 events on 110 and 340-494 on 116, depending on the jump
  threshold, cross-house moves left out; a median reset cleared 3.5-5g and
  raised the floor 3.3-6x), and they mostly don't win: another seller
  undercuts within about an hour, the floor is back to 1.1-1.3x the old
  level within 24h, and the units posted at the reset price sold 1-9%
  within 72h. Their profit is +10-40% only if every later high buy is
  theirs and leftovers keep the later floor, and negative at vendor. Our
  best screened rule on 110 (cheap consumables, supply under about 0.4
  days of real buys, cleared to 1.5x the floor) deployed 18-43g a check at
  +7-10% with leftovers at the later floor and -16% to -33% at vendor, its
  edge falling from +11-14% to +2-5% between the two halves; a screen from
  each market's supply ladder and demand curve passed 1-2% of markets and
  deployed 4-20g a check (116 auctions lost 56g, mostly recipe deposits);
  unscreened, every target from 1.2x to 3x lost 41-52% on 110 and 85-112%
  on 116, and the broad rules that deploy about 100g a check lost 2-10%
  per 24h. The sellers bought out are the ones who gain: selling held
  stock into a reset's decay pays, and the 1.35x jump guard stays.
- **Buying commodity dips under the 48h median** (classicwowforever.com's
  "price drops" signal; measured 2026-12-09 on 160 trade goods, 2026-11-30
  to 12-09). Their method reproduces on our data: on 110, 58 dips of 15%+
  under the 48h median (33 items) were above cost after the cut at 24h 56%
  of the time against 31% in an ordinary hour, +8.3% by their scoring. It
  assumes the whole post sells at the median, weighs every dip equally and
  pays no deposits. Scored with fills only against measured buys while our
  units are cheapest, the cut, deposits and leftovers at the later floor
  less 10%, every variant loses: relisting on 110 at the floor about -5%
  (the floor is still the dip), at the median -7% gold-weighted (about 60%
  of units sell in 24h), on 116 -15% to -71% (deposits on trade goods are
  20-80% of cost). Dips in goods worth 5g+ keep falling (-14%), so
  gold-weighting alone turns +2.3% into -1.3%. Late November and early
  December come out the same.
- **Carries from 116 to 110** (the carry rules run in reverse: buy on
  116's book, sell at 110's 24h floor, sized to 30% of 110's buys, 72h
  hold; measured 2026-12-09 over 2026-11-29 to 12-09). At 8h checks: 3.7
  picks and 13g a day, 2.9g a day realised with every unit sold, about
  1.5g a day allowing for the 43% of gaps still there an hour later. The
  gaps are one-off cheap posts on a house that usually runs about 1.24x
  over 110 (68 of 91 items passed on one day; median gap 1 hour); only Blue
  Pearl recurred. The reversed recipes screen made about 1g a day, pets and
  writs lost.
- **Buying raid reagents on a rising trend** (measured 2026-12-10 over
  2026-11-29 to 12-10 04:53 UTC, walk-forward at 8h checks from 12-03).
  The set is the 151 items that level-55+ rare and epic crafted gear, the
  top enchants, raid flasks, elixirs, potions and food, oils, stones and
  armour kits use, directly or through an intermediate (Arcanite Bar from
  Arcane Crystal, the flasks from Black Lotus, Cured Rugged Hide from
  Refined Deeprock Salt); 123 once vendor-sold items are left out. Rules:
  every item; the 24h median floor 10% or 20% over its median 3-4 days
  before; real buys in the last 48h 30% over the 48h before; both; and
  the fallers. Bought on 110 by walking its listings, sized to 30% of the
  sell house's real buys a day, then listed at the floor every 8h
  (deposits paid) on 110 or 116, either at once for 24-72h or after
  holding 24-72h, selling half the real buys in hours when the floor was
  at or over our price, leftovers at the later floor less the cut and
  10%. Every variant on 110 lost 5-18%: the best, holding 72h after a 20%
  rise, -5.3% on 9 decisions. On 116 all lost 2-50% but one rule whose
  whole profit was Light Feather (2c to 15-20c on thousands of units).
  The signal fires after the step: Black Lotus (10g to 16-17g on 12-01
  to 12-03, flat after), the flasks and Dark Iron Bar lost what the
  steady climbers Living Essence (1g to 7g) and Pristine Scale (20s to
  90s) made. Raid herbs rose 60-130% over the period (Blindweed,
  Gromsblood, Wintersbite, Arthas' Tears) in steps no rule on past
  prices caught, as with the elixirs above. Supply tells the two apart:
  the climbers' listings fell (Living Essence 520 to 238 units, Pristine
  Scale 1,272 to 852) while the stalled ones' grew (Black Lotus 250 to
  752, Dark Iron Bar 458 to 1,094). A rise of 15%+ over two days with
  listings up lost 7-19% on 110 at every horizon; daily medians up two
  days running, 15%+ in all, with listings down, held 120h and sold on
  110, made +25% (254g on 1,010g), but over only 6 decisions (12-02 to
  12-04, none left to test it on) and mostly from Living Essence,
  Blindweed and Pristine Scale; held 24-72h it lost 4-11%.
  Crafting margins don't lead these inputs either (2026-12-10, daily
  110 medians, output × 0.95 less the reagents, every recipe whose output
  and reagents are listed on 110): across 1,274-1,560 input-days the input's
  price change over the next 1-3 days was the same whatever its best
  recipe's margin. Where crafting is open to anyone the pipeline is in
  step: the flasks made 1-4g a craft while Black Lotus went from 10g to
  16g, and the elixirs and potions on Blindweed and Gromsblood made 0-0.7g.
  Where it is gated the margin persists without moving the input:
  Transmute: Arcanite made 19-22g a craft every day (a cooldown), Mantle
  of the Timbermaw 33-83g (a reputation recipe) while Living Essence rose
  sixfold. Enchants sell as a service, not on the auction house, so their
  demand for shards and essences is not seen.
- **Trading along crafting chains without crafting** (measured 2026-12-10
  over 2026-11-29 to 12-10, walk-forward at 8h checks, buys walked
  through the listings, deposits, the cut, sales only to real buys,
  leftovers at the later floor less the cut and 10%). Three ideas, all
  losing:
  - Crafted commodities priced under their cheapest recipe's input cost
    (inputs at their 24h median floor, or a vendor price). Daily medians
    suggest a pull toward cost (on 110, outputs 10%+ under cost and near
    their own 3-day median rose a median 17% over 3 days, against 8% at
    cost and -1% over it, in both halves), but it can't be taken: listed
    at the input cost, 25-40% sold within 72-120h, and the rules lost
    21-46% on 110 (every crafted output bought: -17%). Listed at the floor
    each check instead, a copy sells at once when the price holds or
    rises and is relisted lower when it falls, so the realised price was
    6% under cost though floors rose 3% in 24h and 10% in 72h on average.
    On 116 every variant lost 40-80%, mostly deposits.
  - An input-cost jump (10%+ in a day) with the output flat: on 110 the
    output's next 3 days were no better than with flat input costs (median
    +14% on 19 cases against +8% on 107, both in a rising week).
  - Raid recipe items (plans, patterns and recipes for the gear, enchants
    and consumables above) carried 110 to 116 with the recipes screen's
    sale rule, the 10g cap lifted: -4% to -47% at every setting; over 10g,
    0-50% sold. 116's 1.5-2.5x premium on these (Sageblade plans 55g
    against 100g, Lionheart Helm 220g against 400g) rests on 3-9 sales a
    week, and most of the big plans never had 2 sales on 2 days.

Which rules leave the bankroll idle (measured 2026-12-09 on the 07:20 UTC
dry run at 8h, by loosening one rule at a time in a copy of wow-trade): the
screens find little, not the rules. 245g was deployable and the plan spent
34g; every pick at full size came to about 70g. Carry sizing is the one
binding rule (29 profitable items sat at the 30% cap): 50% of the buys
would add 111g and 32g expected, 75% 200g and 64g, a 72h horizon 205g and
81g over 72h. Over half of that extra goes to items with under 10 own sales
or to over 3 days of stock at our own rate, so those are upper bounds;
carry lots at 30% sold 98-99% within 72h. The item cap at 12% adds one 34g
item, removing the 35s and 1.5s minimums 23g (+9g, 62 more posts), the
posting rule, peer check and gear price limit under 10g each. Sizing stayed
at 30% (the user's call, 2026-12-09) until the trial at 45% from 2026-12-13
([Allocation](#allocation), Sizing).

After the raids opened, on 2026-12-13, the bankroll was again mostly idle
(560g deployable, plans spending 10-15g), and the other ways to use it were
replayed on the collector's data and the bank alt's ledger (each with only
the data known at each decision):

- **Reverse carry (116 → 110), again.** Carry's rules mirrored, 21 checks
  every 8h from 12-06 to 12-12: 15 picks (6.1g a check), and those with
  72h to sell lost 66% with leftovers at 0. Twelve of the 15 were a single
  116 listing far under 116's own 7-day floor that lasted 1-11 hours;
  over 12-05 to 12-12, 6 commodities were lastingly cheaper on 116 by the
  cut and margins, against 499 the other way. Mooncloth (one unit at 50g)
  never sold on 110 at 59g. A Booty Bay alert for such strays would be
  worth a few gold a day.
- **Same-house commodity flips, again** (12-05 to 12-12, hourly). Units
  at 65% or 80% of the usual floor lost on both houses: at 80% on 110,
  2,795g of 3,723g bought went into items whose floor never came back
  (Nexus Crystal, Essence of Water). At 50% on 116 with 72h to sell,
  +29g on 84g in a week by one way of counting sales and a loss by the
  other.
- **Crafting** (12-05 to 12-13). Summed over every recipe that passed, a
  leatherworker would make about 107g a day on 390g of reagents, but
  nearly every recipe needs a pattern that drops rarely and skill 260-320;
  from trainers alone a profession makes 4-12g a day. Crafted goods fell
  20-45% on 110 from 12-08 to 12-12 (Mongoose Boots 95 → 70g, Mooncloth
  60 → 39g). The cooldown crafts (Mooncloth, Transmute: Arcanite) still
  make about 16g a day on 4g of reagents for one Tailoring and Alchemy
  character; they absorb no gold.
- **High-end gear on 110 at the peer price** (12-09 to 12-13). Level-55+
  epics went from about 48k to 67k g a day on 110 (60 keys, median 300g,
  over the item cap); 40-54 epics stayed at about 25k and 55+ rares at
  17k. Sales run 0.94-1.06x the peer price at the median, and only 2-11%
  are at or under 0.7x it. Of 4,404 new listings at or under 0.7x, 49
  cleared the margin rules, since 99% had another copy at the same price.
  Bought at 0.7x and listed 1c under the next copy: 22 buys, 82% sold
  within 48h, +44% if unsold copies are held and +26% if vendored, about
  108g deployed a day; an unsold epic vendored lost 80-104g. The bargain
  lists since 12-09 had 1 high-end line in 661: at half the peer price
  the cap rarely fires on these keys. Raising the bargain cap to 0.6-0.7x
  for high-end keys only, with no other copy under the list price, is to
  be measured again after another week of raid data.
- **Recipes sold on 110** (12-05 to 12-11, every 8h). Bought at Booty Bay
  for 110 (the live rule reversed, 8+ sales): 17 units, 71% sold within
  48h, +13g on 57g, +0.7g of it from 12-09. Resold on 110 (the cheapest
  copy at 0.8x the sales median or under): 14 units, +15g on 46g, 10g of
  it one Schematic: SAF-T Tube bought while its sales climbed, and -0.3g
  from 12-09. Copies at 0.7x the median or under come up 2% of the time,
  mostly in falling markets. No pick overlapped the 110 → 116 recipes.

## Crafting

There is no crafts method: the user has no crafting professions. What
the chains pay goes to crafters, where crafting is gated; where anyone
can craft, outputs and inputs move together (Ideas tested and dropped,
'Buying raid reagents on a rising trend' and 'Trading along crafting
chains').

What a profession would earn, measured 2026-12-10 on 110 (inputs at the
7-9 Dec median floors or a vendor price; gear at the gear model's
sale-chance-weighted price and expected sales a day over 5-9 Dec;
commodities at their floor and real buys over 3-9 Dec). Cooldowns are
forever-db's spell data: Mooncloth 95h, at a moonwell; Transmute: Arcanite
and Legionite 47h, Undeath to Water 23h, on the shared transmute cooldown.

| Craft | Profession | Mats | Sells | Margin | Sold a day on 110 | Gated by |
|---|---|---|---|---|---|---|
| Mooncloth | Tailoring | 1.44g | 54.5g | 50g | 11 | 4-day cooldown |
| Transmute: Arcanite | Alchemy | 11.5g | 33g | 20g | 13 | cooldown |
| Transmute: Legionite | Alchemy | 19g | 41g | 20g | 4 | cooldown |
| Transmute: Undeath to Water | Alchemy | 45s | 6.4g | 5.6g | 81 | cooldown |
| Stronghold Gauntlets | Blacksmithing | 569g | 893g | 280g | 1.1 | plans (drop, 40g on 110) |
| Belt of the Archmage | Tailoring | 542g | 655g | 80g | 2.9 | pattern (drop, 170g) |
| Stalwart Helm | Blacksmithing | 516g | 625g | 78g | 2.9 | plans (drop, not listed) |
| Gloves of Spell Mastery | Tailoring | 470g | 606g | 106g | 1.8 | pattern (drop, 29g) |
| Mantle of the Timbermaw | Tailoring | 313g | 397g | 63g | 3.1 | Timbermaw vendor |
| Sageblade | Blacksmithing | 618g | 691g | 39g | 5.5 | plans (drop, 55g) |
| Mongoose Boots | Leatherworking | 58g | 95g | 32g | 4.4 | pattern (drop, not listed) |
| Timbermaw Brawlers | Leatherworking | 91g | 123g | 26g | 6.0 | Timbermaw vendor |
| Stormshroud Gloves | Leatherworking | 89g | 121g | 26g | 3.5 | pattern (drop, 108g) |

The crafted raid epics sell in volume (Sageblade 5.5 a day at about
690g) but on margins of 5-15% of their price, inside the noise of a
week's sales; the gated commodities (Mooncloth, the transmutes) keep
their margin every day.

Getting there (forever-db trainer, recipe and skill data; route priced
2026-12-10 at 110's 7-9 Dec floors, each point on the cheapest recipe per
expected skill-up from trainers, vendor recipes (1g where the price is not
recorded) and Classic's starter recipes, products credited at 60% of 110's
floor where they sell 20+ a week, else at vendor): Artisan, the rank past
225, needs skill 200 and, for Alchemy, character level 35 (forever-db gives
no level for Artisan Tailoring). Tailoring to 230, where Pattern: Mooncloth
(Qia and Evie Whirlbrew, Everlook) can be learned, cost about 65g in about
520 crafts, mostly Bolt of Silk Cloth (450, 35g); to 250 about 92g.
Alchemy to 275 for Recipe: Transmute Arcanite (Alchemist Pestlezugg,
Gadgetzan) cost about 26g in about 400 crafts. Recipes that forever-db lists
with no trainer or vendor at skill 1 (Discolored Healing Potion, Viridian
Dye) would cut Alchemy to about 19g if they are known from the start.

## How prices move: flows and stock cover

Measured 2026-12-10 over 2026-11-29 to 12-10 on 110 and 116 (commodities).

- **Buys are mostly whole listings.** A buyer takes the cheapest listings
  whole and only part of the last, so partial fills miss most of the
  buying. Counting also every listing cheaper than a partly bought one that
  vanished in the same interval, 110 bought about 17M units in the week of
  12-03 to 12-09 against 4.2M in partial fills (116: 2.2M against 1.2M).
  New listings (12M units a day on 110) are mostly reposts; fresh supply is
  the day's change in stock plus its buys.
- **Crafting is most of the buying of crafting materials.** On 110, the
  production of what an item goes into (fresh supply of its crafted
  commodities times the recipe quantities) matches 58% of the gold spent
  on items used in recipes: all of it for the raid herbs (Dreamfoil,
  Gromsblood, Plaguebloom, Blindweed, Sungrass, Arthas' Tears), 65% for
  Black Lotus, about none for Greater Eternal Essence, Large Brilliant
  Shard and Living Essence (enchants and crafted gear, which this does not
  count).
- **A chain moves at once.** End demand moves the product and its materials
  the same day: on 12-01 flask buying tripled and Black Lotus (10g to 14g)
  and the flasks (20-23g to 29-33g) rose together. Hourly, 3h returns of a
  product and its materials' cost correlate 0.09 on 110 (0.33 ore to bars,
  0.12 alchemy) at no lag and about 0 at every lag from -24h to +24h, and
  about 0 on 116. Crafters' output the next day does not follow the margin.
- **Stock cover sets the next day.** Cover is the units listed at the end of
  a day over its average daily buys. Next-day change of the daily median
  floor, items with 50+ buys a day: on 110 +2.7% at 0.3 days of cover, 0 at
  1 day, -3.3% at 4.5 days; on 116 +11.5%, -4% and -15%; the same in both
  halves. It works mostly as a verdict on the last day's move: a rise with
  high cover reverses (110 -14%, 116 -24% the next day), a fall with low
  cover recovers (+5%, +19%). Living Essence climbed sixfold at 0.2-0.5
  days of cover; Dark Iron Bar fell once its stock reached 5 days.
- **None of it trades on one house.** A round trip on 110 costs about
  12-16% (cut, deposits, buying through the listings, units left unsold),
  more than these moves; on 116 the 15% cut and full-vendor-price deposits
  cost more than its larger moves. Buying dips with under half a day of
  cover lost 18-28% on 110 at every exit (controls with over 2 days lost
  13-19%), 52-89% on 116 (walk-forward 8h checks, buys capped at the units
  within 3% of the floor).
- **Nor does it improve carry.** Replaying carry's rules (sale price,
  jump guard, 4 fill hours, 30% sizing, net, ROI and break-even minimums)
  at 15 checks from 12-02 to 12-07, listing at 116's floor for 72h: 665
  picks, 1,670g, +31% (each half +23% and +37%); by 116's cover at the
  buy +28%, +28%, +21%, +30% and +52% from under half a day to over 4
  days, so dropping high cover gives up profit. The bank alt's 438 carry
  lots agree: +34% to +45% on the cost of what sold in every cover band.
  Sizing from reconstructed buys in place of partial fills spent 2,307g
  for +572g (+25%): the extra 637g made 54g, about 8.5% over 72h. The
  replay leaves out the scan's buy check, own sell-through, faction-only
  demand, the item cap, bag slots and carry's budget, so it
  picked about 3x what carry does: a median 107g and 42 lines a check,
  against a median 32g (at the buy limits) in the 39 saved plans with
  carry lines from 12-04 to 12-10. Its gold figures are upper bounds; the
  comparison across cover bands is not affected.

## Methods and allocation

Trades are picked by methods, and the gold is spread across them as asset
classes. The risk this insures against is a mistake in one of our own
methods (a wrong rule, a misread market) losing the gold, not a slump in one
kind of item. `wow-trade` (`packages/wow-trade/`, `nix run .#wow-trade --
--help`) implements every rule in this section; the thresholds are in its
`config.go` and `portfolio.go`.

### The bankroll

The bankroll is everything on the bank alt, Bankalt Gur: its gold, bags,
bank, mail and auctions on both houses, plus deposits out. Items are valued
at cost (the Journalator buy price) where known, else at the lower market
floor. Fug Gur's gold and listings are outside it, and so is anything the
bank alt mails to another of the user's characters: an owner's draw, which
leaves the bankroll when it is sent, as in [the books](#the-books)
(`wow-trade` reads `journalator ledger --events`, which follows the mail;
on 2026-12-13 a 135g Staff of Jordan bought and mailed to Fug Gur still
counted as held stock without it). Holdings come from our
addon's holdings snapshot (`nix run .#wow-addons -- holdings`), which records
bank, mail and each house's auctions as of the last visit there.

### The books

The bank alt's books are kept as a business owned by the user, in a
Beancount ledger that `wow-trade books` builds from `journalator ledger
--events`; talos uploads it to the RGW bucket `wow-books` hourly and after each
game save. Everything it is built from is in that bucket (the game saves, plans,
estimates and gaps; `k8s/manifests/wow-books/README.md`); the files below are
copies of those, overwritten by each run.
The wow-books service (https://wow-books.home.garvey.sh, public,
`k8s/manifests/wow-books`) checks it with bean-check, reads the postings as
Beancount booked them with bean-query, and shows the income statement,
balance sheet and statement of cash flows by day, week or month.

- Stock is carried at cost, first in, first out. Items that come in at no
  cost (mailed from another character, or first seen when posted) are owner
  contributions, valued at the lower house's floor on the day they came in.
  The contributions page names each item, with the price it was valued at.
- Journalator can log a purchase or an expiry after the units were posted.
  One logged within 10 minutes after a post that had too few units in bags
  counts as its source, and units of an expiry or cancellation that no post of
  the right age has left come from the item's other open posts, so neither
  makes up stock. `wow-trade books` sends a desktop notification when own
  stock in the ledger isn't in the game (`phantom` in `book-gaps.json` is the
  last list it sent).
- Gold and items mailed to another of the user's characters (any character
  in the Journalator logs) are owner's draws: off the income statement, a
  financing outflow. Gold or items sent to other players are an expense.
- Deposits paid are an asset until the auction ends. A lost deposit is an
  expense.
- Sales are revenue at the full price, as GAAP has it for a seller who owns the
  goods. The house's cut is an operating expense, shown with lost deposits as
  "Auction house fees".
- The opening gold is pinned (0: the bank alt was new), in
  `~/.local/share/wow-trade/book-gaps.json`. `wow-trade books` compares the
  gold in the holdings snapshot with the opening plus every event. Gold the
  logs don't explain is booked to `Income:Unreconciled`: 2g or more still there
  at a later save, with the mailbox seen in between, is recorded as a gap on
  the day it appeared, with a desktop notification. Until then it is an asset
  in transit: purchases reach the logs only from the mailbox. Less than 2g is
  booked at the latest save. Journalator dates sales,
  expiries and collected purchases when the mail is opened.
- WoW writes the logs only at `/reload`, logout or a clean exit, so a crash
  loses every entry since the last one. Sales lost that way can be written by
  hand to `s3://wow-books/estimated.jsonl` (`journalator dump`'s JSON
  lines); after the next books run every command counts
  them, from `~/.local/share/wow-trade/`. The 45 sales lost in the crash of
  2026-12-15 (102.36g) are there, worked out from the holdings snapshots before
  and after it.
- In the ledger each item is a commodity (`I<item id>`, `I<id>.<bonus ids>`
  for suffixed gear) held in lots at cost, labelled `lot-<ledger lot id>`;
  the daily floors are its prices, which the balance sheet's memo line uses
  to value stock at market. Amounts are exact to 1e-8 gold; a buy's rounding
  goes to `Expenses:Rounding`, shown with cost of goods sold.

### Method registry

Each method has a screen that returns picks in one shape (item, key, route,
buy limit, quantity, list price, net, deposit, p of selling within the
interval and its source, evidence). The registry is the `methods` list
in `packages/wow-trade/portfolio.go`.

| Method | Rule | Status |
|---|---|---|
| carry | Commodities bought on 110 and sold on 116: the [Arbitrage method](#arbitrage-method) | enabled; graduated by the user on 2026-12-04 |
| gear | The gear model's candidates (`packages/wow-ah/gear-model/`) that are not high-end, carried 110 → 116, bought at Booty Bay for 110, or resold on 110: [How gear picks are made](#how-gear-picks-are-made) | enabled; experimental, weight 2 in the experiment slice |
| highend | The same screen's epics, and rares requiring level 45+: pre-raid and end-game gear, larger stakes: [How gear picks are made](#how-gear-picks-are-made) | disabled by the user on 2026-12-05; its share went to gear |
| recipes | Recipes, pets, bags and Craftsman's Writs: one copy bought on 110, listed on 116: [Recipes, pets and bags](#recipes-pets-and-bags) | enabled; experimental |
| bargain | Gear copies a scan finds at or under their cap, half of what similar gear sells for: [Bargain method](#bargain-method) | enabled; experimental (2026-12-06) |
| unmanaged | | Holdings and buys no plan record claims, and own stock (posted with no buy) | not a method; reported, never targeted |

`wow-trade status` shows each method's live state. A new method is a new
asset class, never a variant folded into an old one: write its screen
(returning the shared pick shape), register it in `portfolio.go`, and
describe its rule here. It starts in the experiment slice.

### Allocation

The system's numbers live here (and in `config.go`); other sections refer
to this one.

- **The split** (the user's rule, 2026-12-04): 25% of the bankroll is the
  cash buffer, 30% the experiment slice, and the other 45% the proven
  slice. No method's target is over 45%; only overflow (see Rebalancing)
  takes a graduated method past it.
- **Experiments:** unproven methods share the 30% slice by their slice
  weights (`SliceWeight` in the registry, 1 unless set): gear has 2 since
  2026-12-05 (the user's rule; highend's share), so gear gets 20% and
  recipes 10%. While no
  method has graduated, every enabled method is an experiment and they
  split the whole bankroll evenly, each at most 45%.
- **Graduation:** a method is proven after at least 20 finished listings
  (listings that ended with a sale or expiry; one wholly cancelled to
  reprice does not count) over at least 3 days, with positive realised
  return after deposits. The days run from the method's first buy to its
  last event, within the bank alt's ledger, which starts on 2026-12-03
  (Fug Gur's trading before then is not in the bankroll). The user may graduate a method by hand ahead of the rule (`GraduatedOn` in its registry line); demotion still applies to it. Carry was graduated this way on 2026-12-04, with 57 finished listings over half a day in the bank alt's ledger and Fug Gur's carries since 2026-11-29 behind it.
- **Proven methods** split the 45% proven slice in proportion to their
  7-day realised return per gold-day (realised profit ÷ gold of cost × days
  held; trades that sell within hours give large figures), each capped at
  45%. Share over the caps is left out of the targets (plan's overflow may
  still spend it).
- **Demotion:** a proven method with a negative 7-day return goes back to
  the experiment slice.
- **Cash buffer:** 25% of the bankroll stays as gold (the user's rule).
  Deployable = free gold on the bank alt − the buffer, never below 0. There
  is no budget question; the user may cap a run (`--cap`).
- **Item cap:** no item may hold more than 8% of the bankroll at cost: what
  the bank alt holds of it, listed or not, plus a plan's buy and deposits
  (the user's rule, 2026-12-04; `ItemMaxShare`). `plan` cuts a line down to
  fit, so an item already at 8% gets no buy.
- **Rebalancing** happens through new buys only; nothing is sold to rebalance.
  `plan` offers each method with a positive gap (target − current) a share
  of the deployable gold proportional to its gap, capped at the gap, best
  expected profit per gold first within each pick's size cap. Gold a method
  can't absorb passes to the others by remaining gap. **Overflow** (the
  user's rule, 2026-12-06): gold still undeployed after that goes to the
  graduated methods past their targets and past the 45% method cap, in
  proportion to what their picks could still take. The cash buffer, the item
  cap and each pick's size cap still bound it. With no graduated method the
  rest stays cash. `plan` reports a method's overflow (`overflow` in JSON).
- **Buy list order** (the user's rule, 2026-12-17): the lines go by expected
  profit, highest first, whatever the method, so stopping partway leaves the
  least profit unbought. The plan bar walks them in the same order, after
  the bargain list. Probes expect little and mostly come last.
- **Check interval:** the user confirms when they next check the auction
  house (2h, 8h or 24h). It is the listing length, and every deposit and
  break-even is scored at it.
- **Selling horizon:** how long a carry's stock may take to sell, relisted
  every check interval (`plan --horizon`, default 24h; the user's rule,
  2026-12-04). A short interval means more listings, not smaller buys: at
  2h a unit gets 12 listings in 24h. A carry's expected profit counts them
  all: the chance it sells within them (1 − (1 − p)^n, p per listing) ×
  net, less the deposits of the listings expected to expire (Σ (1 − p)^k).
  On 2026-12-04 at 2h, sizing to the listing window instead deployed 6.9g
  of 61g; the 24h horizon deployed 39g, carry's whole share.
- **Sizing:** at most `DemandShare` of the destination's real buys over
  the selling horizon (carries; every hour of the day), minus what is
  already listed and what the bank alt holds unlisted in bags, bank or mail
  (the user's rule; held stock counts so a plan run after a buy doesn't buy
  the same units again). `DemandShare` was 30% until 2026-12-13 and is 45%
  in a trial to 2026-12-20 (`DemandShareRecheck`; the user's call), when
  `plan` says to judge it: back to 30% if carry's 7-day return falls under
  0.54 per gold-day or its share of units sold per listing under 47%. A
  replay on 2026-12-13 of the bank alt's carry posts on 116 (1,259 posts
  of 12-03 to 12-12 followed to their end; the 19 plans of 12-11 to 12-13
  re-sized; profit from the realised carry of 12-07 to 12-13):

  | Share | Gold a plan | Units sold a listing | Realised | Per gold-day | Deposits lost |
  |---|---|---|---|---|---|
  | 30% | 31g | 55% | 574g | 0.66 | 70g |
  | 45% | 49g | 47% | ~707g | 0.54 | 123g |
  | 60% | 67g | 42% | ~797g | 0.46 | 181g |

  The added gold returns about 0.31 per gold-day from 30% to 45% and 0.21
  from 45% to 60%. The 45% and 60% rows extrapolate a curve fitted mostly on
  posts under one interval of buys (41 posts of liquid items were bigger),
  over a span with the raids' opening in it, and cost extra units at the
  same price, though they come higher up 110's ladder. Floors fell about
  7% more than their trend in the 16-40h after our posts, at every size.
- **Click-worth:** every line must flow at least 35s if it all sells: per
  unit for items that don't stack (gear, recipes), per stack for carries
  (the user's rule). A cut-down line under 35s is skipped. The user keeps it
  while it costs under 30% of the expected return; on 2026-12-04 (an
  Alliance-only plan at 8h) 35s gave up 9.6% of it and 50s 23.5%.
  `plan --min-net 0` measures it again. When many gear copies are already
  listed, the user may hold a plan to a few gear lines (`plan --max-gear N`,
  the best by expected profit per gold); the gold freed goes to the other
  methods or stays cash.
- **Posting time** (the user's rule, 2026-12-07): a post took about 17s
  (72 posts in 21 minutes on 2026-12-05); with the Selling tab's prefilled
  prices it takes about 2s (median gap between consecutive posts on
  2026-12-13 and 12-14, Journalator Posting entries; 3-6s on 116 and 8-18s
  on 110 on 12-08 and 12-09), so about 150 posts and their cancels take 5-7
  minutes. On the morning of 2026-12-07
  103 listings expired at once: the bags filled and the plan's buys went
  unbought, as relisting and buying would have taken about 45 minutes. Of
  the bank alt's 1,307 listings from 2026-12-03 to 12-07 (Journalator
  ledger), the best half earned 92% of the net and the worst 30% about 1%
  (Smoked Sagefish 21 expiries and Bat Hachee 17, neither sold). Two rules
  follow. A post must be worth listing: one that sells at least half the
  time (`SurePostP`) must expect a profit, and one that sells less often
  must expect at least 50s over a day of relisting it every interval
  (`MinLowPPostValue`, `PostRuleH`; the user's rule, so items that rarely
  sell aren't relisted check after check for little; Viridian Band of the
  Monkey at p 0.14 and 2g on 2026-12-07: 23s a listing, 60s a day). A post
  of a commodity stack sells when any unit of it does: 1 − (1 − p)^units,
  so a stack bigger than one interval's demand still counts as selling
  (17 Crocolisk Steak at p 0.06 a unit on 2026-12-07: 0.64). A post's
  value is p × net − (1 − p) × deposit per unit for one listing, for the
  units it lists (a commodity's stack, one copy of an auction). A held item
  failing it on the house it would go to is flagged stop; a plan line
  failing it isn't bought, unless it is a probe, whose low p is why it
  is probed (Epsilon below): on 2026-12-11 the rule dropped every probe
  the epsilon chose, and none was bought.
  And the plan's buys must fit the bank alt's bags (the user's rule,
  2026-12-07): its bag slots, read from the holdings snapshot every run (so
  bigger bags buy more), less 4 free (`BagBuffer`), less what stays in them
  after the check (items in bags and mail the advice doesn't list). A line
  takes its units in whole stacks (the stack size from the holdings or the
  game client's item data, which a full scan records; 20 for a stacking
  item not known yet), and the best by value per post are bought while they
  fit. What doesn't fit stays cash. With `--posts N` (on `plan` and
  `advice`) a check is held to N posts instead (about 2s each): the advice
  lists the held items with the best value per post up to N and holds the
  rest for a later check, and the buys get the posts the relists leave.
- **Epsilon** (the user's rule, 2026-12-06): 4% of carry's plan budget
  (`EpsilonShare`) buys probes, items whose market demand is too thin for
  the rules, to learn their sell-through ([Arbitrage
  method](#arbitrage-method), Probes). Probes are bought first, each whole
  or not at all. The item cap still applies, and what they don't use goes to
  carry's other picks. Their buys count as carry, so a probe's loss is the
  cost of learning and comes out of carry's return. The 14 probe lots
  bought 12-07 to 12-10 (`journalator ledger`, 2026-12-11) made +11.3g on
  19.8g: 9 sold out, at about 20% of units per listing (40 sold, 159
  expired), near their market p of 0-34%. They paid on margins (net often
  2-10x the cost) and 1c deposits, not on a p the market had wrong.
  The 33 probe lots bought 12-10 to 12-12 and still inside `ProbeWindow`
  on 2026-12-12 (`journalator ledger`, 7:55pm Pacific) cost 47.8g and had
  sold 9 units of 223 resolved (4%; 214 expired), near the market fit's
  3-9% for them, for +3.3g realised after 3.8g of deposits lost; one lot
  (Wildkin E'ko) had sold out. The epsilon is a share of each plan's
  budget, so several plans a day each add probes while the earlier ones
  are still listed. The 65 probe lots of the plans of 12-11 10:22 to 12-13
  21:06 Pacific (plan records joined to `journalator ledger`, 2026-12-13,
  9:17pm Pacific) cost 106.4g and had sold 149 units of 461 resolved (32%;
  312 expired), for +63.8g realised after 6.4g of deposits lost. The gold
  came from a few potions and devices that sold out within a day at 2-5x
  cost (Dark Iron Bomb +12.5g on two lots, Elixir of Sages +8.3g,
  Distilled Firewater +6.7g); 13 lots had sold nothing after 6-24
  expiries, nearly all of them under 1g (postbox keys, scrolls, Anvil),
  and the worst, Mighty Rage Potion, had lost 0.6g in deposits.
- **Carry minimum per unit:** a carry must also net at least 1.5s per unit
  after the cut (`MinNetUnit`). This is a different rule from the 35s per
  line, and a carry line must pass both.
- **Carry limit:** a carry buys at most an item's `max_count` (the API's
  field for "Unique (4)"), less what the bank alt has in bags, bank and
  mail. A probe that the limit holds under `ProbeUnits` is dropped. On
  2026-12-16 a probe bought 13 Happy Fun Rocks, whose limit is 4.
- **Return:** a carry needs ROI (total net ÷ cost) of at least 10%; a gear
  pick needs expected profit of at least 10% of buy plus deposit.
- **Break-even:** a carry's break-even sell-through, deposit ÷ (deposit +
  net per unit), may be at most 35%. A recipe's deposit may be at most a
  third of its net.
- **Buy limit:** the most a unit may cost and still clear the carry minimum
  per unit, the 10% ROI, the 35% break-even and the jump guard, not the
  price seen. On 2026-12-04 limits set at the snapshot price missed
  Enchanted Leather by 20c and Smoked Desert Dumplings by 1c an hour later.
- **No risk tiers** (the user's call, 2026-12-10): the plan takes every
  carry pick the rules pass, however thin its evidence; a pick's
  uncertainty shows in its flags (`thin demand`, `floor moved`, `jumped`,
  `near the jump limit`) and in where its p comes from. Measured on
  2026-12-10 over the bank alt's carry lots bought 12-04 to 12-10
  (`journalator ledger`, 428 finished, split by whether the item had a
  finished carry lot of 3+ units sold or expired more than 8h before the
  buy):

  | At the buy | Lots | Units sold per listing | Lots that lost | 10th percentile | Median | Realised | Losses |
  |---|---|---|---|---|---|---|---|
  | Own record | 203 | 64% | 6% | +9% | +41% | +207g | −3.5g |
  | No own record | 225 | 58% | 14% | −11% | +46% | +153g | −9.4g |

  The uncertain picks lose more often but still pay, and they are most of
  carry's volume: a conservative-only plan on 2026-12-10 had 6g 53s of
  picks against carry's 49g. Their p was then the capped ratio, 92-95% per
  listing against the 58% they sold; it is now the market fit (Market p,
  below). Plan records keep each item's p, its source, flags and evidence
  ([Plan records and attribution](#plan-records-and-attribution)).
- **Market p** (2026-12-11): a commodity's chance to sell in one listing
  is fitted each run on the
  user's own posts at that house over the last 3 days (`FitWindow`):
  p = a + b × ln(buys per interval ÷ (units priced under ours + ours)),
  least squares on the share of each post's units sold, weighted by its
  units sold or expired (cancels left out, as for own sell-through), held
  to 3-95% (`FitPMin`, `MaxPSell`). Each post is followed to its outcome
  in Journalator (`calib.go`, `matchPosts`; sales and failures are stamped
  when the mail is read, so each goes to one post that could have made it)
  and its market comes from the collector: real buys of the item over the
  7 days before it and the units priced under it when it went up. A house
  with under 1,000 resolved units (`FitMinUnits`; 110 as a rule) keeps the
  capped ratio, min(95%, buys ÷ (ahead + ours)). `plan` and `flags` print
  the fit; p's source is `market fit`. The first fit on 116, on 2026-12-11:
  0.52 + 0.197 × ln(ratio), 310 posts, 5,241 units, 51% sold.

  Measured on 2026-12-11 over the 1,141 commodity posts on 116 from 12-02
  to 12-11 (7,785 units sold, 5,146 expired; under 2% unmatched), each
  scored on what was known before it:

  - The capped ratio said 88-95% for four fifths of the posts, which sold
    60-66%; above the cap it told the items apart not at all.
  - Fitted on the posts before 12-08 and tested on those after, the fit's
    Brier score was 0.215 against the capped ratio's 0.299 (a constant:
    0.233). On items whose own record counted it also beat the own record
    (0.212 against 0.273): 7 days of own sales lag a market that moves. So
    in carry the fit replaces the own record as p (the user's rule of
    2026-12-11); the own record keeps the drop and demand rules below, and
    is p only at a house with no fit.
  - The share sold drifts within days: the same 73 items sold 76% of their
    units on 12-03 to 12-06 and 54% on 12-07 to 12-11, though the market's
    real buys of them rose (11-12k units a day on 116 to 15-18k) and our
    share of those stayed at 3-9%. Not explained by item mix, our own
    listings competing, or price (posts at or under the floor fell from 79%
    to 60%). Refitted daily on the days before each day from 12-07 to 12-11
    (7,950 units), the Brier score was 0.194 on 2 days, 0.195 on 3, 0.197
    on 4 and 0.204 on 7, against 0.294 for the capped ratio.
  - Post size counts: after 12-07, posts of 0.5-1 interval of the item's
    buys sold 52% of their units and posts over one interval 32%. Carry's
    30% of 24h of buys was about 0.9 of an interval (45%, from 2026-12-13,
    about 1.35), and the fit's ratio holds the size, so a large line
    expects less.
  - Tried and not taken: supply arriving during the listing (new units at
    or under our price; about 20 times the buys, nearly all reposts) added
    nothing to the fit; and partial fills ranked our own sell-through better
    than vanished listings did (Spearman 0.28 against 0.15), so thin items
    are thin, not sold in whole stacks the fills miss.
  - Tried and not taken (2026-12-14): pulling the fit toward the item's own
    record at the house over 7 days, to stop rebuying items that keep
    expiring there (Greater Mystic Essence: 5 of 61 units sold on 116 by
    then; Elixir of Intellect 0 of 4). Replayed on the 116 posts from 12-07
    to 12-13 (19,278 units), each scored on a fit of the days before it
    and on its item's posts that had ended before it: the fit alone scored
    a Brier of 0.235; blended as (own sold + k × fit) ÷ (own units + k)
    0.266 at k = 6 and 0.250 at k = 50; shifted by the item's own misses
    against the fit, shrunk the same way, 0.255 and 0.244. Only items with
    6-19 own units improved (0.228 to 0.197 at k = 10); those with 20+,
    three quarters of the units, got worse. Posts of items whose own record
    was under 0.35 of the fit's p sold 43% of their units against the fit's
    48% (1,304 units): a poor record barely predicts the next post.

  Over the 24h horizon's three listings the fit changes few picks (p 57-76%
  per listing still sells 92-99% within three); it moves the expected
  profit, the posting rule's value per post and the flags.

### Plan records and attribution

`wow-trade plan` (without `--dry-run`) writes
`~/.local/share/wow-trade/plans/<UTC yyyymmddThhmmssZ>.json` and loads the
buy list. Every buy list, from a plan or by hand, is named by its kind and
the user's local (US Pacific) time, never UTC: "Plan: <Mon D>, <HH:MM>",
e.g. "Plan: Dec 3, 22:59" (a zero-padded 24-hour clock, so a day's lists sort
by time in Auctionator). `journalator ledger`
gives a buy to the first plan (by creation time) with an item of the same
id, created at most 24h before the buy, whose buy limit the unit price does
not exceed; other buys are unmanaged. The record format is in `journalator
ledger --help`. Journalator logs a purchase only when its item is taken
from the mail, so a buy still in its letter is in no log: on 2026-12-12 the
19:55 plan's buys (45 Coyote Meat, 41 Savory Stag Sliders and more) sat in
the mailbox, and `status` showed them as 160g of unmanaged mail. Our addon's
holdings snapshot records each purchase letter in the inbox (what was paid,
days left), and the ledger counts it as a buy, at the time the letter was
sent, until the item is taken. Each item in a record also keeps what it was bought on: its
p per listing and its source, the listings counted, deposits, expected
profit, the screen's flags and its evidence (fills, floors, own
sell-through, buys per interval), since 2026-12-10.

### Wrong-house flags

`wow-trade flags` judges every item the bank alt holds or has listed,
except a probe within `ProbeWindow` (72h) of its plan, which lists on its
plan's house whatever the stop and move rules say (Allocation, Epsilon;
In-game advice); `flags` names those in a note. For
each house, the expected profit is taken over the selling horizon (24h,
`plan --horizon`), relisted every check interval, as carry scores its
picks: with P the chance to sell in one listing and n the listings in the
horizon, (1 − (1 − P)^n) × net − Σ (1 − P)^k × deposit. Judged on one 2h
listing, a quick sale at cost on 110 beat Booty Bay's double price, and
the flags pulled freshly posted carries back to 110 (Wicked Smoothie,
Elixir of Greater Fortitude, Lesser Cleric's Elixir on 2026-12-04). On a
commodity only the units priced below ours are ahead of it (the newest
listing at a price sells first), as carry counts them. Net is the price after the cut less what not listing
gets: the vendor price, or nothing for a recipe (merchants won't buy
recipes in Forever, though the client gives them a sell price that
deposits are a share of; the user, 2026-12-04). The unit cost is spent
either way, so it doesn't enter: judged against it, the Bottomless Reagent
Bag pattern (bought 1g 10s) was told to stop and vendor, where 110 buys it
at 86s and no merchant buys it at all. P for a commodity is the
market's, never the user's own record: the market fit ([Allocation](#allocation),
Market p), or the capped ratio at a house without one (below). P for an
auction is the user's [own sell-through](#own-sell-through) for the key on
that house when it counts, else the market's, from the key's sales by the rule in "How sales were
counted" (at most one per key per hour), min(60%, sales per interval at or
above the price ÷ (copies at or below the price + 1)), and unknown with
fewer than 3 sales. Only sales at or above the price count: a buyer who
paid 75s would not have paid our 3g. Counting every sale put p at the 60%
cap for nearly every recipe on 116 (Formula: Enchant Gloves - Mining
listed at 3.15g with 25 sales at 75s-2.99g in a week: 60%, now 0%).
The key's sales on a house include the bank alt's own sales there over the
lookback (its seller invoices): certain sales, of which the market's rule
catches about half (2026-12-08). A market sale at the same price is taken
to be ours. Before, our record counted only from 3 resolved units, and
Blueprint: Anvil, sold by us on 116 that day at its listed 2g 25s 43c, was
judged there at a 7% market chance and flagged to move.
An auction not listed by us now is priced at the cheapest copy, or at the
median of its recent sales (the last 48h, at least the latest 3) when that
is lower; a week's median lags a market that moves. A house with no copy
listed is priced at that median even where the user's own sell-through
sets P: on 2026-12-06 Herb Pouch, 3 of 3 sold on 116 and none left listed
there, read as "no price on 116" and was flagged to move to 110 at 11s 53c
against 116's 95s 88c. Our own listing is priced as listed, and it is also judged at
what sells on its house (the price the other house is judged at: an
auction's recent sales, a commodity's floor), the
better of the two counting, so both houses are compared at what sells. An
auction still being stepped down is judged there without its own record
on that house; a commodity keeps it. On 2026-12-11 2 Greater Nether
Essence listed on 116 at 2g 70s 93c, with units priced under them ahead
(3%), were flagged to move to 110 at 1g 82s, their cost, while the plan
bought more for 116 at its 2g 40s floor; at the floor, 116 expects more.
On
2026-12-08 Plans: Mithril Spurs, listed on 116 at 4g 88s (8%), was set
against 110's 1g 98s median and flagged to move under its 2g 50s cost,
though we had sold one on 116 at 3g 99s. Plans: Thorium Bracers on 2026-12-04, held after a 7g 99s
listing on 116 expired: 116 was priced at its 7g 99s ask, not its 4g-5g
sales, and the flags said move to 110 at the week's 99s median.
The recipes screen takes its p the same way, from the sales at or above
its list price.

Why a commodity's own record doesn't set P (measured 2026-12-15, the
user's commodity posts of 12-07 to 12-14 followed to their end with
`matchPosts`, each scored on a fit of the 3 days before its day and on the
item's posts at that house that had ended before it; `go test -tags replay
-run TestReplayFlagP` in `packages/wow-trade/`). Brier per unit, lower is
better:

| House | Posts (units, sold) | Own record from 3 units | Own record only under 35% over 10+ | Market alone |
|---|---|---|---|---|
| 116 | 1,522 (19,278, 57%) | 0.269 | 0.245 | 0.235 |
| 110 | 102 (867, 83%) | 0.189 | 0.186 | 0.167 (capped ratio) |

On 116, posts of items whose record was under 35% over 3-9 units sold 38%
of their units (the record said 9%, the fit 41%); under 35% over 10+
units, 57% (the record 22%, the fit 51%). 110's evidence is thin (6 posts
where the rules differ). With the record, the flags told the user to move
items carry was buying for 116: on 2026-12-14 Elixir of Intellect, 0 of 4
sold on 116, was flagged to 110 while each plan bought more for 116, and
the next lot of 3 sold out there within two hours. The stale flag still
catches an item that doesn't sell.

- **move:** the other house expects at least 35s more over the horizon
  (`MinMoveGain`, the user's rule, 2026-12-08: the click-worth minimum).
  Under it the houses are within the estimates' noise: that day 12 of 21
  moves gained under 35s, Blueprint: Anvil 1s 61c.
- **stop:** listing expects less than not listing on both houses: vendor
  where a merchant buys it, else hold.
- **draining:** deposits lost on the item exceed its net so far (at least
  1s lost); relist only at a price that sells.
- **stale:** posted 3 days without a sale (since the first post after its
  last sale, any house), however cheap its deposits (the user's rule,
  2026-12-04): price it to sell, move it, or stop.

Each flag shows the gold per day it costs (deposits actually lost per day
on the item at its house over 7 days) and, for a move, the gain over the
horizon.

A commodity's floor on either house that is over 1.35x its earlier daily
floor (the median of the daily floors before the last 24h, each the median
of the day's hourly floors) is priced at that earlier floor, carry's jump
rule (`JumpRatio`); our own listing is still priced as listed. The outlook
notes it, and so does a move's action. Without it a reset read as a move:
on 2026-12-06 Thundering Charm's floor on 110, 2c-48c every day for a week,
was 1g 25s after about 1,850 units went in 24h, and the flags said to move
five units from 116 (14s floor) to 110 at 1g 63s; on 2026-12-07 Mithril
Tube (110's floor 17-20s all week, 1g 9s after a buyout at 10:00 UTC) and
Inlaid Mithril Cylinder (71-96s, then 2g 60s) were flagged to 110, and the
user moved them. Auctions are priced at their recent sales, not the ask,
and need no guard. A guarded floor can still be a real new price; judge
one whose gain is several times the item's price against the daily floors
([Markets get reset](#market-behaviour)).

A commodity with nothing listed on a house is sold out there, not unknown:
it is priced, and the advice lists it, 30% over its earlier daily floor
(`SoldOutMarkup`, the user's rule, 2026-12-07; under the 1.35x jump
line, so the reset guard leaves the listing alone). Unpriced, it read as a move away:
on 2026-12-07 116 had no Lesser Arcane Elixir listed (5:04pm Pacific
snapshot), and the flags said to move the 10 just bought for 116 (own
record there 13 sold of 13, 30s) to 110 at 20s 85c.

### Own sell-through

Every screen (carry, recipes, gear) and `flags` use one definition of
the user's own sell-through of an item key on a house: units sold ÷ (sold +
expired), from Journalator over the last 7 days, every character.
Cancels are left out (the user, 2026-12-04): cancelling to reprice costs
the deposit, often 1c, and says nothing about whether the item sells at a
fair price; only an expiry shows a listing that sat its whole length
unbought. Their deposits still count as lost, and an item reposted for days
without selling is caught by the stale flag
([Wrong-house flags](#wrong-house-flags)). Counting cancels as failures had
flagged Wicked Smoothie on 116 to move to 110 below cost: 1 sold, 20
cancelled in two reprices, 0 expired, so 5%. It counts, as the chance to
sell in place of the market's, once it rests on at least 2 listings and 3
units sold or expired at that house; carry drops an item whose own
sell-through there is under 5% over at least 20 units ([Arbitrage
method](#arbitrage-method)). Lobster Stew on 116
on 2026-12-04: 5 listings, 3 sold, 0 expired, 5 cancelled to reprice, so
3 ÷ 3 = 100%. `journalator ledger`'s `item_house` lines use the same
formula for the bank alt over all time.

Sales and expiries count by when they happened; a listing counts when it
was posted in the 7 days or when a sale or expiry in them ends it, so a
listing and its outcome stay together at the window's edge. Counted by
post time alone, on 2026-12-14 Mathystral Amulet Fragment read 1 listing
and 18 units expired on 116 (posted at 22:32 UTC on Dec 6, just outside,
and again on Dec 7): under the 2 listings, so the record didn't count and
carry probed it again.

Gear is held one copy a key at a time, so a gear key almost never builds a
record of its own. For gear a gear method bought (gear, highend, bargain),
`flags` and the advice judge an auction by that method's own sell-through
at the house where the copy is listed (or at either house before it is
listed), with the same formula and minimums, pooled over the method's
lots posted at that one house in the last 7 days. The key's own record
comes first once it counts, and the key's market comes after. A method's
record never argues for a move: it holds only the copies the method chose
to sell at that house. Measured on 2026-12-09 from the bank alt's ledger
(sold ÷ listings): bargain copies under 40s sold 87 of 122 listings (71%),
those over 40s 39 of 56 (70%); gear 79 of 120 under 40s (66%) and 65 of 110
over (59%). The markets of the keys of five bargain copies bought that
morning (Sage's Pants of the Eagle and others, 22-38s) gave 10-48%, and the
posting rule (see [Allocation](#allocation), Posting time) had stopped
them all.

### Own copies sell above the market

The gear sale labels ([How sales were counted](#how-sales-were-counted);
gear-model README, "Sale labels") count an average seller's copy, and the
user's copies sell more often. Measured on 2026-12-08 (ait nix-KXA5Q.7):
the bank alt's gear listings from 2026-12-04 to 12-09, matched to the
collector's listings (`deploy-research/sales/groundtruth.py`), our cancels
left out: 202 on 110 sold 62% against 35% by their labels, 83 on 116 sold
42% against 27%; none that expired had a label above 0. On 110 our cheapest
copies that vanished at LONG were sales 105 times in 107, where the label
gives them the market's 70-85% share (other sellers cancel; we rarely do),
and buyers took 15 of our 20 copies that vanished while a cheaper one was
listed, which the cheapest-copy rule counts as no sale. The labels stay as
they are: lifted to our rates across the market, 116's gear would trade
17-27k g a day against the 6.5-8k measured.

So the gear screen and the bargain table multiply the model's chance of a
sale in 8h by `GearOwnCopyFactor` (1.3, capped at 0.9), before the user's
own sell-through of the key overrides it where it counts. 1.3 is what strict
sales, on which the screen's p is recalibrated, miss of our sales
(not-cheapest, batch and SHORT/MEDIUM vanishes). On 2026-12-08's candidates
it took the picks clearing the sell-chance rules and the posting rule from
13 to 22 and their buys from 57g to 115g (the other rules not applied). It
rests on one week of ordinary gear before the raids, with no high-end copy
sold on 110; `GearOwnCopyRecheck` (2026-12-22) makes `plan` ask for it to be
measured again (nix-KXA5Q.8). Flags, advice and recipes judge an auction's
chance by a similar rule and get no factor until it is measured for them.

### Freshness gate

No analysis runs on stale data (the user's rule). `wow-trade fresh
--interval <i>` exits 1 and names what to refresh when:

- the bank alt's holdings snapshot (gold, bags, mail) is missing or over
  30 minutes old;
- the bank alt's mailbox is full: letters wait on the server behind the
  ones the inbox shows. The addon reads only the shown letters (and
  records the total), so the waiting ones' gold and items are in no
  holding, and a plan's buys would wait behind them too. Take letters,
  then `/reload`. On 2026-12-14 one loop's 8h listings expiring on 116
  filled the inbox to 98 letters, since "Open here" in Stormwind leaves
  116 stock in the mail;
- the auctions at the house last visited are older than the check interval;
- Journalator's save is older than the holdings (2 minutes' slack);
- the local collector copy is over 2 hours old (`wow-trade sync`);
- with `--buy` (no longer run by `plan`, which needs no scan), the
  Auctionator table of 110 (`PvP Alliance`) is not from today, or the file
  is over 30 minutes old. The file's age alone proves nothing: every
  `/reload` saves it, with the other house's old table inside.

The fix is nearly always: on Bankalt Gur, open the mailbox, open the
auctioneer, then `/reload`. The other house's auctions are its last snapshot
plus Journalator's events since; ask for a visit when they are older than
one check interval. `plan` runs the gate (`plan --help`); when the
auto-plan's gate fails, a desktop notification names what to refresh, and
the next save tries again.

### In-game advice

`wow-trade advice` says what to do with every item the bank alt holds or
has listed, one line per item key (each suffix of an item its own line,
with the key's bonus ids), and `--write` loads it into the
AuctionatorNeutralHouse_Advice addon. `plan` and `flags` write it too, and a
user timer on talos (modules/desktop/wow/advice.nix) refreshes it hourly;
the game reads it at login or `/reload`.

- **Action:** stop (a stop flag, including a post not worth listing:
  vendor, or hold when no merchant buys it), else list on the other
  house (a move flag), else list on the sell house at the list price of the
  newest plan record within 7 days that bought it, else list where it is
  listed. A plan's house stops holding once the item, posted there after
  the plan, is posted to the other house: the user moved it on a move flag,
  which then goes quiet because the item sits on the better house. On
  2026-12-07 Phoenix Pants, Scarlet Gauntlets and Feet of the Lynx, moved
  from 116 to 110 on the flags, were advised back to 116 by their Dec 6
  plans within the hour. A first post to the other house is taken as a
  mistake, and the plan's house holds. Else (held, never listed) list on the house that expects more
  over the selling horizon. An item neither house can judge gets no
  advice, and Fug Gur's items none at all. Commodities list at the floor.
  A merchant's price comes from the collector's item records, else from
  the game client's item data (the gear model's `itemdata/`): Battle.net
  has no record of most gear, and with a vendor price of 0 the advice
  never said to vendor Tunnel Pick (49s 63c at a merchant, 49s 50c on
  110) on 2026-12-05.
- **Probes:** a probe (bought from the epsilon to learn whether an item
  sells) lists on its plan's house at the plan's price for 72h after that
  plan (`ProbeWindow`), whatever its own record and the stop and move rules
  say: its low market p is why it was probed. The tooltip
  marks it "(probe)" and its Selling tab line starts with "PROBE", commodity
  or auction, both in purple (the user's rule, 2026-12-07). The 72h is the
  user's rule of 2026-12-08: at 8h listings an own record counts after 1-3
  listings, within one day, and Runn Tum Tuber (bought 2026-12-07 19:05
  Pacific, 0 of 6 sold on 116) was judged on that day alone; a thin
  item needs several days of buyers. After the 72h the rules judge it on
  the record it built.
- **Post budget:** items with something held (in bags, bank or mail) need
  a post: one per commodity stack, one per copy of an auction. Those with a
  list action are ranked by what a post expects (as the flags judge it; an
  item neither house can judge is ranked at p 0.25 at its advice price),
  and, with `--posts N`, those past N posts get hold: a grey ring, "Hold" in
  the tooltip and the Selling tab, and a warning if posted. They come back
  at the next check ([Allocation](#allocation), Posting time).
- **Expected sale price (auctions):** the median of the key's recent sales
  at the house (the last 48h, at least the latest 3; the week needs at
  least 3), at most the gear model's value there (values.csv's list price,
  what similar gear sells for); the model's value alone when the key has
  too few sales. The bargain table's list price is the same
  (`expectedSalePrice`), from the gear model's real sales.
- **Step-down (auctions):** a price run is an item's posts at one house
  since it last sold there. Its first price is the user's and is never
  judged: a high first try is reasonable when the asks are high or nothing
  is listed. After k expiry periods (failures collected within 30 minutes
  count once) the price is the expected sale price less 10% per expiry, at
  most 30% off from the third on (the user's rule, 2026-12-07;
  `StepDownDiscount`, `StepDownSteps`). Neither the first price nor the
  last one enters it, so a relist can be above an earlier price as well as
  below. Journalator logs an expiry only when its mail is opened, and the
  game saves the log only at `/reload` or logout, so a listing in the
  holdings snapshot whose time has run out (the snapshot's time plus the
  time it had left) with no failure of its key logged at that house since
  it was posted counts as one expiry period already (`countLapsed`): the
  hourly advice is right at login. A lapsed listing that sold is not in
  the bags, so its price is never used; a cancel is logged as it happens. With no expected sale price the advice gives no price, and the
  user prices it by hand. The rule before stepped from the first price to
  the 80th percentile of the sales over 3 expiries and never rose: on
  2026-12-07 Cabalist Cloak of the Tiger, first listed at a bargain's 2g
  10s, was held there while its only other copy of the suffix asked 2g
  93s, and Mighty Armsplints of the Prophet, first listed at 55g 28s 46c
  (set by a batch one seller pulled; [Booty Bay: How sales were
  counted](#how-sales-were-counted)), needed a cap at 1.25x the gear
  model's value to come down.
- **In game:** a ring around the bag slot (blue: list on Stormwind, orange:
  Booty Bay, red: stop), a tooltip line ("List on", "Relist on ... at ≤",
  "Stop listing"), and a check after each post that warns in red on a
  stopped item, the wrong house, an auction relisted above its step-down
  price, or a listing length other than the check interval. A copy the
  advice doesn't cover yet (bought since it was written) takes the sell
  house and list price of the newest bargain list made in the last 24h
  that holds its exact suffix, at once, with no /reload; else the current
  buy list's house and price.
- **Selling tab:** Auctionator's Selling tab shows the same line beside
  the item's name, and for an auction at the right house the advice's price
  goes in the price box in place of Auctionator's own, with the check
  interval as the duration. Auctionator prices from the cheapest listing
  its search returns, and for gear with a random suffix that listing can be
  another suffix's: on 2026-12-05 an Ivycloth Sash of Shadow Wrath bought
  for 1g 19s was posted at the 14s of the cheapest other suffixes and sold
  within a minute. A commodity keeps Auctionator's price (its live floor).
  Each suffix of an item has its own line and price: the bag ring, the
  tooltip, the Selling tab and the post check read the suffix from the
  item's link and take that suffix's line, else a line without bonus ids.
  A suffix with no line gets none (never another suffix's), and where the
  suffix can't be read the strongest line of the item stands (stop, move,
  plan, listed).
- **Post-time price (auctions):** the advice's price is set when the plan
  or the advice is written, and by posting time other sellers may ask far
  less. On 2026-12-15 Recipe: Mightfish Steak was planned at 4g 27s 50c on
  116, the median of 60 hours of sales, mostly a wall at 4g 50s; ten minutes
  after the plan, copies at 2g 50s and 3g 50s were up, and the user posted
  at 3g 49s 99c, second in line. Once the Selling tab's live search is in,
  the addon scores each candidate price: the advice's, and 1c under each
  other seller's copy of the same key (the same suffix for gear). The score
  is the flags' auction p on live data: the key's sales at that house paying
  at least the price, per check interval, shared with the live copies at or
  under it (ours too) plus the new one, capped at 0.6; expected profit = p ×
  net − (1 − p) × deposit, net being the price after the cut less what the
  copy cost. The best that nets at least 35s over cost goes in the price
  box in place of the advice's (until the search is in, the box keeps
  Auctionator's price and the line says it is waiting; with no search after
  3 seconds the advice's price goes in, labelled as the plan's), and the Selling tab's line says why ("post
  at 3g 49s 99c: 1 ahead, p 0.40, nets 87s 60c, expects 5s 4c"). The cost
  floor is a protection while the model is unproven: the user is open to
  selling under cost where that earns the most (2026-12-14), and the line
  names the best price without the floor when it differs. A relist after an
  expiry stays at or under the step-down price, and a probe keeps its plan's
  price. The advice gives the addon each auction's cost, deposit at the
  interval, sale prices and the hours of snapshots behind them.
- **Post log:** each auction posted within 15 minutes of a post-time price
  for it is logged (AUCTIONATOR_NEUTRAL_HOUSE_POSTLOG, 60 days): the advice's
  price, the suggestion, the best without the floor, the price posted, the
  model's p, net and expected profit at the posted price, the copies ahead
  and the live asks seen. `wow-trade pricing` matches each to its Journalator
  post and outcome (sold, expired, cancelled, open) and reports posts at the
  suggestion against posts at another price (sold share, realised gold per
  resolved post: a sale's price after the cut less cost, an expiry's or
  cancel's lost deposit), the model's p against the share that sold, band
  by band, and how often the floor changed the price. Calibration over
  enough posts is the evidence for lifting the floor.
- **Suffix note:** the search lists every suffix of the base item together,
  so a suffixed piece priced for its own suffix can look far over the
  market (2026-12-07: Cobalt Ring of the Monkey advised at 2g, 43 copies on
  110 from 35s, none of the Monkey). For gear with a random suffix the
  Selling tab's line adds what the live search holds of other sellers'
  copies: "this suffix: 2 listed from 38s", or "this suffix: none listed
  (other suffixes from 35s)". The suffix is read from each result's item
  link (a bonus id in Auctionator's `SuffixBonusIDs`). The post check warns
  when a piece is posted at or under the other suffixes' cheapest copy and
  under half the advice price, while no copy of its own suffix is listed
  under half the advice.
- **Mailbox:** an "Open here" button above the letters, apart
  from the game's Open All (MailOpen.lua), takes the money (never paying a COD), and the expired,
  cancelled or won auctions whose item, at its exact suffix, the advice
  lists on the house of the mailbox's city (Stormwind, Ironforge, Darnassus:
  110; Stranglethorn Vale: 116; elsewhere money only). Items for the other
  house, held, stopped or unadvised items, and letters from players stay
  in the mailbox, so the bags take only what can be posted there. A letter
  that moves no attachment or money after 8 tries ends the run, and full
  bags end it after the money. On 2026-12-12 Open All filled the bank alt's
  bags to 76 of 78 slots with returned stock, 16 of them unsold crates.

### When to cancel and reprice

`wow-trade advice` also judges each of the bank alt's live auctions against
the collector's latest snapshot (`packages/wow-trade/cancel.go`), and the
addon highlights the ones to cancel in Auctionator's Cancelling tab, with a
"Cancel?" column: "+<gain>", what cancelling and posting again adds over
leaving the auction (it sorts by that), or "Stop". The gain counts the
units a repost sells sooner, each at its net now less what it expects
relisted over 24h (`laterFor`: the outlook's p, net and deposit), less the
deposit the repost loses on the units that don't sell: left alone, a
listing expires and is relisted, so its units are not lost to the vendor.
Selling sooner frees gold, which counts for nothing while the plan leaves
deployable gold unspent (2026-12-17: 649g). The price to post again
at (a reprice, or the same price) is in `wow-trade advice --md`. A click on
the row cancels
it. The advice refreshes with the advice (hourly, and after `plan` and
`flags`), and the addon hides it once over 3 hours old. Cancel at a check,
not between. The tab's width is fixed and item names get what the columns
leave, so the addon hides Auctionator's "Undercut?" and "Items Ahead"
columns once (filled only by its Undercut Scan, which this replaces); a
right-click on the header shows them again.

- **A cancel costs little.** It forfeits the deposit, but so does an expiry:
  it costs the deposit only in the chance the listing would have sold where
  it stands, and for a buried or undercut listing that chance is small. The
  user's 366 cancels of 2026-12-03 to 12-06 (Journalator) lost 17.4g of
  deposits, 38% of all deposits lost; the median came 2h after posting and
  reposted at the same price, so most bought a place in the queue, not a
  lower price.
- **Commodities sell only from the front of the queue** (cheapest first,
  then newest at a price). Measured on 110 and 116 from 2026-12-04 to 12-08,
  by the units ahead of a listing in hours of the item's real buys, the
  share of listings partly bought in the next hour:

  | Units ahead | 110 | 116 |
  |---|---|---|
  | none (the front) | 7.1% | 7.7% |
  | under 1h of buys | 2.8% | 3.5% |
  | 1-3h | 1.7% | 1.9% |
  | 3-8h | 0.9% | 0.7% |
  | 8-24h | 0.3% | 0.2% |
  | 24h+ | 0.07% | 0.06% |

  Partial fills only, so the rates are low for all; the order is what
  counts. The front doesn't last: of listings at the front, 29% on 116 were
  still there an hour later and 14% after 3 hours (110: 16% and 6%), so a
  repost buys about 1.5 hours there (`CancelFrontH`).
- **An undercut auction hardly sells.** Copies of one key (item and bonus
  lists) of 20s or more, same window, vanished at LONG or VERY_LONG time left
  with no repost of the key within ±15% in the next snapshot, per hour: the
  cheapest copy 6.3% on 110 and 3.6% on 116; within 10% over the cheapest
  1.4% and 0.9%; 50% or more over 0.95% and 0.6%, about the rate of cancels.
  Less that cancel rate, the cheapest sells about 5.4% an hour on 110 and
  2.9% on 116, an undercut copy about a tenth of that (`CancelHazard`).
- **Reposting commodities sells more; more profit is not shown.** Measured
  on 2026-12-16: the bank alt's 753 commodity cancels since 2026-12-09 00:33
  UTC that were reposted, had a snapshot before them and a known cost,
  against listings left up at the same checks, followed in the hourly
  snapshots to the original's expiry (a repost cancelled again counts as
  unsold). Share sold, by the units ahead in hours of buys:

  | Units ahead | Reposted | Left alone |
  |---|---|---|
  | 3-8h | 47% | 43% |
  | 8-24h | 45% | 28% |
  | 24-96h | 37% | 18% |
  | 96h+ | 21% | 5% |

  Priced at cost, the reposts made about 97g more than the left-alone rates
  would have (90% interval by item 30 to 159g), after 28g of deposits. But
  many of those units would have sold later, and against the same item left
  alone in the same band the gain is gone (-5g, interval -96 to 81g).
  Rules replayed on them, net of deposits: reposts under cost lost 9g over
  36 cancels, in both halves of the period (interval -17 to -2g), so the
  rule leaves those. Not adopted: skipping deposits of 5% or more of the
  net price (13 cancels, +5g: they paid), cuts of 15% or more (75, -5g, one
  half up and one down), a queue under 8h (46, -1.5g), and scoring the gain
  as margin less deposit with the 35s minimum (it drops cancels worth 72g).
- **Reposts sell no more units; any gain is on dear items in deep queues.**
  Measured 2026-12-18 three ways on the bank alt's commodity cancels, each
  followed 24h. (1) Every check since 12-09 rebuilt from posts matched to
  auction ids in the hourly snapshots, each cancel against the same item,
  house and queue band left alone (`go test -tags replay -run
  TestReplayCancelGain`): 145-151 cancels, -5% to +4% units sold, -18g to
  +14g in total over two runs a few hours apart (90% interval by item -71
  to +30g), where the gain then counted against the vendor price said
  158-178g. (2) A Poisson model of the item's units sold in 24h on 116 from
  12-03, with item and day fixed effects and controls for the queue, time
  left, price gap, buys an hour and earlier sales (782 cancels): 0.96x
  units (0.88-1.07), +0.77g a cancel in net gold (0.30-1.23); 1.24x units
  (1.04-1.48) in the top third by value (about 1g 70s net a unit), none in
  the others, and more the deeper the queue (1.14x, 0.96-1.35, over 20x the
  time left; 0.77x at 1-2x). (3) The ledger alone, before and after the
  advice began on 12-09, items whose cancel rate rose a lot against little:
  about +2s a cancelled unit (-2s to +7s), no faster sales, deposits lost
  to cancels about 3% of profit. The value and queue filters came from a
  search over subgroups, so they are a trial (`CancelRuleRecheck`).
- **Cancel log.** Each writing of the advice appends every judged auction,
  keeps and reasons included, with the queue, buys, deposit and cost it
  rests on, to `~/.local/share/wow-trade/cancel-log/<UTC date>.jsonl`. The
  game shows the newest written before its last `/reload`, so a deep cut can
  be told apart as the advice's or the user's.
- **The rule.** A commodity with 2h or more left is reposted when the units
  ahead of it take longer to buy than its time left: at the cheapest other
  seller's price, or at its own price when that is the floor (newest first),
  never more than 3% under the advice's price, and only if the units ahead
  take 20 times its time left or more to buy and a unit nets 1g or more
  over its vendor price (a trial to 2026-12-25, when `advice` says to judge
  it on the reposts since 12-18), the gain is the 35s click-worth minimum
  or more, and a unit nets at least what it cost (with no known cost it
  isn't checked): selling at a loss is the user's call. An auction with 4h
  or more left, undercut by another seller's copy of the same key, is
  repriced 1c under it when that is at or above the advice's price and the
  gain, p(cheapest) × (net − later) − p(as it is) × (net + deposit −
  later) − (1 − p(cheapest)) × deposit over its time left (later: what a
  copy expects relisted), is 35s or more; a cheaper copy under the advice's price is left to
  sell first, and then ours is the cheapest. An item the advice stops is
  cancelled whenever 4h or more are left. One the advice moves to the other
  house is never cancelled for it: the move waits for the listing to
  expire, when no deposit is forfeited. The move flag weighs the houses
  over a day of relisting, not a move now against the listing's remaining
  hours and the deposit a cancel loses: on 2026-12-08 it said to move
  Blueprint: Anvil (1s 61c more over 24h, a 3s 75c deposit lost, a copy
  sold at its price on 116 that day), Plans: Mithril Spurs (to 110 at 1g
  98s on a 2g 50s cost, sold on 116 at 3g 99s on Dec 5) and Schematic:
  Thorium Shells.


## Arbitrage method

`wow-trade plan`'s carry screen checks every commodity for carries from 110
to 116; `plan --md` shows its picks with their evidence and what it
dropped (the "Carry screen" section). Its
thresholds are in [Allocation](#allocation) and `config.go`. What the screen
checks, and why:

- **No grey items** (the user's rule, 2026-12-06), as for gear. Poor-quality
  commodities are vendor junk; the 19:51 plan that day picked Rough Vulture
  Feathers and An Exotic Cookbook to carry to 116.
- **Sale price: the destination's lowest hourly floor over the last 24h,
  not the current ask.** A floor more than 35% above the item's earlier
  daily floors is priced at the earlier floor (within 10% of that limit,
  the margin must hold there too); floors that moved over 35% in the 24h
  are flagged `floor moved`, over 2× drop the pick. On 2026-11-29 this
  chose Unstable Trigger, Goblin Rocket Fuel and First Aid Kit, which all
  sold within hours; Greater Magic Essence and Blue Power Crystal, priced
  from the asks just after a reset, did not sell.
- **Demand: real buys only.** A listing partly bought between two snapshots
  (same auction id, smaller quantity) is a sale; one that vanishes whole may
  be a cancel, an expiry or a repricing. A pick needs 2 partial fills in 2
  different hours over 7 days (or an own record that counts); under 3 fills
  in 4 hours it is flagged `thin demand`.
- **Buy price:** 110's listings walked for the quantity wanted. When 110's
  Auctionator scan is from today and newer than the collector, the buy prices come from it, and a pick it prices over its buy
  limit, or doesn't show, is dropped (Orange Dye went from 5.5s back to 10s
  within an hour on 2026-11-29).
- **Vendors and faction:** a vendor is a flag, not a drop: one in a
  destination town, or a generic reagent, fishing or trade-goods vendor
  anywhere, is named in the flags, any other vendor flags `vendor
  elsewhere`. Replayed at 22 checks every 8h from 2026-12-02 to 12-09
  (buy at 110's floor, list at 116's settled floor under carry's price,
  demand and sizing rules, sold where 116's partial fills reached the price
  within 72h, leftovers at 0), the items the old vendor drop removed made
  +27% (town vendors, 86 picks, 52g: Silken Thread, Cherry Grog, Dust of
  Deterioration) and +54% (generic vendors, 19 picks, 13g: Rune of
  Teleportation) against +25% for items with no vendor (1,246 picks,
  2,099g). An item whose every known quest or recipe use serves only
  Alliance is dropped (Tough Condor Meat).
- **Own sell-through** ([Own sell-through](#own-sell-through)) drops an
  item only when it says the item doesn't sell: under 5% over at least 20
  units at the destination (`DeadRate`, `DeadMinUnits`). Otherwise carry's p
  is the market fit where the house has one (Market p, above), else the own
  record. An own record that counts and sells at least 35% also stands in
  for the market's demand: the demand rules no longer drop the item, and it
  is sized from its own sales (units sold in 7 days, scaled to the horizon,
  at least 1) when that is more than the sizing rule gives. Under 35% it is
  no demand evidence and stops probes.

  Until 2026-12-15 any record under 35% over 10+ units dropped the item.
  Replayed then on the user's commodity posts on 116 of 12-07 to 12-14
  (`go test -tags replay -run TestReplayFlagP` in `packages/wow-trade/`
  with `REPLAY_CSV` set; each post priced at 110's floor in the 3 hours
  before it as the buy, sold after the cut and the 8h deposit, kept only
  where carry's per-unit, ROI and break-even rules pass; the record is the
  item's posts at the house in the 7 days before that had ended, and the
  fit is that of the 3 days before the post's day):

  | Own record at the post | Items | Units | Sold | Fit said | Return, one listing | 24h, unsold at cost | 24h, unsold at 0 |
  |---|---|---|---|---|---|---|---|
  | 35%+ | 155 | 12,063 | 59% | 59% | +30% | +46% | +34% |
  | none (under 3 units) | 214 | 1,960 | 34% | 49% | +18% | +20% | −23% |
  | under 35%, 3-9 units | 79 | 424 | 30% | 36% | +19% | +27% | −38% |
  | under 35%, 10-19 units | 40 | 363 | 26% | 47% | +20% | +24% | −23% |
  | under 5%, 20+ units | 11 | 340 | 25% | 35% | +6% | +3% | −84% |
  | 5-35%, 20+ units | 29 | 1,071 | 69% | 58% | +47% | +64% | +58% |

  The 24h columns relist each unit three times at its item's share sold in
  the band. Only the records under 5% over 20+ units mark items that don't
  sell, where the fit is too high (Greater Mystic Essence: 0 of 56 sold over
  three posts while the fit said 55-76%; Steaming Stag Steak 0 of 42). Those
  of 5-35% over 20+ units are among carry's best, and under 35% over 10-19
  units do as well as items with no record, which carry buys. The sample is
  small (the dead band is 11 items, about 23g), the buy is the floor, not a
  real buy, and the posts are stock the user chose to relist. On 2026-12-02,
  before carry used the fit, the drop caught Elixir of Ogre Strength (0 of
  96 sold at the floor while partial fills showed about 100 bought a day);
  items the user sold out (Flank au Poivre 80 of 80) are the strongest
  evidence there is.
- **Probes (the epsilon).** An item that clears every price and
  faction rule but fails only the demand rules (too few fills, or under one
  unit at the sizing share of the horizon's buys), with no own record that counts and
  nothing held or listed, becomes a probe: 3 units (enough for an own
  record), grown until the line nets 35s, at most 20, else dropped. A
  probe needs at least one partial fill on the destination over the 7-day
  lookback (`ProbeMinFills`). In the same replay (above), probes of items
  with none sold 10% of their units within 72h and lost 1.18g each with
  leftovers at 0; with one fill 33%, with 2-3 36%, with 4-6 70%, with 7+
  82%. Real probes resting on one fill did better than that replay
  (Runn Tum Tuber, Blood Sausage and Westfall Stew sold out), since partial
  fills miss thin items bought whole, so the floor stays at one. Probes
  keep the market's p, and so they are bought even when they expect a loss.
  The plan buys them first out of the epsilon ([Allocation](#allocation)): most
  market buys over 7 days first, then cheapest. On 2026-12-06 (8h) 59 items
  were probes. The 4% epsilon (3.1g) bought 7 of them, led by Scroll of
  Intellect IV, Greenhouse and Target Dummy. Ranked by net × buys instead, it
  spent nearly all of it on 3 Gnome Skulls asked at 69g with no buys.

  An item whose last carry to the destination failed there is probed again
  only once the destination's demand has grown (the user's rule,
  2026-12-14; `ProbeRetryDemand`, `retry.go`). The last carry is the
  newest buy a carry plan to that house claims (journalator ledger's rule:
  the first plan by creation with the item, made at most 24h before the
  buy, whose buy limit the unit price doesn't exceed), probe or not; it
  failed when the user's own record at that house since the buy counts
  and sold under 35%. Its demand is the destination's real buys a day over
  the 7 days before the buy, from the plan record's evidence (kept since
  2026-12-10) or, for older plans, from the collector (`buys_before.sql`).
  A retry needs at least twice that now and the usual 3 fills in 4 hours.
  However long ago it failed. Without it a failed probe's record left the
  7-day lookback after a week and the item read as never tried: on
  2026-12-14 Mathystral Amulet Fragment, 0 of 18 sold on 116 from a Dec 6
  carry (its 9 sold on 110 at 34c), was probed again by two plans. That
  day, 86 of the 311 items with a carry to 116 had a failed last carry.
- **Deposits at the check interval.** An unsold listing loses its deposit
  whether it expires or is cancelled to reprice: cheap where the deposit is
  a few copper, dear where the vendor price is high. From 2026-11-29 to 12-02
  the user lost 17.35g in deposits against 30.7g net, mostly on 8h and 24h
  listings on 116 and on cancels to reprice:

  | Item | Vendor sell | 24h deposit on 116 | Deposits lost | Sold |
  |---|---|---|---|---|
  | Advanced Target Dummy | 25s | 75s each | 7.0g | 5 of 36 posted (5.1g) |
  | Solid Dynamite | 3.5s | 10.5s each | 2.1g | 40 of 120 |
  | Explosive Sheep | 10s | 30s each | 1.5g | 22 of 48 |
  | Frost Protection Potion | 3s | 9s each | 1.4g | 2 of 49 |

List at the floor: on a commodity, matching it puts you next in line
([Which listing sells first](#which-listing-sells-first)).

## Bargain method

Underpriced gear copies sell fast. In the replay of 12-02 to 12-05 under the
gear screen's live rules (`packages/wow-ah/deploy-research/gear/mispricereport.py`,
measured 2026-12-06 on the deep-model replay's candidates), of the copies
bought at 35% of their fair price or less (fair: the lower of the peer and
network prices on the sell house), 61% had been listed in the hour before and
58% were gone in the hour after. The collector, up to an hour old, and a plan
run about 2 minutes after a scan see too few of them, so the addon looks for
them itself the moment a scan ends.

- **The bargain table** (`wow-trade values`; `AuctionatorNeutralHouse_Values`):
  for every gear key with enough real sales on 110 (5), at each house it
  may be scanned at, the most worth paying for a copy resold on 110: bought
  on 110 itself, or at Booty Bay (116→110). Its list price is the expected
  sale price the advice relists from ([In-game advice](#in-game-advice)):
  the median of the real sales of the last 48h (`BargainRecentH`; a key with
  fewer than 3 is left out, `BargainMinRecent`; the user's rule of
  2026-12-12, set to 3 on 2026-12-14), at most what similar gear sells for
  (the gear model's `values.csv`). Its cap is at most half of that
  (`BargainMaxShare`) and half of the key's 24h median floor at the house
  scanned (`BargainMaxFloorShare`), within the gear rules' own buy limit at
  that list price (35s net, deposits at most half the net over the horizon,
  10% ROI and 10% expected return) and the item cap. Grey and white items
  ([How gear picks are made](#how-gear-picks-are-made)) and keys already
  held or listed are left out.
- **What the first list taught** (2026-12-06, the user's review of the
  16:00 list, 34 lines at 110): six were 110→116 lines priced at or above
  110's own floor (Big Bronze Knife at 38s, with 59 of 60 copies on 110
  near it), cheap only against Booty Bay's thin market (3-6 sales in 48h);
  four were at 110's floor after it fell (Praetorian Boots: sales at a 4g
  26s median before, 2g 28s in the last 48h), priced from five days of
  sales; one was a grey starter item (Apprentice's Pants). The other 23 were
  at 13-41% of their key's 24h floor on 110. The floor and 48h rules and
  dropping 110→116 keep 18 of those and none of the 12.
- **How many recent sales a key needs** (measured 2026-12-12 on collector
  data 12-01 to 12-12, house 110, strict sales; the user's review of green
  gear of level 55+). For keys with 3+ real sales in 48h, the 48h median was
  within 7% of the next 48h's median for suffixed greens of level 55+ (no
  bias; 20% for greens under 45), 90% of them sold again within 48h, and
  11% of their strict sales were followed within 2h by the same key at the
  same price (a likely cancel and repost; the same at every level). A
  replay bought every copy listed at or under half its key's 48h median,
  one per key a day, listed it there for 48h with 110's deposits, and
  vendored it unsold:

  | Real sales in the 48h before | Greens under 45 | Greens 45-54 | Greens 55+ |
  |---|---|---|---|
  | 3-4 | +3% (7,805 buys) | −17% (1,200) | −5% (278) |
  | 5-7 | +62% | +14% | +37% |
  | 8+ | +134% | +27% | +76% |

  Return on the buy. The replay leaves out the table's floor, peer and
  buy-limit caps and settles on strict sales, which undercount our own
  copies' sales: both make it pessimistic. Within
  greens of 55+, copies bought at 40-50% of their median broke even and
  cheaper ones returned 18% or more. The bank alt's 16 lots of such greens from 12-06 to 12-12:
  13 of the 14 finished sold, +31g on 47g.

  The bank alt's own bargain lots disagree with the replay (measured
  2026-12-14: `journalator ledger` lots of method `bargain` bought 12-11
  15:30 UTC to 12-14, each key's real sales on 110 in the 48h before the buy
  counted with the table's rule on the gear model's `work.duckdb`):

  | Real sales in the 48h before | Lots | Sold | Cost | Realised | Return |
  |---|---|---|---|---|---|
  | 0-2 | 37 | 37 | 29.6g | 51.1g | +173% |
  | 3-4 | 39 | 38 | 27.3g | 46.0g | +169% |
  | 5+ | 22 | 22 | 6.7g | 22.2g | +330% |

  Those are the lots bought before the table needed 5 (2026-12-12, 10:27
  Pacific). With 5 the bargain lists fell from 20 lines and 15.6g under cap a
  list (31 lists, 12-09 to that change) to 3 lines and 1.8g (23 lists to
  12-14), and bargain's realised profit from about 45g a day to 27g. On
  12-14 the table had 1,338 keys at 5 and 4,115 at 3. So a key needs 3 (the
  user's call, 2026-12-14); whether it needs any recent sales at all is open
  (ait nix-g01HJ.13).
- **Copies ahead** (measured 2026-12-12 on collector data 11-29 to 12-12,
  house 110, the user's question whether to buy a bargain with several cheap
  copies listed). The same replay (4,701 buys of every gear quality, 12-01 to
  12-10, at or under half the key's 48h median with 5+ real sales, one per
  key a day; listed at the median for 48h with 110's deposits, sold at the
  first strict sale at or over it, vendored unsold), split by the other
  copies of the exact key listed under the median when bought, the copies
  ours sells after:

  | Copies ahead | Buys | Sold in 48h | Return |
  |---|---|---|---|
  | 0 | 3,566 | 75% | +49% |
  | 1 | 634 | 63% | −4% |
  | 2 | 219 | 56% | −5% |
  | 3-4 | 168 | 51% | −29% |
  | 5-7 | 58 | 47% | −46% |
  | 8+ | 56 | 36% | −71% |

  It held in both halves (12-01 to 12-05: +40% with none ahead, −41% with 3+;
  12-06 to 12-10: +60%, −43%). The price paid changes it: bought at 35% of
  the median or less, +147% with none ahead, +73% with 1-2, +25% with 3+;
  bought at 35-50%, +7%, −34%, −56%. Skipping only the copies over 35% with
  any copy ahead made 596g on 1,197g (50%), against 472g on 1,501g (31%) for
  buying all, and 482g for skipping only keys with 5+ copies under the cap
  (30 buys). The scan holds only each key's cheapest copy and count, so the
  plan bar (`PlanBar.lua`) checks this when it opens the bargain: a copy
  over 35% of the list price with another copy of its suffix under the list
  price is a skip ("N under list: skip").
- **In game:** when an Auctionator scan of the whole house ends (its Scan
  button, or the Homelab tab's full scan), `Bargains.lua` compares every
  scanned key's lowest price with the table and makes the shopping list
  "Bargains: <Mon D>, <HH:MM>" of the keys at or under their cap, biggest
  discount against the list price first, while their prices total within the
  bank alt's deployable gold. A chat line says how many and the best. A new
  list replaces the earlier bargain lists, and each listed item's tooltip
  says its cap and where to sell it.
- **Records:** every list is saved in the account's saved variables and, on
  the next `wow-trade` run that reads the ledger or the advice, written as a
  plan record (`<UTC>-bargains.json`, method `bargain`), so the ledger tags
  its buys and the advice lists them on the list's sell house at its price.
- **Why 50%:** replayed every 8h over 24h with the live rules, unsold copies
  marked at vendor (mean of 10 sale draws), gating the buy at a share of the
  fair price:

  | Max buy ÷ fair | All routes, 24h | Return per gold-day | 110→110 | 116→110 | 110→116 |
  |---|---|---|---|---|---|
  | none | +89g | +17% | +57g | +66g | −32g |
  | 70% | +94g | +18% | +61g | +67g | −32g |
  | 50% | +105g | +27% | +69g | +77g | −39g |
  | 35% | +91g | +68% | +50g | +47g | −6g |

  110→116 pays only at 25% or less (+3g), so the bargain table leaves it to
  the plan's gear screen. Ordering a short list by discount
  did not beat ordering by expected profit per gold in the replay (first 5
  lines a round: +11g against +18g), but the replay keeps every copy
  available to the end; the list goes by discount because the cheapest copies
  vanish first.
- **Refresh:** a user timer on talos writes the table hourly
  (modules/desktop/wow/bargain-table.nix), rerunning the gear model when its
  output is over 6 hours old; `plan` and `flags` rewrite it from a newer
  output. The game reads it at login or `/reload`.

## Queries

These run in DuckDB after `-init packages/wow-ah/duckdb/wow-ah.sql`.

### Hourly floor of chosen items

One row per item and one column per UTC hour: the lowest unit price (gold)
on one house. This shows whether a price held, jumped (a reset) or slid all
day (supply arriving). With more than a day of data, group by
`strftime(snapshot_time, '%a %H')` instead, to compare the same hour across
days.

```sql
PIVOT (
  SELECT item_id, strftime(snapshot_time, '%H') AS h, round(min(unit_price) / 1e4, 2) AS g
  FROM listings WHERE house = 110 AND item_id IN (11084, 16244) GROUP BY ALL)
ON h USING first(g) GROUP BY item_id ORDER BY item_id;
```

### Listings gone between snapshots (a rough sales proxy)

This counts listings that disappeared between consecutive snapshots, leaving
out those about to expire (`SHORT`). It also counts cancellations.

```sql
WITH s AS (
  SELECT DISTINCT house, kind, snapshot_time FROM listings WHERE house = 116),
s2 AS (
  SELECT *, lead(snapshot_time) OVER (PARTITION BY house, kind ORDER BY snapshot_time) AS nxt FROM s)
SELECT a.item_id, sum(a.quantity) AS units_gone
FROM listings a
JOIN s2 ON s2.house = a.house AND s2.kind = a.kind AND s2.snapshot_time = a.snapshot_time AND s2.nxt IS NOT NULL
LEFT JOIN listings b ON b.house = a.house AND b.kind = a.kind AND b.snapshot_time = s2.nxt AND b.auction_id = a.auction_id
WHERE a.house = 116 AND b.auction_id IS NULL AND a.time_left <> 'SHORT'
GROUP BY ALL ORDER BY units_gone DESC;
```

### Game data: who buys an item

These run after `-init packages/wow-ah/duckdb/wow-gamedata.sql` (add
`-cmd '.read packages/wow-ah/duckdb/wow-ah.sql'` for the recipes and
prices).

```sql
-- Where Turtle Meat comes from, and which quests need it.
SELECT * FROM gd_drops WHERE item_id = 3712 ORDER BY chance_pct DESC LIMIT 5;
SELECT q.quest_id, q.name, q.level FROM gd_quest_items JOIN gd_quests q USING (quest_id) WHERE item_id = 3712;

-- Who sells an item (price only where forever-db recorded it).
SELECT * FROM gd_vendors WHERE item_id = 8924;

-- A recipe item: the spell it teaches, the profession, and where it turns
-- yellow and grey.
SELECT * FROM gd_recipe_items WHERE name LIKE 'Recipe: Savory Turtle Stew';
```

Recipes that use an item, from the auction views:

```sql
SELECT recipe, profession, quantity FROM recipe_reagents WHERE item_id = 3712;
```
