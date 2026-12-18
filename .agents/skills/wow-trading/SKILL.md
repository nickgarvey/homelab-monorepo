---
name: wow-trading
description: Run the user's World of Warcraft: Forever trading system, a portfolio of trading methods (commodity carries, gear, recipes) built around buying on the Alliance house (110) and mostly selling on Blackwater (116). The `wow-trade` CLI does the routine work from the Journalator logs, the holdings snapshot, Auctionator scans and our auction data; this skill adds the judgment. Use when asked how their auctions are doing, to check their listings, what they made or lost, what to buy, carry or flip, to plan their trades, whether something is on the wrong house, about their portfolio or allocation across methods, for their financial statements (profit and loss, balance sheet, cash flow), or to read their Journalator logs or Auctionator scans.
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
gate), "Arbitrage method", "Gear demand", and the market sections. New market findings go in that doc, not here.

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
user can next check the auction house, which is the listing length. Carries
are sized to a 24h selling horizon
(`plan --horizon`) whatever the interval: unsold units are relisted each
interval, so a 2h interval means more listings, not smaller buys. Use the
interval the user gives; otherwise **8h**, whatever the time of day. Never
ask the user for the interval or the time, and say which interval you used.
Don't ask for a budget: `plan` spends the bank alt's deployable gold. The user may
give a cap (`--cap GOLD`).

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
5. **Plan**: at Stormwind, talos usually wrote it already: after each game
   save that follows a new scan of 110 by the bank alt, `wow-trade autoplan`
   writes the plan at 110 (at the newest record's interval) and saves its
   report beside the record (`~/.local/share/wow-trade/plans/<UTC>.md`;
   `journalctl --user -t wow-auto-plan-start` shows each run). Every other
   save rewrites the advice, so buys made since the plan (the bargains) are
   priced at the next `/reload`. When the newest
   record is a plan written after the user's latest scan of 110 (`wow-addons
   scans`), review that report instead of writing another; plan yourself
   only when there is none, the user asks, or they give a cap or interval.
   Otherwise: `wow-trade plan --interval <i> --md [--cap GOLD]`, written
   straight away: don't run a dry run first or ask the user to agree
   (`--dry-run` only when they ask for a preview, or for a review-only
   question). Spends the deployable gold on the methods' picks, most underweight method
   first; what the methods leave undeployed overflows into the graduated
   ones. `--no-gear` skips the gear model (1-3 minutes; its output is
   reused under 90 minutes old, and talos reruns it hourly; its networks fine-tune from the last run, and
   `--gear-fresh` retrains them from scratch, only when the user asks or the
   gear note looks wrong). Writing the plan sends a desktop notification
   ("WoW plan written", items and gold to spend). Its markdown ends with each screen's picks, evidence and drops
   (carry, recipes, gear). Present them with your checks.
   A plan covers the house the user is at (`--at`, by default the bank
   alt's last auctioneer visit). At Booty Bay it buys only the 116→110
   gear: it rewrites the "(Booty Bay)" list from fresh prices and refreshes
   the advice, and leaves the Stormwind list to the Stormwind plan. The
   routine runs no plan at Booty Bay (the user's rule, 2026-12-14): the
   advice prices the relists at login (a listing that ran out counts as
   expired), and the "(Booty Bay)" list is the last Stormwind plan's; run
   one there only when the user asks.
6. **The scan**: a plan needs no scan (the user's rule, 2026-12-14): its
   buy prices are the collector's, or the scan's when newer, and the plan
   bar buys only at or under each line's limit, so a line whose price moved
   is skipped there and its gold stays cash. The user still scans at the
   Stormwind auctioneer for the bargain list, and that scan starts the
   auto-plan. Say which picks a scan dropped, if one was used. Then tell the
   user to `/reload`: the next auctioneer turns the buy list into an Auctionator
   shopping list capped at each buy limit (a second list, "<name> (Booty
   Bay)", holds the 116→110 gear, bought at the end of the loop in Booty
   Bay and listed on 110 the next loop) and deletes the lists from earlier
   days, and since the cap checks only
   the cheapest listing, they check the price per unit in the buy dialog.
   Every full scan also makes a "Bargains: <Mon D>, <HH:MM>" shopping
   list in the game at once (doc: "Bargain method"): gear copies at or
   under half of what similar gear sells for. Tell the user to buy it first,
   before the plan's list; those copies sell within the hour. Its buys show
   in the ledger as method `bargain` once a `wow-trade` command has read the
   saved lists, and the advice lists them. `wow-trade values --md` shows the
   table behind it. Both are bought from the plan bar under the auction
   house on the Shopping tab (our addon's PlanBar.lua): it walks the newest
   bargain list made at that house, then every item of the plan bought there
   (commodities and gear, gear one copy at a time of its exact suffix;
   a bargain over 35% of its list price with another copy of its suffix
   under that price is a skip, doc: "Bargain method", Copies ahead), with Space
   per step (open, buy, accept), Shift-Space to skip, and the "Buy list"
   button (Ctrl-Space) to skip the bargains left and go to the plan's items
   ("Bargain" on a plan item goes back to the bargains);
   a plan over 15 minutes old opens only from that button, so after the
   bargains the bar stops and says the plan's age;
   each copy or unit at or under its cap or buy limit.
7. **If over 30 minutes pass before they buy**, a new scan and `/reload`
   writes a new plan (the auto-plan); the new list replaces the old.
8. **Listing rules** to remind them of: post only the ringed items (the plan's buys
   fit their bags less 4 slots, read every run; with `--posts N` grey items
   wait for a later check,
   and a post is a stop when it sells under half the time and a day of
   relisting it expects under 50s; doc: "Allocation", Posting time;
   `--posts N` for a check with little time); match the floor on commodities,
   undercut slightly on auctions, list for the plan's interval, and never
   relist more often than it. A high first price on an auction is their
   call when asks are high or none are listed; after each expiry it relists
   at 10% per expiry (at most 30%) under the key's expected sale price,
   whatever it was listed at before (doc: "In-game advice"). Judge an
   auction's relist against that, not against the other asks. In game, the bag
   rings (blue Stormwind, orange Booty Bay, grey hold, red stop), the tooltip's
   "List on"/"Relist on"/"Hold"/"Stop listing" line, the Selling tab (the same
   line, for auctions the post-time price prefilled once the live search is
   in, scored against the copies listed now, with its "post at ..." reason,
   and for suffixed gear the live count of other sellers' copies of that
   exact suffix) and the post check carry this. Each auction posted with a
   post-time price is logged; `wow-trade pricing --md` reports how the
   suggestions and the user's own prices did, and whether the model's p
   holds (doc: "In-game advice", Post-time price, Post log). When the user says a suffixed price looks far
   over the market, check the suffix note before the price:
   `plan` and `flags` refresh the advice (`wow-trade advice --md` shows it),
   and the user `/reload`s to see it. At a check, they open the
   Cancelling tab: its highlighted rows are the auctions to cancel and post
   again, and its "Cancel?" column shows what each adds (doc: "When to
   cancel and reprice"); `wow-trade advice --md` lists them first, with the
   price to post again at, and why the others
   stay.
9. **Gear outcomes** come from the plan records: `journalator ledger` tags
   each gear buy with its plan, so read the result there at the next check.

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
  (quests needing it, recipes taking it) serves only Alliance (Tough Condor
  Meat). It knows only those uses: an item eaten or worn, with no quest or
  recipe (Redridge Goulash itself), is not judged, so check such picks with
  `item_demand` and `game_item`.
- **Resets and sweeps.** A floor that jumped 4-8x in an hour is a reset
  (doc: "Markets get reset"). A market cleared on 116 may have been carried
  to 113, not bought (doc: "How sales were counted"). Check other houses
  before calling a sweep demand.
- **Market p.** For commodities it is the `market fit`: fitted each run
  on the user's own posts at that house over 3 days (doc: "Allocation",
  Market p), and in carry it replaces the item's own sell-through as p; `plan` and `flags` print the fit, so quote it. Where it shows
  `market`, the house had too few posts and the capped ratio (up to 95%)
  stands in: that p is optimistic. For auctions it is capped at 60% and
  rests on a handful of sales of the exact key. Say when p is market-only. Gear picks in `plan` are the
  exception: their p is `dnn`, the deep sell model recalibrated on the
  last day's gear candidates (doc: "How gear picks are made"), and a pick
  listed over 1.25x its peer price or its network price is dropped. Gear
  sales are known only as chances (gear-model README, "Sale labels"), and
  the replay's gains rest on those, so treat gear expected profit as
  optimistic until the ledger confirms it. Every command takes the same own
  sell-through (doc: "Own sell-through"): sold ÷ (sold + expired),
  counted once there are 2+ listings and 3+ units sold or expired at that
  house in 7 days. Cancels to reprice are left out (they cost about 1c and
  say nothing about the market), so an item cancelled again and again
  never builds a record: the stale flag (3 days posted without a sale)
  catches it.
- **Probes.** A probe (`*probe*`) is a carry bought from the
  epsilon to learn an item's sell-through, not for its profit: its p is the
  market's and may expect a loss. Judge it by whether it built an own record.
  Don't drop one for a thin market or a low p, which are why it is a probe.
  Do question one whose price is a single seller's wall or a reset (the price
  rules still apply, but an ask nobody has paid in a week is not a sale
  price). The advice lists a probe on its plan's house at the plan's
  price, marked in purple in game ("(probe)" in
  the tooltip, "PROBE" first on the Selling tab's line), for 72h after that plan
  (`ProbeWindow`), whatever its own record says; the stop and move rules
  don't apply to it before then. At each check, say which probes sold.
  Once the 72h pass, a probed item whose own record counts either becomes a
  normal pick (sold 35%+) or stops being probed, until the destination's
  real buys a day are twice those at that buy (doc: "Arbitrage method",
  Probes; carry drops it with "last carry failed").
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
- Financial statements: https://wow-books.home.garvey.sh (public) shows
  the bank alt's income statement, balance sheet and statement of cash
  flows by day, week or month, from the Beancount ledger an hourly talos
  timer uploads (`wow-trade books --upload`; run it by hand to refresh at
  once). The accounting is in the doc, "The books".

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
status`), `PvP Alliance` is 110 (the table `plan` checks) and `PvP Neutral`
is 116 (for reading by hand). Forever suffix keys
are `gr:<item>:<index into Auctionator.Utilities.SuffixLabels>`
(`Data_Forever/Suffixes.lua` in Auctionator, which also maps bonus ids to
indices: of the Eagle 5, of the Tiger 12, of the Monkey 51); `auctionator
prices` prints the suffix name and index. The cheap copies of a suffixed
item are usually other suffixes, so check the exact one.

