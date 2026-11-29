# WoW Forever auction house: how it works and how to analyse it

Notes for analysing the auction data that `k8s/manifests/mcp-wow-ah/`
collects: game mechanics, our houses, the two data sources, and queries that
proved useful. Mechanics that Blizzard has not published were measured by
players or by us; each says how it was measured and when.

## WoW Forever is not WoW Classic

World of Warcraft: Forever (2026) reuses Classic-era content, but it is a
separate game. It has:

- new item IDs and items, e.g. Elixir of Intellect 250354, Savory Turtle Stew
  250068 and Bear Bruscitti 250070;
- new zones such as Mount Hyjal, reached from Winterspring;
- new systems: Craftsman's Writs and supply factions;
- changed recipes: several Classic enchants now take Lesser Magic Essence
  instead of Greater.

Look items up on Wowhead's Forever pages (`https://www.wowhead.com/forever/item=<id>`),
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
| Our collector: the garvey.sh WoW AH MCP, plus DuckDB over `s3://wow-ah` | Every listing of every snapshot with its `auction_id`, so partial fills, disappearances and stack depth | Starts 2026-11-29 04:26 UTC |
| The forever-ah MCP (forever-ah.com) | 14-day hourly or daily lowest and median per house (`us-110`, `us-116`, …); `sold_per_day_estimate`; 14-day `market_value`; lowest price on every house | Its sales estimate probably counts cancellations as sales |

Use ours for what is listed now and for listing-level behaviour. Use
forever-ah to tell whether a price gap is normal or a spike, and for demand.

For bulk work, copy the bucket locally. Skip `raw/`, which is most of the
size.

```sh
AWS_PROFILE=wow-ah AWS_DEFAULT_REGION=default AWS_REQUEST_CHECKSUM_CALCULATION=when_required \
  nix run nixpkgs#awscli2 -- --endpoint-url https://rgw.home.garvey.sh \
  s3 sync s3://wow-ah ~/wow-ah --exclude 'raw/*'
WOWAH_ROOT=~/wow-ah nix run nixpkgs#duckdb -- -init packages/wow-ah/duckdb/wow-ah.sql
```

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
- **Vendors cap prices.** Where a vendor near the auction house sells the
  item, the auction price cannot stay above the vendor's. For example, Sly
  Garrett in Booty Bay sells Dust of Deterioration for 94c.
- **Faction-only demand stays on the faction house.** For example, Tough
  Condor Meat and Redridge Goulash are for an Alliance-only quest and recipe.
  Blackwater asks for them can be high without anyone buying.
- **Craftsman's Writs are cheap on faction houses and dear on Blackwater.**
  Sealed writs drop widely and open into a random order. Players turn an
  order in for supply-faction reputation, which unlocks profession recipes,
  and dump the orders they can't fill. In late November 2026, writs cost
  20c–5s on 110 and held 20s–1g on 116 for two weeks, selling 1–5 a day each.

## Arbitrage method

1. **Find gaps.** In our latest snapshot, take each item's lowest unit price
   on both houses. The net gain is the destination price × (1 − cut) minus
   the buy price.
2. **Drop one-listing gaps.** Keep items with several listings at the
   destination and some listings gone between snapshots.
3. **Check the gap is normal.** Use forever-ah's 14-day history for the
   destination house, plus `sold_per_day_estimate` and `market_value`. Drop
   gaps that exist only since a reset.
4. **Find who buys it.** Look up each survivor on Wowhead Forever: required
   level, the recipes and quests that use it, vendors, and whether the buyers
   are faction-only.
5. **Check the deposit.** Multiply the vendor sell price by the destination's
   deposit rate. Prefer items whose deposit is near zero, so they can be
   relisted cheaply until they sell.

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
