---
name: wow-trading
description: Run the user's World of Warcraft: Forever trading system, a portfolio of trading methods (cross-house commodity carries, gear, recipes, crafts later) built mostly around arbitrage between the Alliance house (110) and Blackwater (116). The `wow-trade` CLI does the routine work from the Journalator logs, the holdings snapshot, Auctionator scans and our auction data; this skill adds the judgment. Use when asked how their auctions are doing, to check their listings, what they made or lost, what to buy, carry, flip or craft, to plan their trades, whether something is on the wrong house, about their portfolio or allocation across methods, or to read their Journalator logs or Auctionator scans.
---

# The user's WoW Forever trading system

The user trades on houses 110 (Alliance) and 116 (Blackwater, Booty Bay). Trades
are picked by **methods**, and each method is an asset class: the risk we
insure against is a mistake in one of our own methods losing the gold, so no
method gets all of it. The bankroll is everything on the bank alt, Bankalt
Gur. Fug Gur's gold and listings are not trading money.

`wow-trade` (`packages/wow-trade/`) does the routine work: freshness, screens,
allocation, flags, the plan record and the buy list. Your job is judgment:
check its output against the evidence, explain it, catch what its rules miss,
and keep the doc current.

Read `docs/wow-forever-auction-house.md` first, every time: "Methods and
allocation" (the registry, the allocation and flag rules, the freshness
gate), "Arbitrage method", "Gear demand" with its experiment log, and the
market sections. New market findings go in that doc, not here.

WoW Forever is not WoW Classic. For ad-hoc lookups use the garvey.sh WoW
Forever MCP (`mcp__claude_ai_garvey_sh_WoW_Forever__*`), not forever-ah.com,
unless the user agrees to it for history we lack.

```bash
cd ~/homelab-monorepo
nix run .#wow-trade -- --help            # the commands
nix run .#wow-trade -- <command> --help  # a command's flags, each described
nix run .#wow-trade -- <command> --md    # markdown for the report; JSON without --md
```

## The check interval

Every command that scores listings takes `--interval 2h|8h|24h`: when the
user can next check the auction house, which is the listing length. It is
the only thing to ask. Propose **2h** between 5pm and 9pm US Pacific and
**8h** otherwise, and ask the user to confirm it before `plan`. Don't ask
for a budget: `plan` spends the bank alt's deployable gold. The user may
give a cap (`--cap GOLD`). For a review-only question, use the proposed
interval without asking.

## Procedure, every time