## Report

1. **Flags** first: what to move, stop or stop relisting, and the gold per
   day each costs.
2. **Portfolio**: gold by method, states, deployable, and what changed.
3. **Plan**: the "Bags" line (slots, buffer, staying, room, what the
   buys take; relists and buys in posts) and the lines dropped for posting time; per method, the picks with buy limit, quantity, cost,
   deposits at the interval, list price, total net, p and its source,
   expected profit; cash left. Every plan table shows investment, total
   profit, ROI % and a totals row; gear lines also show the deposit at the
   interval and the expected ROI, (p × net − (1 − p) × deposit) ÷ buy.
   Explain the picks and anything you doubted or dropped. Say how much a
   graduated method took as overflow, past its target, and which method
   left that gold undeployed. List the probes (*probe*) apart: what they
   cost of the epsilon and the market evidence each rests on.
4. **Ages** of every source used, and the buy list's name once written.

The user's rules, which the commands apply and you must not override (the
numbers are in `packages/wow-trade/config.go` and the doc's "Allocation"):
size carries to at most `DemandShare` of the destination's real buys over
the selling horizon (24h), relisting each interval (45% in a trial to
2026-12-20, when `plan` says to judge it against 30%: doc "Allocation",
Sizing); every line flows at least 35s if it all sells; carries also net
1.5s per unit; deposits are scored at the check interval; 25% of the
bankroll stays as cash, no method's target is over 45% and no item holds over 8%;
gold the other methods leave undeployed overflows into the graduated
methods, past their target and the 45% (doc: "Allocation", Rebalancing);
4% of carry's budget is the epsilon, spent first on probes of thin-demand
items (doc: "Allocation", Epsilon); buy lists are named by type and Pacific time. For
a long result, publish a page (Artifact) and give the link.
