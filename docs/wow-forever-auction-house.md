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
- **Deposit:** paid when listing, refunded when the item sells, lost when the
  listing expires or is cancelled. It is a share of the item's vendor sell
  price:

  | Duration | Faction house | Blackwater |
  |---|---|---|
  | 2h | 5% | 25% |
  | 8h | 20% | 100% |
  | 24h | 60% | 300% |

  The faction rates come from 8,746 postings (medium-high confidence). The
  Blackwater rates come from only 57 postings (low-medium confidence). The
  minimum deposit dropped from 1s to 1c on 2026-11-17 (US).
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

The test is under [Queries](#which-commodity-listing-sells-first).

In practice, on a commodity, matching the lowest price puts you next in line,
so there is no need to undercut by 1c. Anyone who posts later at the same
price goes ahead of you.

## Data sources

| Source | What it gives | Limits |
|---|---|---|
| Our collector: the WoW Forever MCP's auction tools, plus DuckDB over `s3://wow-ah` | Every listing of every snapshot with its `auction_id`, so partial fills, disappearances and stack depth | Starts 2026-11-29 04:26 UTC |
| The forever-ah MCP (forever-ah.com) | 14-day hourly or daily lowest and median per house (`us-110`, `us-116`, …); `sold_per_day_estimate`; 14-day `market_value`; lowest price on every house | Its sales estimate probably counts cancellations as sales |
| Game data: the WoW Forever MCP's game tools, plus DuckDB over `s3://wow-gamedata` | What items are for: recipes, quests, drops, vendors (see "Game data") | forever-db has no reagents; vendor prices are rare |
| The user's Auctionator scans: `journalator auctionator`, on talos | Per item, the minimum price and units available at the user's last in-game scan, and the low and high minimum for each day of the last few weeks | Only the house the user scanned, which the file does not record; saved only after /reload or logout |
| Item data from the game client: our addon's `ItemData.lua` (`AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA`), on talos; `nix run .#wow-addons -- item-data status`, and `item-data export DIR` for Parquet | Per item, the vendor sell price (what deposits are a share of), item level, required level, quality, class and slot; per gear item and random suffix, the suffixed name, `GetItemStats` and the tooltip lines | Gathered once per game build: the user types `/nh itemscan` at the Stormwind auctioneer (a full scan, `C_AuctionHouse.ReplicateItems`, which works only with the auction house open and once per 15 minutes), and gaps are filled with `nix run .#wow-addons -- item-requests FILE.tsv` (item id, bonus id). Login shows a pop-up on a new build, and a chat line counts listed items still without data. Saved only after /reload or logout |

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
- `history ITEM`: the same, per day, for one item;
- `posts` and `vendor`: the user's posting history and Auctionator's vendor
  price cache.

What a scan is:

- It is current to the minute it ran, where our collector is up to an hour
  old (Blizzard publishes about hourly).
- It holds only the cheapest unit price and the total units of each item,
  not the listings. A day's low and high are the lowest and highest of the
  minimums that day's scans saw, not a price range of the listings.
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
    before 2026-11-29 in `PvP Alliance` may mix both houses;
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

A buy list goes into the game the same way. `wow-trade plan` writes one
named "Plan: <Mon D>, <h:mmam/pm>"; a list made by hand uses
`nix run .#wow-addons -- buy-list FILE.tsv --name "<Type>: <Date>, <Time>"`.
Both write the AuctionatorNeutralHouse_BuyList addon. Each list is named by
its kind and the user's local (US Pacific) time, never UTC, e.g. "Plan: Dec
3, 10:59pm" or "Recipes: Dec 3, 8:01pm". After a /reload, the first
auctioneer opened turns it into an Auctionator shopping list, once per
list. Each item is an exact-name search, capped at the buy limit, and the
quantity is filled in Auctionator's commodity buy dialog. Item tooltips
show the cap and the planned list price. The cap is Auctionator's price
filter, which checks only an item's cheapest listing. Buying more units
goes up the price ladder, so the dialog's price per unit is what to
check.


For bulk work, copy the bucket locally. Skip `raw/`, which is most of the
size.

```sh
AWS_PROFILE=wow-ah AWS_DEFAULT_REGION=default AWS_REQUEST_CHECKSUM_CALCULATION=when_required \
  nix run nixpkgs#awscli2 -- --endpoint-url https://rgw.home.garvey.sh \
  s3 sync s3://wow-ah ~/wow-ah --exclude 'raw/*'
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
- **Markets get reset.** At 00:26 UTC on 2026-11-29, many items on 116 jumped
  4–8× within one hour, e.g. Greater Magic Essence went from 8s to 48s and
  Great Rage Potion from 10s to 40s. In the same 24 hours other items fell
  80–99%. That pattern points to someone resetting chosen markets, not a
  change across the house. Judge arbitrage on each item's 14-day floor, not
  on current asks.

  The same happens to auctions (recipes, gear) on 110. On 2026-11-30 the
  biggest 116 → 110 gaps were all buyout leftovers: Recipe: Mighty Rage
  Potion left 110 at 1–2g but was asked at 45.7g; Schematic: Gnomish
  Alarm-O-Bot left at 40s, asked at 4.56g; Lower Map Fragment had 633
  listings leave at 29–50s, then the floor stood at 11.39g. For auctions,
  price from the prices at which listings left, not from the current ask.
- **Vendors cap prices.** Where a vendor near the auction house sells the
  item, the auction price cannot stay above the vendor's. For example, Sly
  Garrett in Booty Bay sells Dust of Deterioration for 94c.
- **Faction-only demand stays on the faction house.** For example, Tough
  Condor Meat and Redridge Goulash are for an Alliance-only quest and recipe.
  Blackwater asks for them can be high without anyone buying.
- **Prices move through the day, but common goods have no weekly cycle.**
  forever-ah's 14 days on 110 (2026-11-15 to 11-29, two weekends) show no
  weekend discount worth trading. The daily median of Linen, Silk and
  Mageweave Cloth, Iron Ore, Strange Dust, Lesser Mystic Essence, Medium
  Leather, Peacebloom and Bruiseweed was no lower on weekends than midweek.
  Wool was about 5–10% lower, which the 5% cut and the capital tied up eat.
  Wool's hourly median stayed between 175c and 200c almost all week. Buying
  common goods at the weekend to resell midweek does not pay.

  What does fall hour after hour, as on Sunday 2026-11-29 from 04:26 to
  19:26 UTC, is one of two other things:
  - **New Forever items finding their price as supply grows.** Two new
    Leatherworking patterns went from 11–15g to under 1g that day, Recipe:
    Mighty Rage Potion from 33g to 2g 90s, Brilliant Chromatic Scale from
    3g 71s to 95s, and Burning Charm from 13s to 4s. This is a slide over days
    or weeks, not a daily dip that comes back.
  - **A reset wearing off.** Other sellers undercut a bought-up market back
    down (see "Markets get reset").

  Some items trend over weeks instead. Lesser Mageblood Elixir went from
  about 6.9s to 14s and Lesser Arcane Elixir from 8.8s to 17s over those
  14 days, and Kingsblood, their herb, from 2s to 3.4s. Kingsblood was also
  bought up in bursts: around 20:26 UTC on Tuesday and Thursday and 14:26 on
  Saturday its floor jumped to 4.6–6s, then fell back within hours. Three
  bursts do not make a pattern; check for more once the collector has weeks
  of data.

  So:
  - A price that falls all day is not a mispricing to flip. Buy the dip only
    where the price held for hours and a few cheap listings now sit below a
    wall at the old level.
  - Judge a price against the item's own days-long history (its floor before
    any reset, and its trend), not against the last few hours. Once the
    collector has a few weeks of data, check for hour-of-day and weekday
    effects with the query
    [Hourly floor of chosen items](#hourly-floor-of-chosen-items), grouped by
    weekday and hour.
- **Craftsman's Writs are cheap on faction houses and dear on Blackwater.**
  Sealed writs drop widely and open into a random order. Players turn an
  order in for supply-faction reputation, which unlocks profession recipes,
  and dump the orders they can't fill. In late November 2026, writs cost
  20c–5s on 110 and held 20s–1g on 116 for two weeks, selling 1–5 a day each.
  By 2026-11-30 both had risen about tenfold: on 110 most writs left the
  house at 40s–1.5g (Earthen Silk Belt still at 1c–29s), and on 116 the
  few that left went at 1–4g (Goblin Rocket Fuel: 12 at 1.75–4g in 43h;
  Lesser Troll's Blood Elixir: 5 at 1.4–3g). Those are listings that
  vanished at LONG or VERY_LONG time left, so cancels are not ruled out.

## The daily cycle

Measured over 2026-11-29 04:26 to 12-02 01:04 UTC (about three days): every
commodity listed in at least 90% of hourly snapshots (1,320 items on 110, 846
on 116). Each hourly floor is taken relative to the item's median over the 24
hours around it, which removes trends, then averaged over items per hour. The
shape repeats from day to day: the hourly profiles of different days
correlate 0.82–0.88 on 110 and 0.64–0.84 on 116, and the standard error per
hour is about 1%. Weekday effects need more weeks of data. Hours below are US
Pacific (UTC − 8).

| Pacific time | 110 floor | 116 floor | Units listed (both) |
|---|---|---|---|
| 8–11pm | lowest, about 0% | about 0% | highest, +5–12% |
| midnight–4am | +0.5–3% | lowest, about −1% | falling |
| 5–9am | +3–4% | about 0% | lowest, −17 to −24% |
| 9am–3pm | highest, +4–5% | rising to +3–4% | recovering |
| 4–7pm | +1–4% | 0–4% | back to average |

- **Why:** new listings peak in the US evening (about 31,000 an hour on 110
  at 8pm, against 15,000 at 3am). Overnight, listings expire and nobody
  reposts. Buying stays flat on 110 (375–450 partial fills an hour all day),
  so the thin morning books cost buyers more. On 116, buying runs from about
  125 fills an hour at 2–4am to about 195 at 4–7pm.
- **For carries, 110 → 116:** buy on 110 in the US evening, about 5% cheaper
  than midday. Post on 116 in the morning, when about a quarter fewer units
  sit ahead of you, so that your listings are up through the afternoon and
  early evening, when prices and buying peak.
- **The swing is wider for some types:** reagents, elemental, herbs, Consumable
  Other, parts and enchanting materials swing 15–30% over the day; food,
  elixirs, potions, cloth and junk 2–10%.
- **Single items do not cycle reliably.** The median item's floor is about
  1% lower in the evening than at midday, which is less than the cut. The
  items with the biggest evening–midday gaps (Mithril Casing, Greater Frost
  Protection Potion, Waylaid Crate: Apprentice Fabrics, Relic Coffer Key)
  are buyouts: someone clears the cheap end at some hour, mostly in the thin
  Pacific morning (Mithril Casing went from 22s to 200s at 10am on 12-01),
  and the floor decays over the next hours as sellers undercut it. Being a
  seller while such a spike decays pays; buying in the evening to resell at
  midday on the same house does not.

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

110 ranks the types the same way, at similar levels. Ammunition has almost no
undercutting but trades at copper prices.

The ratio overstates types listed in tiny stacks, because its buys count only
partial fills and a 1–3 unit listing is mostly bought whole. Elementals are
listed 1–3 at a time: counting whole-listing buys too, their ratio is about
3–5, not 34. Herbs (median new listing 3 units) are inflated the same way.

Single-item auctions on 116 (gear, recipes, bags, pets) mostly expire. In the
same window only 20–35% of listings, by subclass, disappeared at LONG or
VERY_LONG time left, which is an upper bound on sales. The user's own
listings agree: recipes sold 0 of 34 posted and pets 1 of 10.
wowfah's EU-weighted data for 24–30 Nov has recipes at 22.5% bought and
77.5% expired, against 51% bought for trade goods and 40% for consumables
(<https://wowfah.com/reports/wow-forever-auctions-sold-or-expired>). Trade
goods sell, but against the most competition.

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

Measured on 116 from 2026-11-29 05:26 to 12-04 01:04 UTC (110 hourly
snapshots), one category at a time. Raids had not opened yet; they open on
2026-12-09 (Barrow Deeps, Hyjal Summit, Onyxia's Lair, per third-party guides).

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
  recipe 800 → 500 → 666 → 275 → 217g) count as a string of sales.
- **Cross-house moves:** a seller clearing a market to post it on another
  house looks like a buy-out. Wool lots of 640–1,000 vanished from 116 and the
  same lot sizes appeared on the Horde house (113) that hour at a higher price.
  Check other houses before calling a sweep demand.
- **Repricing bots:** goods in many small stacks (cooking meats, bulk leather,
  cheap parts, ammo) are cancelled and reposted constantly; take the low end.
  Goods listed one at a time (Refined Deeprock Salt, Delicate Arcanite
  Converter, Arcanite Bar, gems, pets) can't show partial fills; take the
  middle or above.

### Gold per day on 116

About **30–34k g a day** changes hands; the 15% cut removes about 4.5–5k of it.
Day-to-day totals were flat across the window.

| Category | g/day | What drives it |
|---|---|---|
| Gear (armor, weapons) | 6.5–8k (~2,200 items) | Levelling upgrades at 30–49; median sale 99s; sales of 50g+ are 1% of items and about 1–2k g of the gold |
| Misc: quest items, pets, gems, bags, ammo, dyes | 3.5–4k | Quest turn-ins near Gadgetzan/Stranglethorn, Blasted Lands buffs, Cenarion Circle rep; whelplings ~140g |
| Metal & Stone | 2.4–2.8k | Blacksmithing/Engineering skill-ups; Arcanite (8–15 bars a day, transmute-capped) |
| Alchemy consumables and Consumable Other | ~2.7k | Levelling potions; Waylaid Crates, camp objects and writ orders (~0.7–1.8k of it) |
| Herbs | 2.2–2.6k, rising | ~10 alchemists levelling a day; raid herbs climbing (Black Lotus 12 → 17g) |
| Recipes | 2.0–2.5k (600–750 a day) | 57% endgame drops (flasks, Crusader, epic plans), 32% new Forever drops |
| Leather | 1.9–2.5k | Salt and Cured Rugged Hide nearly half; hide ≈ salt ÷ 2 + the cut |
| Food & cooking | 2.0–2.2k | Well Fed's +5% XP: levellers at 25–44; neutral-town cooking quests |
| Engineering (parts, explosives, devices) | 2.0–2.2k | Delicate Arcanite Converter ~22 a day at 45–48g (40–47%); skill-up parts |
| Enchanting (mats, armor kits) | 1.9–2.3k | Greater Eternal Essence a third; ~5 enchanters levelling and 15–30 major enchants a day |
| Elemental | 0.7–1.0k | Craft reagents; much of the rest is reset sweeps; Essence of Water the clean market |
| Cloth | 0.75–0.85k | First Aid and Tailoring levelling; prices pinned at vendor ÷ 0.85 |

### Who comes to 116, and why

116 does about 15–20% of the Alliance house's (110) trade in most categories
and roughly 7–10% of 110 and 113 (presumed the paired Horde house: the
collector numbers houses in blocks of three, Alliance 110–112, Horde 113–115,
Blackwater 116–118) together. Its buyers pay for convenience: 116 prices run a
median 1.3–1.8× 110's, and the ratio falls with value (engineering: 1.27× at
1g+, 2.3× under 5s), because carries close the gap on dear goods.

- **Location sets the share.** Blackwater serves Booty Bay, Gadgetzan and
  Everlook. Gear for levels 30–49 (Stranglethorn, Tanaris) sells 31–36% as
  much on 116 as on 110, against 14–19% below 30 and 4% at 60. Quest goods for
  quests in Gadgetzan and Booty Bay outsell 110 (Wastewander Water Pouch 452
  against 147 a day; Alterac Swiss 676 against 289 for the Gadgetzan cooking
  quest). Leathers skinned near Gadgetzan and metal (the house nearest
  Winterspring and Mount Hyjal) reach 25–40%.
- **Raid and PvP consumables stay on the faction houses.** Flasks, Mongoose,
  Greater Protection potions and explosives sell 0–2% as much on 116 (Goblin
  Sapper Charge 102 / 99 / 1.5 g a day on 110 / 113 / 116). Alchemy's 116
  share falls from 13–15% below level 40 to 0.7% at 50+.
- **Faction-only demand stays home:** Tough Condor Meat 17 a day on 116
  against 123 on 110; Favor for Krazek is Alliance-only.
- **116 can lead where both factions dump goods:** Waylaid Crates (47% of
  110's gold), pets (47%), Wool (Horde's house is dearer).

### Demand model

Units of an item a day on 116 ≈ Σ over its uses of (characters doing that use
a day) × (units per use) × (share bought rather than farmed) × (116's share).
The uses that explain most of the flow:

- **Levelling**: gear, Well Fed food (about 4 an hour while levelling), potions,
  quest items. Scales with player-hours in each level band; 116's share peaks
  for levels 25–49.
- **Profession skill-ups**: herbs, cloth, leather, bars, dust, parts and cheap
  recipes. Fits at 116: ~10 alchemists, ~5 enchanters, 6–8 leatherworkers at
  150–200, ~5 Thorium-bracket blacksmiths a day.
- **Endgame crafts**: Arcanite, Greater Eternal Essence, Cured Rugged Hide,
  Delicate Arcanite Converter, endgame recipes. Capped by cooldowns
  (transmutes, Salt Shaker 71h, Mooncloth).
- **Forever systems**: writ orders (about 1g each on every house), Waylaid
  Crates, camp objects, cloth-donation factions.

Price ≈ max(vendor sell ÷ 0.85, the faction-house price ÷ 0.85 + a carry
premium), capped by any vendor near the house (Black Lotus 50g at the
Riverglades Black Market).

### What should change

- Raids from 2026-12-09: Arcanite, Heavy Thorium, Fel Leather, Pristine
  Scale, Cured Rugged Hide, Greater Eternal Essence, raid herbs and level 45+
  food up; Nexus Crystal down as raid epics are disenchanted. Raid consumables
  mostly on the faction houses.
- The population levelling past the 20s (median character level 22 at the
  start) moves gear demand on 116 through the 30s and 40s, then to the faction
  houses at 60. Low-tier mats and levelling food fade.
- Re-measure after the raids open and with weeks of data (weekday cycle).

## Gear demand

Gear buyers on our houses look like players using the CheapUpgrades addon:
upgrades for their spec and level, ranked by gain per gold.
`packages/wow-ah/gear-model/` re-implements that scoring for the popular
levelling specs, gives every listed gear item and suffix demand features,
and backtests them. Its README says how to re-run it after a patch. Measured
on 2026-12-02 over 2026-11-29 to 12-03:

- **Data:** Battle.net has records for only about a third of the gear ids
  that get listed (1,594 of 4,759). The GearQuest Forever addon's item-stat
  table fills in almost all the rest. About 43% of gear listings carry a
  random suffix. Their stats come from Wowhead's Forever tooltips plus a
  scaling rule (the README's "Random suffixes").
- **Who plays what:** the 60.tools census (2.58M characters at level 10+) and
  Raider.IO talent shares put Hunter (15%, Beast Mastery) first, then
  Paladin (14%, Retribution), Druid (12%, Feral) and Warrior (11%,
  Protection to about 40). Paladin and Shaman exist on both factions. The
  median character was level 22, and about 5% were 60.
- **CheapUpgrades:** compares an item with the best gear the player owns,
  lists it if the gain is at least 2%, caps price at 50g by default, and ranks
  by gain ÷ (price + 0.15 × max(50s, L² × 2.5s)). Unless the player picks a
  spec, it uses the class's first spec, so Paladins default to Holy and
  Priests to Discipline.
- **Sales:** on 110, bots cancel and repost gear every hour, often under a
  different suffix, and vendor-flippers buy near the vendor price. Count a
  sale only when a listing vanishes at LONG or VERY_LONG time left, no
  listing of the same item (any suffix) reappears within ±15% of its price,
  and the price is above 1.25× vendor. Over the 4 days that gave about 85k
  sales on 110 and 13k on 116. Of new gear listings, 10.8% on 116 and 5.0% on
  110 sold within 8h.
- **What predicts a sale:** whether the listing is CheapUpgrades' headline
  pick (best gain per gold) for many players at its price. Trained before
  12-01 16:00 and tested after, it raised 116's per-listing AUC from 0.723
  to 0.740 (gradient boosting 0.727 to 0.764) over a baseline of price,
  levels, quality, slot and listing counts. The top tenth of listings sold
  32.8% of the time against 29.9%. On 110 it added almost nothing (0.004
  AUC). Price, the number of listings of the same item and quality matter
  more. Being an upgrade for some players at all adds little. Without the
  suffix stats the features added nothing.
- **Suffixes set the price, and the market agrees on which.** Within an
  item, the suffix explains 55-64 % of the spread in sale prices. The same
  suffixes command a premium on every item: of Shadow Wrath 3.8x the
  item's average, of Frozen Wrath 2.0x, of the Tiger 1.4x, of Agility 1.4x;
  of Stamina, of the Owl and the Protection suffixes sell at about 0.6x.
  Learned before 12-02 and tested after, this per-suffix premium predicts
  prices on 110 (r 0.48) and, at half strength, on 116 (r 0.32). The gear
  model's own value of a suffix explains about 1 %.
- **Suffixed sales are spread thin.** On 116, suffixed gear is 40 % of
  gear sales but spread over about 20,000 item+suffix variants; only 118
  had 3 or more sales over 2026-11-29 to 12-04. The model pools a suffix's
  history over its item for 110->116 picks (gear-model README, "Suffixed
  items on 116").
- **Price moves:** the model barely helps (24h R² 0.145 to 0.160 on 116).
  A price reverting toward its own median does most of the work.

So gear flips are a small, selective trade. Take items with their own
history of sales on the destination, list just under the cheapest, and
check that the predicted sell-through beats the 8h deposit's break-even.

### How gear picks are made

`wow-trade gear` runs the model on refreshed inputs and applies these
rules; `--reuse` re-checks its last output after a new scan. The rules so
far, and why:

- **At least 35s net per sale.** The user's minimum: 50s from 2026-12-03
  (smaller gear flips are not worth the trips and the attention), lowered
  to 35s on 2026-12-04 with the click-worth rule below.
- **Expected profit at least 10% of the gold at stake per listing**
  (expected ÷ (buy + deposit)). On 2026-12-04 the plan offered one gear
  pick, Stonerender Gauntlets: 27g90s to buy, a 36% sell chance, 60s
  expected per 8h listing (2%), and 42% of the bankroll on one auction.
  It cleared the minimum net and break-even, so only this rule drops it.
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
- **Treat the model's sell chance as optimistic.** For Lei of Lilies it
  predicted 56% per 8h, where the item's own history on 116 was 25%.

### Experiment log

Gear trades and what the model predicted, for checking against
Journalator. Predictions are per 8h listing on the destination.

The deposit column is what the game charged for the 8h listing on 116.

| Listed (UTC) | Item | Route | Bought at | Listed at | 8h deposit | Predicted sell / 8h | Break-even | Net if sold | Outcome |
|---|---|---|---|---|---|---|---|---|---|
| 2026-12-03 06:18 | Shadoweave Robe | 110→116 | 1g33s | 4g30s90c | 57s38c | not scored (picked by hand from vanish prices) | 20% | 2g33s | sold 14:23 (8h05m); net 2g33s27c, as predicted |
| 2026-12-03 07:02 | Scarlet Gauntlets | 110→116 | 3g00s | 7g54s | 34s03c | 26% | 9% | 3g41s | expired unsold after 8h (mail collected 2026-12-04 00:58; lost 34s03c); relisted on 116 at 10g00s |
| 2026-12-03 07:02 | Lei of Lilies | 110→116 | 6g70s | 11g10s | 1g30s | 56% (own history 25%) | 32% | 2g74s | expired unsold after 8h (mail collected 2026-12-04 00:58; lost 1g30s); held |
| 2026-12-03 07:03 | Blue Suede Shoes | 110→116 | 96s79c | 2g45s | 96s65c | 14% | 46% | 1g11s | sold 14:23 (7h20m); net 1g11s46c, as predicted, despite the 14% forecast |
| 2026-12-03 07:04 | Minor Recombobulator | 110→116 | 69s98c | 1g50s | 6s | about 25% | 9% | 58s | expired unsold after 8h (mail collected 2026-12-04 00:58; lost 6s); 4 listed under it at 1g43s by then |
| 2026-12-04 ~01:30 (planned) | Outrider's Gloves | 110→116 | ≤3g59s | 9g25s | 46s57c | 25% (own history 13%) | 10% | 4g27s | pending |
| 2026-12-04 ~01:30 (planned) | Ogre Magi's Mantle | 110→116 | ≤1g45s | 5g25s | 59s45c | 18% (own history 30%) | 16% | 3g01s | pending |
| 2026-12-04 ~01:30 (planned) | Feet of the Lynx | 110→116 | ≤5g00s | 7g94s | 10s75c | 17% (own history 21%) | 6% | 1g75s | pending |
| 2026-12-04 ~01:30 (planned) | Magefist Gloves | 110→116 | ≤1g20s | 3g00s | 3s55c | 22% (own history 22%) | 3% | 1g35s | pending |
| 2026-12-04 17:40 | Selenium Chain of the Boar | 110→116 | 99s | 3g29s (plan said 2g79s08c, the 25th percentile; the user took about the median, 3g27s) | 52s82c | 41% at 2g79s (model; sales pooled over 8 suffixes, none listed on 116) | 23% at 3g29s | 1g81s | pending |

What the first listings taught (2026-12-03):

- **Deposits for items without a Battle.net record ran well above our
  estimate.** The model estimates a missing vendor price from item level and
  quality. Lei of Lilies was charged 1g30s against an estimated 75s,
  Scarlet Gauntlets 34s against 19s, and Blue Suede Shoes 96s65c against 0.
  Blue Suede Shoes then needs 46% sell-through per 8h to break even, which
  its predicted 14% does not reach. Battle.net had no record for Lei of
  Lilies or Scarlet Gauntlets, and gave Blue Suede Shoes a sell price of 0.
- **Wowhead's Forever tooltip has the true vendor sell price.**
  `https://nether.wowhead.com/forever/tooltip/item/<id>` shows "Sell
  Price", and for all four items listed that day it equalled the deposit
  charged to the copper: Lei of Lilies 1g30s, Scarlet Gauntlets 34s03c,
  Blue Suede Shoes 96s65c, Shadoweave Robe 57s38c. That also confirms the 8h
  deposit on Blackwater is exactly 100% of the vendor sell price. Take the
  deposit from there for any item whose Battle.net sell price is missing or
  0. Auctionator's vendor price cache had none of these items.
- **The gear model now takes sell prices and stats from the game client.**
  Rebuilt on 2026-12-03 from `wow-addons item-data export` (the 06:24 scan
  at 110: 8,717 items, 25,767 gear variants) plus Wowhead tooltips for the
  344 listed items the client never loaded
  (`packages/wow-ah/gear-model/README.md`, "Item data"). Battle.net had no
  sell price for 3,976 of the 5,189 armor items recorded. On the candidates,
  the old estimate (already ×1.25) was a median 21% under the true deposit,
  and 66% under at the 90th percentile; Lei of Lilies and Blue Suede Shoes
  drop out at their real deposits. The client's exact stats cover 85% of
  gear sightings on 110 and 83% on 116 in 2026-11-29 to 12-03; the suffix
  rule they replace was exact on every stat for 83% of 19,142 variants.

## What our models cover

Measured on 2026-12-04 over 2026-11-29 08:00 to 12-04 02:04 UTC, with the
sale counting of "How sales were counted". Of 116's sales by gold:

| Kind | g/day on 116 | Our model |
|---|---|---|
| Gear (with the gear ids Battle.net has no record of) | ~10.5k | the gear model (`wow-trade gear`) |
| Commodities whose 116 median floor × 0.85 beats 110's by 1.5s+, with fills in 4+ hours | ~13.9k | `wow-trade carry` |
| Commodities without that gap, raw (herbs, cloth, leather, cooking meat) | ~9.3k | none |
| Commodities without that gap, crafted (bars, cured hide, bolts, transmutes) | ~6.8k | `crafting_cost`, one recipe at a time |
| Recipes, pets, bags | ~3.5k (110: ~20k) | `wow-trade recipes` |

### Recipes, pets and bags

Recipes sell steadily on both houses (on 110 about 15.7k g a day; on 116
about 2.6k), and 116 pays a median 2–5× 110's sale price for the same recipe.
The user's own recipe posts sold 0 of 34 because they were priced above
what the item sold for on 116, or the item hardly sold there: Pattern:
Mender's Leather Shoes was posted at 1.9–4.9g where 116's 3 sales went at a
median 1g; Prairie Wolf Pup Carrier at 4.2–5.7g against a 2g median;
Recipe: Redridge Goulash (an Alliance recipe) at 44s against 30s.

`wow-trade recipes` applies this rule. It counts a sale as the cheapest copy
vanishing at LONG or VERY_LONG time left with no cheaper copy within 6h, at
most one per item per hour, and leaves out repost-like sales (another copy
at a price outside ±15% with the same price ending within 6h).

A rule that worked, backtested with a split at 2026-12-01 20:00 UTC:

- take items with at least 8 cheapest-copy sales on 116 in the ~60h before,
  on 2+ days;
- buy the cheapest copy on 110 (at most 10g); list on 116 at the median of
  those sales;
- require net (list × 0.85 − buy) ≥ 50s (35s since 2026-12-04), and the 8h
  deposit ≤ a third of it.

15 items qualified. 9 sold within 24h and 11 within 48h, at or above 95% of
the list price: 13.7g net on 23.7g invested, less 3.5g of deposits lost on
8h listings, 43% over 48h. A looser rule (3+ sales) picked 55 items and
returned 6%: thin recipes rarely sell twice. Each pick is one unit; the next
unit of the same recipe waits for the next buyer.

### Crafting margins

`crafting_cost` prices one recipe at the latest snapshot. Screening every
recipe by day (reagents at 110's daily median floor or a recorded vendor
price, the product at the destination's daily 25th-percentile floor, after
the cut), with margins positive on all 6 days and fills in 6+ hours, finds
steady crafts. Almost all need skill 200–315:

| Craft | Sell on | Cost | Net | Real buys/day |
|---|---|---|---|---|
| Delicate Arcanite Converter (Eng 305) | 116 | 34.8g | 4.76g | 20 |
| Enchanted Leather (Enchanting) | 116 | 1.42g | 1.11g | 65 |
| Smelt Dark Iron (Mining, Black Forge) | 116 | 1.37g | 1.17g | 30 |
| Powerful Seaforium Charge (Eng 275) | 110 | 1.36g | 0.99g | 31 |
| Greater Arcane Elixir (Alch 300) | 116 | 1.44g | 1.11g | 14 |
| Steel Weapon Chain (BS 190) | 116 | 1.01g | 1.01g | 14 |
| Advanced Target Dummy (Eng 185) | 116 | 0.38g | 0.61g | 40 |
| SAF-T Tube (Eng 275) | 110 | 0.50g | 0.58g | 60 |
| Accurate Scope (Eng 200) | 116 | 0.29g | 0.47g | 23 |

Mooncloth and the transmutes show larger margins (Mooncloth 1.6g of
Felcloth into a 59g sale) but are cooldown-capped; check Forever's cooldowns
before trusting them.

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
floor. Fug Gur's gold and listings are outside it. Holdings come from our
addon's holdings snapshot (`nix run .#wow-addons -- holdings`), which records
bank, mail and each house's auctions as of the last visit there.

### Method registry

Each method has a screen that returns picks in one shape (item, key, route,
buy limit, quantity, list price, net, deposit, p of selling within the
interval and its source, tier, evidence). The registry is the `methods` list
in `packages/wow-trade/portfolio.go`.

| Method | Command | Rule | Status |
|---|---|---|---|
| carry | `wow-trade carry` | Commodities bought on one house and sold on the other, both directions: the [Arbitrage method](#arbitrage-method) | enabled; experimental until it graduates |
| gear | `wow-trade gear` | The gear model's candidates (`packages/wow-ah/gear-model/`), carried 110 → 116 or resold on 110; net at least 35s; expected profit at least 10% of buy plus deposit; enough real sales of the exact key (3 for 116, 5 for a 110 resale); the buy price checked per suffix against the latest Auctionator scan: [How gear picks are made](#how-gear-picks-are-made) | enabled; experimental; every trade logged in the [experiment log](#experiment-log) |
| recipes | `wow-trade recipes` | Recipes, pets and bags: one copy bought on 110 (at most 10g), listed on 116 at the median of its cheapest-copy sales; 8+ sale hours on 2+ days, net at least 35s, deposit at most a third of net: [Recipes, pets and bags](#recipes-pets-and-bags) | enabled; experimental |
| crafts | none yet | [Crafting margins](#crafting-margins) | registered without a screen; needs the characters' professions |
| unmanaged | | Holdings and buys no plan record claims, and own stock (posted with no buy) | not a method; reported, never targeted |

`wow-trade status` shows each method's live state. A new method is a new
asset class, never a variant folded into an old one: write its screen
(returning the shared pick shape), register it in `portfolio.go`, and
describe its rule here. It starts in the experiment slice.

### Allocation

- **Experiments:** unproven methods share a 15% slice of the bankroll
  evenly. While no method has graduated, every enabled method is an
  experiment and they split the whole bankroll evenly, each at most 50%.
- **Graduation:** a method is proven after at least 20 finished listings
  (listings that ended with a sale or expiry; one wholly cancelled to
  reprice does not count) over at least 3 days, with positive realised
  return after deposits. The days run from the method's first buy to its
  last event, within the bank alt's ledger, which starts on 2026-12-03
  (Fug Gur's trading before then is not in the bankroll).
- **Proven methods** split the other 85% in proportion to their 7-day
  realised return per gold-day (realised profit ÷ gold of cost × days held;
  trades that sell within hours give large figures, near 100%/day on the
  bank alt's first day), each
  capped at 50%. Share over the caps stays cash.
- **Demotion:** a proven method with a negative 7-day return goes back to
  the experiment slice.
- **Cash buffer:** 30% of the bankroll stays as gold (the user's rule; 10%
  until 2026-12-04). Deployable = free gold
  on the bank alt − the buffer, never below 0.
- **Rebalancing** happens through new buys only; nothing is sold to rebalance.
  `plan` offers each method with a positive gap (target − current) a share
  of the deployable gold proportional to its gap, capped at the gap, best
  expected profit per gold first within each pick's size cap. Gold a method
  can't absorb passes to the others by remaining gap; the rest stays cash.
- **Sizing:** at most 30% of the destination's real buys over the listing
  window, minus what is already listed and what the bank alt holds
  unlisted in bags, bank or mail (the user's rule; held stock counts so a
  plan run after a buy doesn't buy the same units again).
- **Click-worth (the user's rule, 2026-12-04):** every line must flow at
  least 35s if it all sells: per unit for items that don't stack (gear,
  recipes), per stack for carries. A cut-down line under 35s is skipped.
  The user keeps it while it costs under 30% of the expected return.
  Measured on 2026-12-04 (Alliance-only plan, 8h), against 4g88s
  expected with no minimum: 50s gave up 1g15s (23.5%, 11 lines dropped:
  recipes, bags and gear at 1-25s each, Fish Bowl ×6 8s, Waylaid Crate ×2
  42s, Frost Oil 5s); 35s gave up 47s (9.6%). The user chose 35s.
  `plan --min-net 0` measures it again.
- **Buy limit:** the most a unit may cost and still clear the minimum net
  (1s 50c), 10% ROI, the 35% break-even and the jump guard, not the price
  seen. On 2026-12-04 limits set at the snapshot price missed Enchanted
  Leather by 20c and Smoked Desert Dumplings by 1c an hour later.
- The user confirms the check interval (2h, 8h or 24h) and may cap a run
  (`--cap`). There is no budget question. They may also pick a carry tier
  (`plan --tier conservative|balanced|high`): carry's picks then come only
  from that table; the other methods are unchanged. `plan --md` ends with
  the three carry tables at the plan's budget.

### Plan records and attribution

`wow-trade plan` (without `--dry-run`) writes
`~/.local/share/wow-trade/plans/<UTC yyyymmddThhmmssZ>.json` and loads the
buy list `Plan: <Mon D>, <h:mmam/pm>` in Pacific time. `journalator ledger`
gives a buy to the first plan (by creation time) with an item of the same
id, created at most 24h before the buy, whose buy limit the unit price does
not exceed; other buys are unmanaged. The record format is in `journalator
ledger --help`.

### Wrong-house flags

`wow-trade flags` judges every item the bank alt holds or has listed. For
each house, the expected profit per listing = P × net − (1 − P) × deposit at
the check interval, with net after the cut and the unit cost. P is the
user's [own sell-through](#own-sell-through) for the item key on that house
when it counts, else the market's: for commodities from real buys, capped
at 95%; for auctions from the key's sales by the rule in "How sales were
counted" (at most one per key per hour), min(60%, sales per interval at or
above the price ÷ (copies at or below the price + 1)), and unknown with
fewer than 3 sales. Only sales at or above the price count: a buyer who
paid 75s would not have paid our 3g. Counting every sale put p at the 60%
cap for nearly every recipe on 116 (Formula: Enchant Gloves - Mining
listed at 3.15g with 25 sales at 75s-2.99g in a week: 60%, now 0%).
`wow-trade recipes` takes its p the same way, from the sales at or above
its list price.

- **move:** the other house expects more per listing.
- **stop:** both houses expect a loss; vendor or hold.
- **draining:** deposits lost on the item exceed its net so far (at least
  1s lost); relist only at a price that sells.

Each flag shows the gold per day it costs (deposits actually lost per day
on the item at its house over 7 days) and, for a move, the gain per listing.

### Own sell-through

Every command (carry, recipes, gear, plan, flags) uses one definition of
the user's own sell-through of an item key on a house: units sold ÷ (sold +
expired + cancelled), from Journalator over the last 7 days, every
character. A cancel counts like an expiry: its deposit is lost and the
listing did not sell. It counts, as the chance to sell in place of the
market's, once it rests on at least 2 listings and 3 resolved units at
that house; carry drops an item whose own sell-through there is under 35% over
at least 10 units. Lobster Stew on 116 on 2026-12-04: 5 listings, 3 sold,
0 expired, 5 cancelled to reprice, so 3 ÷ 8 = 38%. `journalator ledger`'s
`item_house` lines use the same formula for the bank alt over all time.

### Freshness gate

No analysis runs on stale data (the user's rule). `wow-trade fresh
--interval <i>` exits 1 and names what to refresh when:

- the bank alt's holdings snapshot (gold, bags, mail) is missing or over
  30 minutes old;
- the auctions at the house last visited are older than the check interval;
- Journalator's save is older than the holdings (2 minutes' slack);
- the local collector copy is over 2 hours old (`wow-trade sync`);
- with `--buy`, the Auctionator table of a house bought from (`--source`,
  default both) is not from today, or the file is over 30 minutes old. The
  file's age alone proves nothing: every `/reload` saves it, with the
  other house's old table inside.

The fix is nearly always: on Bankalt Gur, open the mailbox, open the
auctioneer, then `/reload`. The other house's auctions are its last snapshot
plus Journalator's events since; ask for a visit when they are older than
one check interval. `plan` runs the gate and stops (exit 1) when it fails.
Before writing, `plan` runs the buy check on each house its picks are
bought from: a stale table stops a written plan, and a dry run only notes
it. `plan --source 110|116` keeps only the picks bought on one house;
`--no-scan` writes without a fresh scan when the user asks to buy on the
collector's prices.

## Arbitrage method

`wow-trade carry` implements this method for every commodity, in both
directions (110 → 116 and 116 → 110), and prints the picks as three tier
tables (`--md`). The steps below are its reasoning. It takes the settled
floor over the last 24h, drops an item whose settled floor is more than 35%
above its earlier daily floors (it pays only at a jumped price), and, for
one within 10% of that limit, requires the margin at the earlier floor too
(the buy limit is set there). It drops picks with ROI under 10%, items sold
by a vendor in a destination town (Booty Bay, Gadgetzan, Everlook for 116)
or by generic reagent, fishing and trade-goods vendors, and items whose
demand is faction-only (step 7).

This method chose Unstable Trigger, Goblin Rocket Fuel and First Aid Kit for
110 → 116 on 2026-11-29. The user bought them on 110, listed them at the
recommended 116 prices, and all three sold within hours. The same day, an
earlier method priced Greater Magic Essence and Blue Power Crystal from the
current asks right after a reset, and nothing sold (see "Markets get reset").
The difference is in steps 2–4.

1. **Screen every commodity at once** (`wow-trade carry`; the query
   [Cross-house flips with real buys](#cross-house-flips-with-real-buys) is
   the same screen by hand). It applies steps 2–6 and 8. Gear and writs
   are auctions, and a partial fill can't happen to a single item, so judge
   those by hand with `item_demand` and the relist check in step 3.
2. **Price the sale at the destination's lowest floor since it settled, not
   at the current ask.** Take the minimum of the hourly floors over the hours
   since any reset, and require the highest of them to be within about 35% of
   that minimum. A price that jumped (Goblin Rocket Fuel went from 26s to
   35.7s at 08:00) is priced from before the jump. An item that pays only at
   the jumped price is dropped.
3. **Count only real buys as demand.** A commodity partly bought between two
   snapshots, with the same auction id and a smaller quantity, is a sale.
   Listings that vanish whole may be cancels, expiries or one seller's
   repricing. Require at least 3 partial fills, in at least 4 different hours.
   For auctions, a listing last seen at MEDIUM time left has mostly expired,
   and 5–8 listings vanishing while 5–8 appear at the same price in one hour
   is a relist.
4. **Price the buy by walking the source's listings** for the quantity
   wanted, not from the single cheapest listing, and require at least 1.5s
   net per unit at the sale price from step 2: price × (1 − cut) − buy.
5. **Check the vendors.** If a vendor sells the item (`gd_vendors`; ignore
   "Mister Graphed, Agent of the Black Market"), the AH price holds only
   while the vendor is out of stock, especially if the vendor is in the
   destination's town. Bronze Tube (8s at engineering vendors, one of them in
   Booty Bay) and Dust of Deterioration (1s at poison vendors) were dropped
   for this reason.
6. **Size each buy to demand.** Buy at most 30% of the destination's real
   buys over the listing window (the same hours of the day, the check
   interval long), minus what the user already has listed there and what
   the bank alt holds unlisted (the user's rule). Units already listed at the floor are a reason to take less: First
   Aid Kit had about 28 units bought on 116 in a day and 108 listed.

   Then check the user's own Journalator logs for each pick:
   - **What they already have listed.** Posted units minus units sold and
     expired come off the cap. Some of the units "at the floor" may be the
     user's own.
   - **Their own sell-through** ([Own sell-through](#own-sell-through)). If
     they sold few of the item at the floor price, drop it, whatever the
     real buys say. On 2026-12-02, partial
     fills on 116 showed about 100 Elixir of Ogre Strength and 40 Mightfish
     Steak bought a day, yet the user had sold 0 of 96 and 10 of 70 at the
     floor. Items they sold out (Flank au Poivre 80 of 80, Troll's Blood
     Elixir 8 of 8) are the strongest evidence there is.
7. **Find who buys it.** Run `item_demand` and `game_item` on the survivors.
   Demand that only Horde has (Horde quests, Horde-only recipes) is a reason
   an item stays dear on 116; demand that only Alliance has keeps it on 110.
   `wow-trade carry` checks the uses forever-db knows: a quest serves the
   factions of its givers (`nfac`, each NPC's reaction: A, H or AH; an
   object giver counts as both), a recipe the factions that can get it (its
   recipe item's vendors and the quests rewarding it; a drop, or no recipe
   item, means both). When every use serves only Alliance it drops a
   110 → 116 carry (Tough Condor Meat: Chef Breanna's quest and the
   Redridge Goulash recipe, sold only by Kendor Kabonka); when every use is
   Horde-only it drops a 116 → 110 one (Baked Salmon's two "The Horde
   Needs" quests). Favor for Krazek, given by a Booty Bay goblin, serves
   both. Food and gear with no quest or recipe use have no known demand
   side and are not judged.
8. **Check the deposit, and choose the listing length.** Deposit = the vendor
   sell price × the destination's rate, and it is lost on every expiry and
   every cancel. The listing length is the time until the user next checks
   the auction house (2h, 8h or 24h), not the length with the smallest
   deposit. The user can't relist every two hours. Score each item at that
   length: break-even sell-through = deposit ÷ (deposit + net per unit), and
   drop items above about 35%. At 24h on 116 the deposit is 3× the vendor
   sell price. White Spider Meat (1.12s vendor, about 1.8s net) needs 65% of
   its listings to sell. Items with a vendor sell price near zero pass at
   any length: writs, essences, most new Forever foods, Sharpening Wheel,
   Iron Oven and dyes. Let an unsold listing expire rather than cancel it:
   the deposit is lost either way.

   Long listings cost the user real money. From 2026-11-29 to 12-02 they
   lost 17.35g in deposits against 30.7g net from the auction house, most of
   it on 8h and 24h listings on 116 and on cancels to reprice:

   | Item | Vendor sell | 24h deposit on 116 | Deposits lost | Sold |
   |---|---|---|---|---|
   | Advanced Target Dummy | 25s | 75s each | 7.0g | 5 of 36 posted (5.1g) |
   | Solid Dynamite | 3.5s | 10.5s each | 2.1g | 40 of 120 |
   | Explosive Sheep | 10s | 30s each | 1.5g | 22 of 48 |
   | Frost Protection Potion | 3s | 9s each | 1.4g | 2 of 49 |

   Unstable Trigger (30s for 24h, 2.5s for 2h) is the same case.
9. **Re-check just before buying.** Prices move within the hour. Have the
   user scan the source house, `/reload`, and read the scan
   (`journalator auctionator prices --items …`). Drop anything whose buy
   price has risen past the limit, or whose cheap listings are gone (Orange
   Dye went from 5.5s back to 10s within an hour on 2026-11-29). `wow-trade
   carry` and `recipes` do this when the source house's scan (table `PvP
   Alliance` for 110, `PvP Neutral` for 116) is from today and was saved
   after the collector's snapshot: the collector's listings under the
   scan's cheapest unit count as gone, a pick whose scan price is over its
   buy limit is dropped, and so is one the scan does not show. Scan days
   carry no time, so the user should scan the source house just before
   planning. The destination still comes from the collector, unless the
   user scans there.

The listing rules that go with it are in "Which listing sells first": match
the floor on commodities, and undercut slightly on auctions.

## Queries

These run in DuckDB after `-init packages/wow-ah/duckdb/wow-ah.sql`.

### Cross-house gap, buy on 110 and sell on 116

```sql
WITH cur AS (
  SELECT house, item_id, min(unit_price) AS lo, sum(quantity) AS units, count(*) AS n
  FROM latest WHERE house IN (110, 116) AND unit_price > 0 GROUP BY ALL)
SELECT i.name, b.lo AS buy, b.units AS buy_units, s.lo AS sell, s.n AS sell_listings,
       round(s.lo * 0.85 - b.lo) AS net
FROM cur b JOIN cur s ON s.item_id = b.item_id AND b.house = 110 AND s.house = 116
JOIN items i ON i.item_id = b.item_id
WHERE s.lo * 0.85 > b.lo AND s.n >= 3
ORDER BY net DESC;
```

### Cross-house flips with real buys

Steps 2–4 of the [Arbitrage method](#arbitrage-method) for every commodity,
buying on 110 and selling on 116. Set `since` to the first hour after the
last reset, or to the start of the window you trust. To go the other way,
swap the houses and use a 0.95 cut. The sale price is `min116` (the lowest
settled floor). `buys` is partly bought units, with `fills` events in
`hours` different hours. `buy` is the average unit price of the cheapest
20 units on 110. `dep2h` is the 2h deposit on 116 in copper.

```sql
SET VARIABLE since = TIMESTAMPTZ '2026-11-29 08:00:00+00';
CREATE TEMP TABLE c AS SELECT house, snapshot_time, auction_id, item_id, unit_price, quantity
  FROM listings WHERE kind = 'commodities' AND house IN (110, 116);
CREATE TEMP TABLE snaps AS
  SELECT house, snapshot_time, lead(snapshot_time) OVER (PARTITION BY house ORDER BY snapshot_time) AS nxt
  FROM (SELECT DISTINCT house, snapshot_time FROM c);
-- real buys on 116: listings whose quantity went down between two snapshots
CREATE TEMP TABLE buys AS
  SELECT a.item_id, sum(a.quantity - b.quantity) AS buys, count(*) AS fills,
         count(DISTINCT a.snapshot_time) AS hours
  FROM c a JOIN snaps s ON s.house = a.house AND s.snapshot_time = a.snapshot_time AND s.nxt IS NOT NULL
  JOIN c b ON b.house = a.house AND b.snapshot_time = s.nxt AND b.auction_id = a.auction_id
  WHERE a.house = 116 AND b.quantity < a.quantity GROUP BY 1;
-- 116 floors since the market settled
CREATE TEMP TABLE sell AS
  SELECT item_id, min(lo) AS min116, max(lo) AS max116, arg_max(lo, snapshot_time) AS now116
  FROM (SELECT item_id, snapshot_time, min(unit_price) AS lo FROM c
        WHERE house = 116 AND snapshot_time >= getvariable('since') GROUP BY ALL)
  GROUP BY 1;
-- buy cost on 110: walk the latest listings for 20 units
CREATE TEMP TABLE buy AS
  WITH l AS (SELECT item_id, unit_price, quantity,
                    sum(quantity) OVER (PARTITION BY item_id ORDER BY unit_price ROWS UNBOUNDED PRECEDING) AS cum
             FROM latest WHERE house = 110 AND kind = 'commodities')
  SELECT item_id, sum(unit_price * least(quantity, greatest(0, 20 - (cum - quantity)))) / least(20, max(cum)) AS buy,
         max(cum) AS avail
  FROM l WHERE cum - quantity < 20 GROUP BY 1;
SELECT i.name, item_id, round(b.buy) AS buy, s.min116, s.max116, s.now116,
       round(s.min116 * 0.85 - b.buy) AS net, r.buys, r.fills, r.hours,
       round(i.sell_price * 0.25) AS dep2h
FROM sell s JOIN buy b USING (item_id) JOIN buys r USING (item_id) JOIN items i USING (item_id)
WHERE s.max116 <= s.min116 * 1.35
  AND s.min116 * 0.85 - b.buy >= 150
  AND r.fills >= 3 AND r.hours >= 4
ORDER BY (s.min116 * 0.85 - b.buy) * least(r.buys, 200) DESC;
```

`wow-trade carry` applies steps 5, 6 and 8 as well; who buys it (step 7)
and the fresh scan (step 9) stay judgment.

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

### Which commodity listing sells first

```sql
CREATE TEMP TABLE c AS
  SELECT house, snapshot_time, auction_id, item_id, unit_price, quantity
  FROM listings WHERE kind = 'commodities';
CREATE TEMP TABLE s AS
  SELECT house, snapshot_time,
         lead(snapshot_time) OVER (PARTITION BY house ORDER BY snapshot_time) AS nxt
  FROM (SELECT DISTINCT house, snapshot_time FROM c);
CREATE TEMP TABLE ev AS
  SELECT a.house, a.snapshot_time, a.item_id, a.unit_price,
         CASE WHEN b.auction_id IS NULL THEN 'gone'
              WHEN b.quantity < a.quantity THEN 'partial' ELSE 'same' END AS fate,
         count(*) OVER (PARTITION BY a.house, a.snapshot_time, a.item_id, a.unit_price) AS n_at_price,
         rank() OVER (PARTITION BY a.house, a.snapshot_time, a.item_id, a.unit_price
                      ORDER BY a.auction_id DESC) AS newest_rank
  FROM c a
  JOIN s ON s.house = a.house AND s.snapshot_time = a.snapshot_time AND s.nxt IS NOT NULL
  LEFT JOIN c b ON b.house = a.house AND b.snapshot_time = s.nxt AND b.auction_id = a.auction_id;
-- price levels where exactly one listing was partly bought and the rest untouched
WITH g AS (
  SELECT house, snapshot_time, item_id, unit_price,
         count(*) FILTER (fate = 'partial') AS np, count(*) FILTER (fate = 'same') AS ns,
         max(newest_rank) FILTER (fate = 'partial') AS prank, max(n_at_price) AS n
  FROM ev WHERE n_at_price >= 2 GROUP BY ALL)
SELECT count(*) AS cases,
       count(*) FILTER (prank = 1) AS partial_is_newest,
       count(*) FILTER (prank = n) AS partial_is_oldest
FROM g WHERE np = 1 AND ns = n - 1;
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
