---
name: wow-addon
description: Install, update or remove a World of Warcraft: Forever addon on talos — pin the release built for Forever in modules/desktop/wow/addons.json with wow-addon-pin, commit, and deploy talos so home-manager installs it; flake-bot re-pins updates on dev daily. Use when asked to install, add, update or remove a WoW addon, to check for addon updates, or to list the installed ones.
---

# WoW Forever addons on talos

Home-manager installs the addons (`modules/desktop/wow/addons.nix`). Each one
is pinned in `modules/desktop/wow/addons.json`: the zip's URL and hash, the
top-level folders the zip has (`zipFolders`), and the ones installed
(`folders`). Every installed folder is a symlink into the Nix store. Never
unzip, copy or delete anything in AddOns by hand: the next deploy would fight
it. Two folders there are not home-manager's and are written at runtime:
`AuctionatorNeutralHouse_Data` and `AuctionatorNeutralHouse_BuyList`.

```bash
A="$HOME/.local/share/Steam/steamapps/compatdata/2762441279/pfx/drive_c/Program Files (x86)/World of Warcraft/_forever_/Interface/AddOns"
```

Facts about the client (check these again if a step disagrees with them):

- Flavor directory `_forever_`, product `wowf`, build `1.60.x` (field 13 of
  `.build.info` one level above `_forever_`: `awk -F'|' 'NR==2{print $13}'`).
- TOC interface number **16001**. A TOC loads in Forever when it is named
  `<Addon>_Forever.toc` or `<Addon>_Camelot.toc` (Camelot is Blizzard's name
  for Forever; Details! uses it), or when a plain `<Addon>.toc` lists 16001 in
  `## Interface:`.
- CurseForge tags Forever files with game version `1.60.1` (and later
  `1.60.*`).

## The tool: `wow-addon-pin`

Installed on talos. Run it in a fresh `.claude/worktrees/` tree; it edits that
tree's `addons.json`.

| Command | Does |
|---|---|
| `list` | the pins: name, version, source, installed folders |
| `outdated` | pins with a newer release (fixed-URL pins: check by hand) |
| `set NAME PROJECT [FILE_ID]` | pin to that CurseForge file, or the newest release built for Forever (stops if there is none) |
| `set-github NAME OWNER/REPO ASSET [TAG]` | pin to a GitHub release asset (`ASSET` with `{version}` for the tag minus its `v`), the latest release unless `TAG` |
| `set-url NAME URL VERSION` | pin to a fixed zip URL (never updated automatically) |
| `remove NAME` | drop the pin |
| `update` | re-pin everything outdated; what flake-bot runs daily |
| `hold NAME [REASON]`, `unhold NAME` | keep `outdated`/`update` off a pin (after a rollback), or let them back on |
| `--only F1,F2` (with `set*`) | install only these of the zip's folders |

`set` downloads the zip, checks its size against CurseForge, that every entry
sits under a top-level folder with a `.toc`, and that no other pin installs
the same folder. Re-pinning keeps the entry's installed folders and reports
folders the new zip adds; if the new zip drops one, it stops and asks for
`--only`. It also refuses a version that fails a check: an Auctionator that fails
our addon's compatibility check, or a pin that would leave Questie without a
QuestieDB providing the contract its TOC names (`X-QuestieDB-Contract`;
QuestieDB's range is in its `src/config.lua`). The build checks the contracts too.

Zips that ship folders for other game flavors are pinned with `--only`: DBM's
core zip (`DBM-Core,DBM-GUI,DBM-StatusBarTimers,DBM-VPVEM`) and its dungeons
zip (`DBM-Party-Forever,DBM-Party-Vanilla`). QuestieDB is not on CurseForge:
it is a GitHub release pinned with
`set-github questiedb Questie/QuestieDB 'QuestieDB-{version}-all.zip'`.

## Finding the project ID

- Pinned: `wow-addon-pin list`.
- Not pinned: an installed folder's `grep -H '^## X-Curse-Project-ID' "$A"/<Addon>/*.toc`,
  or ask the user for the CurseForge page or the Project ID under "About
  Project". Do not guess an ID; similar names are common (forks, "Classic"
  ports).

## Updates arrive by themselves

flake-bot's `WowAddonUpdate` (Temporal, wabbajack, daily 09:00 UTC) runs the
`update-wow-addons` app (`modules/desktop/wow/outputs.nix`, i.e. `wow-addon-pin
update`) on `dev`, builds every host with the new pins and fast-forwards `dev` with a
"wow: update …" commit. The next talos deploy installs them. An addon that
fails to update (a refused check, or CurseForge/GitHub not answering) stays
where it is while the others land; the lock records `failingSince` (shown by
`wow-addon-pin list`) until it updates. Nothing alerts until one has failed for
7 days straight: then the run fails with `UpdaterStuck` and the
`FlakeBotUpdaterStuck` alert fires; its output in the Temporal UI says which
and why. Run it now:
`temporal schedule trigger --schedule-id wow-addon-update --namespace flake-bot`.

## Install, pin by hand, or remove

1. Fresh worktree off `dev`.
2. `wow-addon-pin set …` (or `set-url`, or `remove`). Auctionator, and any
   addon that uses it (`nix run .#wow-addons -- users`), goes through the
   `wow-addon-update` skill instead.
3. `nix build .#nixosConfigurations.talos.config.home-manager.users.ngarvey.home-files`
   and look at the new folders under the AddOns path inside the result: the
   main folder has a Forever TOC (rules above).
4. Commit in the repo's format, ff-merge onto `dev`.
5. Deploy talos (the user's call unless delegated). Then `ls -l "$A"` shows
   the folders as links into `/nix/store`.
6. Tell the user the version and folders. If `pgrep -af Wow.exe` shows the
   game running, a `/reload` loads it. Do not close the game yourself.

A removed addon's settings stay in `WTF/` and can stay.
