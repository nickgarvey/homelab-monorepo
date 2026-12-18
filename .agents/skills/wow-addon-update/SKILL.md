---
name: wow-addon-update
description: Update Auctionator, or any WoW Forever addon that uses it (Journalator, CheapUpgrades, GearQuestForever, …), on talos without breaking our AuctionatorNeutralHouse addon — snapshot first, pin the new version and run the compatibility check against it, review the addons that use Auctionator with one subagent each, fix our addon if needed, deploy, and roll back on request. Use when flake-bot keeps failing to update Auctionator (failingSince on its pin, or the FlakeBotUpdaterStuck alert), when asked to update Auctionator or "my addons" by hand, to review the dependents after an update landed, to check the neutral-house addon still works, or to roll back an addon update.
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
`wow-addon-data` user timer from `modules/desktop/wow/addon-data.nix`; never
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
| `restore NAME` | puts every SavedVariables folder and the unmanaged addon folders back (WoW must be closed; snapshots the current state first; leaves Config.wtf etc. and home-manager's addon links alone) |
| `companion status` | whether the installed AuctionatorNeutralHouse is this build |
| `check [DIR]` | tripwires plus `compat-test.lua`: our addon run against DIR's real Auctionator scan code; default the installed one |
| `users` | installed addons whose code uses Auctionator |
| `collector-data [status]` | rewrite (or report on) the collector-price data addon |

Home-manager installs every addon, ours included, from the pins in
`modules/desktop/wow/addons.json` (`wow-addon-pin`; see the `wow-addon`
skill). Auctionator is CurseForge project 6124. flake-bot's `WowAddonUpdate`
re-pins every addon on `dev` daily, Auctionator only when the compatibility
check below passes against the AuctionatorNeutralHouse on `dev`; otherwise Auctionator
stays where it is and its pin gets `failingSince` (`wow-addon-pin list`); the
run's output in the Temporal UI shows the failing check. After 7 days of that
the `FlakeBotUpdaterStuck` alert fires. An update reaches the game as a commit
on `dev` and a deploy of talos; a rollback is `git revert` of that commit, a
`wow-addon-pin hold` so the next run doesn't pin it again, and a deploy, plus
`restore` for the saved variables.

## Rules

- Pin by hand only when the user asks; routine updates are flake-bot's.
- **Fix only our addon.** Never edit Auctionator or a dependent. If the problem
  is in one of them, stop and give the user the options: keep the old pin,
  wait for an upstream fix, or work around it from our addon.
- `restore` only when the user asks, and only with WoW closed. Never close the
  game yourself.
- Code changes in a fresh `.claude/worktrees/` tree, committed in the repo's
  format, ff-merged onto `dev`. Never push.

## Procedure

1. **Snapshot**: `snapshot pre-<addon>-<version>`. Note the name for the user.
2. **Pin** in a fresh worktree: `wow-addon-pin set <name> <project>` (or
   `wow-addon-pin outdated` to see what is new). For an Auctionator that
   fails the check, pin it there without the check to get its
   files: `WOW_ADDONS_CHECK= wow-addon-pin set auctionator 6124`. After an
   update flake-bot already landed, the worktree off `dev` has it; compare
   with the snapshot instead of `$A`. Build the new AddOns:
   `nix build -o result-hm .#nixosConfigurations.talos.config.home-manager.users.ngarvey.home-files`,
   then, with `P=".local/share/Steam/steamapps/compatdata/2762441279/pfx/drive_c/Program Files (x86)/World of Warcraft/_forever_/Interface/AddOns"`,
   the installed addons are `A="$HOME/$P"` and the new ones `N="$PWD/result-hm/$P"`.
   Read the new version from its TOC (and CHANGELOG if any).
3. **If it is Auctionator**, before deploying: `check "$N/Auctionator"`.
   - Passes: go on.
   - Fails: read the failing step, diff the new version's files the test loads
     against the installed `$A/Auctionator` (`diff -ru`), and fix
     `NeutralHouse.lua` (and `compat-test.lua` if Auctionator's behaviour, not
     our addon, changed), in the same worktree. Re-run `check` (from the
     worktree's `nix run .#wow-addons`) until it passes. If our addon can't
     sensibly work around it, stop with the options above.
   - A tripwire failure on the database version or the key format also
     concerns `packages/journalator` (it decodes `Auctionator.lua`): update
     its decoder and fixture, or tell the user.
4. **Dependents**: `users` lists the addons that use Auctionator. For each
   addon family (Journalator + Journalator_*, CheapUpgrades,
   GearQuestForever + GearQuestForever_*) where something relevant changed —
   its folders in `$N` differ from `$A` (`diff -rq`), or Auctionator
   changed — spawn one Explore subagent, all in one message, with the brief
   below and the addons directory set to `$N` (absolute path). Read the
   reports. Fix only our addon; report anything else with options.
5. **Install**: commit (pin and any fix together), ff-merge onto `dev`, deploy
   talos (the user's call unless delegated). Then `companion status` says
   "same as this build" and `check` passes against the installed Auctionator.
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
7. **Keep or roll back**. On "roll back": in a worktree, `git revert` the
   update's commit (flake-bot's "wow: update …" or yours) and
   `wow-addon-pin hold <name> "<why>"` so the next `WowAddonUpdate` leaves it, commit,
   ff-merge onto `dev` and deploy talos; then, with WoW closed,
   `restore <snapshot>` to put the saved variables back. `unhold <name>` once
   the user wants updates again.

## Brief for each dependent-addon subagent

Fill in the addons directory (the absolute path of `$N`, the new build's
AddOns), the addon folders and what changed:

> Read-only review; modify nothing. Addons are in `$A="<addons directory>"`.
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