1. **Freshness gate.** `wow-trade fresh --interval <i>`. If it exits 1,
   STOP: relay exactly what it names (usually: on Bankalt Gur open the
   mailbox, open the auctioneer, then `/reload`), and wait for the user.
   Never analyse stale data and never pass `--force` for the user's report
   (the user's rule).
2. **Sync** when `fresh` says the collector is old: `wow-trade sync`, then
   `fresh` again. If it is still old, the collector itself is behind: check
   the MCP's `status` and say so.
3. **Flags**, first in every report: `wow-trade flags --interval <i> --md`.
   Items to move to the other house, stop listing, or draining deposits,
   with the gold per day each costs.
4. **Status**: `wow-trade status --interval <i> --md`. Gold by method at
   cost, each method's state (experimental, graduated, demoted), 7-day
   return per gold-day, target and gap, free gold and deployable.
5. **Plan**: `wow-trade plan --interval <i> --dry-run --md [--cap GOLD]`.
   Spends the deployable gold on the methods' picks, most underweight method
   first. `--no-gear` skips the gear model (about a minute; its output is
   reused for an hour). Its markdown ends with carry's three tier tables
   sized to the same budget (see "Report"). Present both, with your checks.
6. **Write it** once the user agrees: have them scan at the source
   auctioneer and `/reload`, then run the same `plan` command without
   `--dry-run`. Before writing, `plan` runs the buy check (`fresh --buy`)
   on each house its picks are bought from: that house's scan table must be
   from today and the file saved within 30 minutes, or nothing is written
   (a dry run only notes it). If the user is going to one auctioneer only,
   add `--source 110|116` so the plan and the buy list hold only picks
   bought there. If the user asks to buy without scanning, add `--no-scan`
   (buy prices from the collector) and tell them to check the price per
   unit in the buy dialog. carry and recipes take the source house's buy prices
   from the scan when it is newer than the collector and drop picks the
   scan prices past their buy limit or no longer shows; gear checks each
   exact suffix against it. Say which picks the scan dropped. It writes the
   plan record (`~/.local/share/wow-trade/plans/`, which the ledger uses
   to tag buys by method) and loads the buy list named
   `Plan: <Mon D>, <h:mmam/pm>` in Pacific time (e.g. `Plan: Dec 3,
   10:59pm`). Tell the user to `/reload`; the next auctioneer they open turns
   it into an Auctionator shopping list, capped at each buy limit. The cap
   checks only the cheapest listing, so they should check the price per unit
   in the buy dialog.
7. **If time passes before they buy** (over 30 minutes), have them scan
   and `/reload` again and rerun the `plan` from step 6, so the list is
   rebuilt on current data. A rewritten list replaces the old one; the
   earlier plan record does no harm (the ledger takes the first plan whose
   item and price match a buy). The scan holds only the cheapest unit per
   item, so a commodity's deeper listings still come from the collector.
8. **Listing rules** to remind them of: match the floor on commodities,
   undercut slightly on auctions, list for the agreed interval, and never
   relist more often than it.
9. **Gear picks** they buy go into the doc's experiment log with the
   prediction; fill in the outcome from the ledger at the next check.

If the user picks a carry tier, plan again with `--tier
conservative|balanced|high`: carry's picks then come only from that table
(the tier and the safer ones), other methods are unchanged, and the plan
record and buy list are written as usual.

## Judgment checklist

The commands apply the rules; you look for what the rules can't see.

- **Read the evidence, not just the totals.** Carry's evidence column
  carries real buys per interval, fills and fill hours, the settled floor
  range, the floor `before` the settle window, own sell-through, the source
  of p (own or market), and flags such as `floor moved` and `vendor
  elsewhere`. Question a pick listed above its `before` floor (it may pay
  only at a reset price that passed the 35% jump rule; within 10% of that
  limit carry already sets the buy limit at the earlier floor and flags
  `near the jump limit`), one whose demand is a few fills, or one priced at
  a single seller's wall.
- **Faction-only demand.** Carry drops an item whose every known use
  (quests needing it, recipes taking it) serves only Alliance when carrying
  to 116 (Tough Condor Meat), or only Horde when carrying to 110. It knows
  only those uses: an item eaten or worn, with no quest or recipe (Redridge
  Goulash itself), is not judged, so check such picks with `item_demand`
  and `game_item`.
- **Resets and sweeps.** A floor that jumped 4-8x in an hour is a reset
  (doc: "Markets get reset"). A market cleared on 116 may have been carried
  to 113, not bought (doc: "How sales were counted"). Check other houses
  before calling a sweep demand.
- **Market p is optimistic.** It is capped at 95% for commodities and 60%
  for auctions, where it rests on a handful of sales of the exact key. Prefer
  own history; say when p is market-only. Every command takes the same own
  sell-through (doc: "Own sell-through"): sold ÷ (sold + expired +
  cancelled), counted once there are 2+ listings and 3+ resolved units at
  that house in 7 days. Cancels to reprice count against it, so a low
  figure may mean repricing, not a dead market: read the expired and
  cancelled counts.
- **Flags.** Before relaying a move, look at both houses' price and p in
  the outlook: a move on a pooled 60% p is weak evidence. "Not enough
  evidence" means fewer than 3 sales of that key on that house. Draining
  items need a price that sells or a stop, not another relist.
- **Status.** Own-stock lots (posted with no buy) have no cost and are left
  out of returns. Items mailed from Fug Gur show as own stock. Unmanaged
  holdings are those no plan record claimed; say how much. The bank alt's
  ledger starts on 2026-12-03, so "days" and the 7-day return cover only
  the time since (status notes it while under 7 days). The return shows the
  gold-days it rests on: a large %/day on few gold-days is fast turnover,
  not a bug.
- **Data age.** Give the age of every snapshot, log and scan used. With
  under a week of data, say the weekday cycle is untested.
- **The doc.** Record new market findings and method lessons in the doc
  (plain present-state prose; measured facts with date and how measured).
  Propose a new method when you see a repeatable edge the screens don't
  cover. Each new method becomes its own asset class with its own screen,
  registered in `packages/wow-trade/portfolio.go` (doc: "Methods and
  allocation"), and starts in the experiment slice.

Routine analysis is not hand-written SQL any more. Write SQL (DuckDB over
`~/wow-ah`, `-init packages/wow-ah/duckdb/wow-ah.sql`; the doc's "Queries")
only to investigate something the commands don't cover: a suspicious pick,
a new market pattern, a candidate method.

## Reviewing past trades

```bash
nix run .#journalator -- ledger --character "Bankalt Gur" > /tmp/ledger.jsonl
nix run .#journalator -- summary --since 7d
nix run .#journalator -- dump --section Invoices,Posting,Failures --since 7d
```

- `ledger` (`journalator ledger --help`): one `lot` line per buy (or own
  stock) followed to its outcome, with method, plan, houses, sold, expired,
  net, deposits lost, realised profit, gold-days and status; then one
  `item_house` line per item and house with listings, sold, expired,
  cancelled, sell-through, net and deposits lost. These replace the hand
  joins of buyer and seller invoices.
- `dump` has `item_id`, `key` and `house` (110, 116, or null when the logs
  can't tell; buyer invoices always null) on every auction entry.
- Judge a trade against the market at the time: the house's floor at that
  hour (doc query "Hourly floor of chosen items"), and `item_demand` for
  the whole market's volume.
- WoW saves logs only on `/reload` or logout; `fresh` checks they are newer
  than the holdings.

## Auctionator scans

The user's in-game scan is current to the minute, where the collector is up
to an hour old. It holds only the cheapest unit price and total units per
item at the house scanned (doc: "The user's Auctionator scans").

```bash
nix run .#journalator -- auctionator scan-info              # saved when; newest day per realm
nix run .#journalator -- auctionator prices --items 10560,9061
nix run .#journalator -- auctionator history 10560
```

With our AuctionatorNeutralHouse addon (`nix run .#wow-addons -- companion
status`), `PvP Neutral` is 116 and `PvP Alliance` is 110. Forever suffix keys
are `gr:<item>:<index into Auctionator.Utilities.SuffixLabels>`
(`Data_Forever/Suffixes.lua` in Auctionator, which also maps bonus ids to
indices: of the Eagle 5, of the Tiger 12, of the Monkey 51); `auctionator
prices` prints the suffix name and index. The cheap copies of a suffixed
item are usually other suffixes, so check the exact one.

## Report

1. **Flags** first: what to move, stop or stop relisting, and the gold per
   day each costs.
2. **Portfolio**: gold by method, states, deployable, and what changed.
3. **Plan**: per method, the picks with buy limit, quantity, cost,
   deposits at the interval, list price, total net, p and its source,
   expected profit; totals and cash left. Explain the picks and anything
   you doubted or dropped.
4. **Three tiers** for carries, from the end of `plan --md` (the same
   tables as `carry --md` at the plan's budget): high risk, balanced,
   conservative, each a complete alternative (not added together), with
   buy limit, quantity, cost, list price, net per unit, total net, ROI,
   deposit and break-even at the interval, evidence, and a totals row. If a
   tier has nothing, say so. Gear and recipe picks are single units and
   appear in the plan only.
5. **Ages** of every source used, and the buy list's name once written.

The user's rules, which the commands apply and you must not override:
size to at most 30% of the destination's real buys over the listing window,
minus what is already listed or held; every line of a plan flows at least
35s if it all sells (per unit for gear and recipes, per stack for carries:
the user's clicks are worth that; `plan --min-net` changes it only to
measure what the rule costs), and every gear trade is a logged experiment; deposits are scored at
the check interval; buy lists are named by type and Pacific time; 10% of
the bankroll stays as cash. For a long result, publish a page (Artifact) and
give the link.
