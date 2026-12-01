---
name: wow-addon-update
description: Update Auctionator, or any WoW Forever addon that uses it (Journalator, CheapUpgrades, GearQuestForever, …), on talos without breaking our AuctionatorNeutralHouse addon — snapshot first, run the compatibility check against the new Auctionator, review the addons that use Auctionator with one subagent each, fix our addon if needed, and roll back on request. Use when asked to update Auctionator or "my addons", to check the neutral-house addon still works, or to roll back an addon update.
---

# Updating Auctionator and the addons that use it

Our addon **AuctionatorNeutralHouse** (`packages/wow-addons/AuctionatorNeutralHouse/`)
makes Auctionator file Blackwater (neutral house, 116) scans under `PvP Neutral`
instead of the character's faction table. It changes nothing in Auctionator's
files. At runtime it wraps `Auctionator.DatabaseMixin.ProcessScan` (and the
built `Auctionator.Database`), `AuctionatorIncrementalScanFrameMixin.AddPrices`
and `AuctionatorFullScanFrameMixin.CacheScanData`, and while a neutral auctioneer
is open it points `Auctionator.Database.db` at the neutral table. It also wraps
`Auctionator.Tooltip.ShowTipWithPricingDBKey`, `AddAuctionTip` and
`AddAuctionAgeTip` so item tooltips show "Auction (Alliance)" and "Auction
(Booty Bay)", each with its age, in place of Auctionator's Auction and Auction
Age lines. Under each it adds a `collector` line from **AuctionatorNeutralHouse_Data**,
a generated data addon (`collector-data`, rewritten hourly by the
`wow-addon-data` user timer from `modules/desktop/wow-addon-data.nix`; never
edit it by hand, and it isn't a dependent to review). `Deposits.lua` adds a
Deposit column ("unused deposit (share of time left)", "~" for estimates from the vendor sell price)
to the Cancelling tab: it hooks
`C_AuctionHouse.PostItem`/`PostCommodity` to record each post's deposit (saved
per character in `AUCTIONATOR_NEUTRAL_HOUSE_DEPOSITS`) and wraps
`AuctionatorCancellingDataProviderMixin` `GetTableLayout`, `AppendEntries` and
`Sort`. Read each file's header comment before changing it.

Tool: `nix run .#wow-addons -- <cmd>` (run from the repo; `packages/wow-addons/`):

| Command | Does |
|---|---|
| `snapshot LABEL` | instant btrfs copy of AddOns + WTF to `~/.local/share/wow-addon-backups/<stamp>-LABEL` |
| `snapshots` | lists them |
| `restore NAME` | puts AddOns and every SavedVariables folder back (WoW must be closed; snapshots the current state first; leaves Config.wtf etc.) |
| `companion status\|install\|remove` | our addon in AddOns |
| `check [DIR]` | tripwires plus `compat-test.lua`: our addon run against DIR's real Auctionator scan code; default the installed one |
| `users` | installed addons whose code uses Auctionator |
| `collector-data [status]` | rewrite (or report on) the collector-price data addon |

## Rules

