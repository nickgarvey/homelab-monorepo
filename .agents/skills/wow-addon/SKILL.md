---
name: wow-addon
description: Install or update a World of Warcraft: Forever addon on talos from CurseForge — find the release built for Forever, download and check the zip, extract it into the game's AddOns folder, and confirm it has a Forever TOC. Use when asked to install, add, update or remove a WoW addon, or to list the installed ones.
---

# Installing WoW Forever addons on talos

WoW Forever runs on talos through Steam/Proton, in a non-Steam shortcut prefix.
Addons go in:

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

There is no addon manager; addons are CurseForge zips extracted by hand. Their
TOCs carry `## X-Curse-Project-ID`, which is how to find an installed addon's
project later.

`jq` and `unzip` are not on PATH: use `nix run nixpkgs#jq --` and
`nix-shell -p unzip --run '...'`. Work in a fresh directory under the
scratchpad.

## 1. Find the CurseForge project ID

- Already installed: `grep -H '^## X-Curse-Project-ID' "$A"/<Addon>/*.toc`.
- New addon: ask the user for its CurseForge page, or for the Project ID shown
  under "About Project" on that page. Do not guess an ID; similar names are
  common (forks, "Classic" ports).

Known IDs: Details! 61284.

## 2. Pick the Forever file

```bash
curl -sS -A "Mozilla/5.0" \
  "https://www.curseforge.com/api/v1/mods/<ID>/files?pageIndex=0&pageSize=20&sort=dateCreated&sortDescending=true&removeAlphas=true" -o files.json
nix run nixpkgs#jq -- -r '.data[] | [.id, .fileName, .dateCreated, .fileLength, (.gameVersions|join(","))] | @tsv' files.json
```

Take the newest file whose game versions include `1.60.*`. Some authors ship a
separate Forever zip (e.g. `Leatrix_Plus-1.60.37-forever.zip`); others ship one
zip for every flavor that lists 1.60.1 among many versions. If no file lists
1.60.*, stop and tell the user: there is no Forever build, and forcing a
Classic build in with "Load out of date AddOns" is their call.

## 3. Download and check

```bash
curl -sSL -A "Mozilla/5.0" -o addon.zip \
  "https://www.curseforge.com/api/v1/mods/<ID>/files/<FILE_ID>/download" \
  -w "%{http_code} %{size_download}\n"
```

- The size must equal that file's `fileLength`.
- List it: `unzip -l addon.zip`. Every entry must sit under a top-level addon
  folder. Stop if any path is absolute or contains `..`.
- Note the top-level folders. They are what gets installed or replaced.

## 4. Install

Updating: if the zip no longer ships a folder that an old version installed
(compare with `ls -d "$A"/<Addon>*`), remove that folder only once the user
agrees. Otherwise `unzip -o` replaces files in place. Saved settings live in
`WTF/`, not `AddOns/`, so they survive.

```bash
nix-shell -p unzip --run "unzip -q -o addon.zip -d '$A'"
```

## 5. Verify

- `ls -d "$A"/<Addon>*` shows every top-level folder from the zip.
- The main folder has a Forever TOC (rules above), e.g.
  `grep -H '^## \(Interface\|Version\)' "$A"/<Addon>/*.toc`.

## 6. Tell the user

Report the version installed and the folders added. If `pgrep -af Wow.exe`
shows the game running, a `/reload` loads it: on Forever that was enough for
an addon added while the game ran (AuctionatorNeutralHouse, 2026-11-29).
Do not close the game yourself.

## Auctionator and the addons that use it

Updating Auctionator, or any addon that uses it (`nix run .#wow-addons --
users`), goes through the `wow-addon-update` skill: it snapshots first, runs
the compatibility check against our AuctionatorNeutralHouse addon, and reviews
the dependents. Auctionator doesn't come from CurseForge: the user hands over
the release zip.

## Removing an addon

Delete its folders from `$A` only once the user confirms the list, i.e. the
main folder plus its `<Addon>_*` plugin folders and anything its zip shipped.
Its settings stay in `WTF/` and can stay.