- Update only when the user asks, with the zip they provide (Auctionator's old
  GitHub repo returns 404; other addons may come from CurseForge via the
  `wow-addon` skill's steps 1–3).
- **Fix only our addon.** Never edit Auctionator or a dependent. If the problem
  is in one of them, stop and give the user the options: `restore` the
  snapshot, wait for an upstream fix, or work around it from our addon.
- `restore` only when the user asks, and only with WoW closed. Never close the
  game yourself.
- Code changes in a fresh `.claude/worktrees/` tree, committed in the repo's
  format, ff-merged onto `dev`. Never push.

## Procedure

1. **Snapshot**: `snapshot pre-<addon>-<version>`. Note the name for the user.
2. **Stage** the zip in a new scratchpad directory. List it and check every
   path sits under the addon's own top-level folders, with no absolute paths
   or `..`. Read the new version from its TOC (and CHANGELOG if any).
3. **If it is Auctionator**, before installing:
   `check <scratch>/Auctionator`.
   - Passes: go on.
   - Fails: read the failing step, diff the new version's files the test loads
     against the snapshot's `AddOns/Auctionator` (`diff -ru`), and fix
     `NeutralHouse.lua` (and `compat-test.lua` if Auctionator's behaviour, not
     our addon, changed). Re-run `check` until it passes, then rebuild and
     `companion install`. If our addon can't sensibly work around it, stop with
     the options above.
   - A tripwire failure on the database version or the key format also
     concerns `packages/journalator` (it decodes `Auctionator.lua`): update
     its decoder and fixture, or tell the user.
4. **Install**: move the addon's old folders aside (into the scratchpad), then
   extract the new ones into AddOns. For our addon, `companion install`.
5. **Dependents**: `users` lists the addons that use Auctionator. For each
   addon family (Journalator + Journalator_*, CheapUpgrades,
   GearQuestForever + GearQuestForever_*) where something relevant changed —
   its own folders differ from the snapshot (`diff -rq`), or Auctionator
   changed — spawn one Explore subagent, all in one message, with the brief
   below. Read the reports. Fix only our addon; report anything else with
   options.
6. **Check in game** (give the user this list; they run it):
   - `/reload` (enough even for newly added addons or files);
   - open an Alliance auctioneer: chat says `prices go to "PvP Alliance" … faction Alliance`;
   - open the Blackwater auctioneer (NPC 15681): `"PvP Neutral" … faction nil`;
   - scan there, wait for "Finished processing", `/reload`;
   - then run `nix run .#journalator -- auctionator scan-info`: both tables
     present, the neutral one with today's scan, the Alliance counts unchanged;
   - hover an item in the bags away from the AH: `Auction (Alliance)` and
     `Auction (Booty Bay)` with ages, each with a `collector` line beneath
     (price and minutes old), and no separate Auction Age line.
7. **Keep or roll back**. On "roll back": `restore <snapshot>` with WoW closed.

## Brief for each dependent-addon subagent

Fill in the addon folders and what changed:

> Read-only review; modify nothing. Addons are in
> `$A="$HOME/.local/share/Steam/steamapps/compatdata/2762441279/pfx/drive_c/Program Files (x86)/World of Warcraft/_forever_/Interface/AddOns"`.
> Our addon `$A/AuctionatorNeutralHouse/NeutralHouse.lua` (read it) swaps
> `Auctionator.Database.db` to `AUCTIONATOR_PRICE_DATABASE["<ruleset> Neutral"]`
> while a neutral auctioneer is open, restoring the faction table once every
> scan started there has written. It wraps `DatabaseMixin.ProcessScan`, the
> incremental scan frame's `AddPrices` and the full scan frame's
> `CacheScanData`.
> Check whether `<addon folders>` (<what changed: updated from X to Y / Auctionator
> updated from X to Y>) depends on or misbehaves because of any of that: grep
> every Auctionator reference; consider price lookups (API v1, Database,
> tooltips) during or after a neutral visit, anything reading
> `AUCTIONATOR_PRICE_DATABASE`, `Auctionator.State.CurrentRealm` or the scan
> frames, anything caching prices, event ordering on auctioneer show/hide, and
> breakage if the table changes mid-session. Trace the Auctionator internals it
> calls in `$A/Auctionator`. Report each dependency (file:line), its effect (no /
> harmless / real problem) and why, and say what you verified versus inferred.

Known from the 2026-11-29 review (Auctionator 352): Journalator never reads the
price data; CheapUpgrades starts Auctionator's full scan and keeps its own
per-faction data, which mixes both houses (its own problem, not ours);
GearQuestForever reads prices via the v1 API with no cache, but its painted
material totals can stay at Booty Bay prices until it repaints.
