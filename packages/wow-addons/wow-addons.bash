# wow-addons: snapshots of talos's WoW Forever addons and saved variables, our
# AuctionatorNeutralHouse addon (neutral-house prices, buy lists as shopping
# lists, a Deposit column in the Cancelling tab, item data, holdings), and its
# compatibility check against an Auctionator version.
#
#   snapshot [LABEL]       copy AddOns and WTF into ~/.local/share/wow-addon-backups
#   snapshots              list snapshots, with their Auctionator version
#   restore NAME           put a snapshot's saved variables and unmanaged addon
#                          folders back (managed addons roll back with git)
#   companion status       whether the installed AuctionatorNeutralHouse is this build
#   check [DIR]            run it against the Auctionator in DIR (default: installed)
#   users                  installed addons whose code uses Auctionator
#   collector-data [--out DIR]   write the collector's latest prices as the
#                          AuctionatorNeutralHouse_Data addon (hourly timer)
#   collector-data status [DIR]  when that data was made, and its snapshots' ages
#   buy-list FILE.tsv [--name NAME] [--out DIR]  write a buy list (id, name, qty,
#                          max buy, list price; tab-separated, copper) as the
#                          AuctionatorNeutralHouse_BuyList addon; /reload to load it
#   buy-list status [DIR]  the current buy list
#   buy-list clear [DIR]   remove it
#   item-requests FILE.tsv [--out DIR]  item ids and bonus ids (tab-separated)
#                          for our addon to look up in the game client after a
#                          /reload (AuctionatorNeutralHouse_ItemRequests)
#   item-requests status|clear [DIR]
#   item-data status [FILE]  what our addon has recorded about items, and the
#                          instrumentation of its last runs (after a /reload)
#   item-data export DIR [FILE]  those items and gear variants as Parquet
#                          (items.parquet, variants.parquet), for the gear model
#   holdings [FILE]        every character's holdings as Holdings.lua last saw
#                          them (after a /reload or logout), as JSON lines. Every
#                          line has every field, null where it doesn't apply:
#                          character, faction, location (gold|bags|bank|mail|
#                          auction), house (110/116 for auctions), item_id, key
#                          ("<id>:<bonus ids>"), name, count, bound (soulbound:
#                          not tradable stock; null if unknown), unit_buyout and
#                          unit_bid (copper per unit), status (active|sold),
#                          time_left_s, auction_id, deposit (copper, the whole
#                          post's), posted_quantity, duration_s, posted (epoch),
#                          days_left and cod (mail), and updated (epoch, when
#                          that location was read). One "gold" line per
#                          character carries gold, mail_money and mail_cod
#                          (copper; updated is the gold's). Bank, mail and each
#                          house's auctions are as of the last visit there.
#
# Home-manager installs the addons, ours included, as symlinks into the Nix
# store (modules/desktop/wow/addons.nix); snapshots keep those links as links.

share="${WOW_ADDONS_SHARE:?set by the nix wrapper}"
# WOW_DIR, WOW_ADDON_BACKUPS and WOW_RUNNING_PATTERN are for testing against a copy.
wow="${WOW_DIR:-$HOME/.local/share/Steam/steamapps/compatdata/2762441279/pfx/drive_c/Program Files (x86)/World of Warcraft/_forever_}"
addons="$wow/Interface/AddOns"
backups="${WOW_ADDON_BACKUPS:-$HOME/.local/share/wow-addon-backups}"
companion="AuctionatorNeutralHouse"

die() { echo "$*" >&2; exit 1; }
running() { pgrep -f "${WOW_RUNNING_PATTERN:-Wow.exe}" >/dev/null; }
toc_version() { sed -n 's/^## Version: *//p' "$1" 2>/dev/null | tr -d '\r' | head -1; }

snapshot() {
  local label="${1:-manual}" dest
  [[ "$label" =~ ^[A-Za-z0-9._-]+$ ]] || die "label may use letters, digits, . _ - only"
  dest="$backups/$(date +%Y%m%d-%H%M%S)-$label"
  mkdir -p "$dest"
  cp -a --reflink=auto "$addons" "$dest/AddOns"
  cp -a --reflink=auto "$wow/WTF" "$dest/WTF"
  echo "$dest"
  if running; then
    echo "note: WoW is running; saved variables on disk are from its last /reload or logout" >&2
  fi
}

snapshots() {
  local d found=0
  for d in "$backups"/*/; do
    [[ -d "$d/AddOns" && -d "$d/WTF" ]] || continue
    found=1
    printf '%-48s Auctionator %-6s %s addons\n' "$(basename "$d")" \
      "$(toc_version "$d/AddOns/Auctionator/Auctionator.toc")" \
      "$(find "$d/AddOns" -mindepth 1 -maxdepth 1 \( -type d -o -type l \) | wc -l)"
  done
  [[ $found == 1 ]] || echo "no snapshots in $backups"
}

restore() {
  local name="${1:?usage: restore NAME (see snapshots)}" snap rel d f skipped=()
  snap="$backups/$name"
  [[ -d "$snap/AddOns" && -d "$snap/WTF" ]] || die "no snapshot $snap"
  running && die "WoW is running; quit it first (it rewrites saved variables at logout)"
  echo "saving the current state first:"
  snapshot pre-restore
  # Addons that are home-manager's links now, or were in the snapshot, stay as
  # deployed: they roll back with git and a deploy. Plain folders, such as the
  # runtime data addons, are put back.
  for d in "$snap/AddOns"/*/; do
    f=$(basename "$d")
    if [[ -L "$addons/$f" || -L "$snap/AddOns/$f" ]]; then
      skipped+=("$f")
      continue
    fi
    rm -rf "${addons:?}/$f.restoring"
    cp -a --reflink=auto "$snap/AddOns/$f" "$addons/$f.restoring"
    rm -rf "${addons:?}/$f"
    mv "$addons/$f.restoring" "$addons/$f"
  done
  # Saved variables only, account-wide and per character; WoW's own settings
  # (Config.wtf, keybindings, layouts) stay as they are.
  while IFS= read -r -d '' rel; do
    rel="${rel#"$snap/WTF/"}"
    rm -rf "$wow/WTF/$rel"
    mkdir -p "$(dirname "$wow/WTF/$rel")"
    cp -a --reflink=auto "$snap/WTF/$rel" "$wow/WTF/$rel"
  done < <(find "$snap/WTF" -type d -name SavedVariables -print0)
  echo "restored saved variables and unmanaged addon folders from $name"
  if (( ${#skipped[@]} )); then
    echo "left as deployed (home-manager's, roll back with git): ${skipped[*]}"
  fi
}

companion_cmd() {
  local src="$share/$companion" dst="$addons/$companion"
  case "${1:-status}" in
  status)
    if [[ ! -d "$dst" ]]; then
      echo "$companion: not installed"
    elif diff -rq "$src" "$dst" >/dev/null; then
      echo "$companion $(toc_version "$dst/$companion.toc"): installed, same as this build"
    else
      echo "$companion $(toc_version "$dst/$companion.toc"): installed, differs from this build ($(toc_version "$src/$companion.toc")); deploy talos to install this one"
    fi
    ;;
  *) die "usage: companion status (home-manager installs it: modules/desktop/wow/addons.nix)" ;;
  esac
}

check() {
  local dir="${1:-$addons/Auctionator}" failed=0
  [[ -f "$dir/Auctionator.toc" ]] || die "no Auctionator.toc in $dir"
  echo "Auctionator $(toc_version "$dir/Auctionator.toc") in $dir"
  if [[ -f "$dir/Source_ModernAH/Variables/NeutralHouse.lua" ]]; then
    echo "FAIL  this Auctionator still carries the old neutral-house patch; use an unpatched copy"
    failed=1
  fi
  tripwire() {
    if grep -qE -- "$2" "$dir/$1" 2>/dev/null; then
      echo "ok    $3"
    else
      echo "FAIL  $3 ($1 no longer matches /$2/)"
      failed=1
    fi
  }
  # What journalator's reader and our addon assume about Auctionator.
  tripwire Auctionator.toc '^## Interface:.*16001' "the TOC lists Forever's interface 16001"
  tripwire Auctionator.toc 'Source_ModernAH\\Manifest\.xml' "the TOC loads Source_ModernAH"
  tripwire Source/Variables/Main.lua 'VERSION_KEY_SERIALIZED = 8' "price database format is version 8"
  tripwire Source_ModernAH/Variables/Main.lua 'UnitFactionGroup\("player"\)' "the database key ends with the character's faction"
  tripwire Source_ModernAH/Variables/Main.lua 'IsForever' "the faction suffix is for Forever"
  lua "$share/compat-test.lua" "$dir" "$share/$companion/NeutralHouse.lua" "$share/$companion/Deposits.lua" "$share/$companion/BuyList.lua" || failed=1
  if [[ $failed == 1 ]]; then
    echo "check FAILED"
    return 1
  fi
  echo "check passed"
}

users() {
  local d name
  for d in "$addons"/*/; do
    name="$(basename "$d")"
    [[ "$name" == Auctionator || "$name" == "$companion" || "$name" == "$data_addon" || "$name" == "$buylist_addon" || "$name" == "$requests_addon" ]] && continue
    if grep -rqIE --include='*.lua' --include='*.xml' --include='*.toc' --exclude-dir=Locales \
        'Auctionator\.|AUCTIONATOR_|Deps:.*Auctionator' "$d"; then
      printf '%-28s %s\n' "$name" "$(toc_version "$(find "$d" -maxdepth 1 -name '*.toc' | head -1)")"
    fi
  done
}

# The collector's newest snapshot of each house, as a data addon our addon's
# tooltips read. WOWAH_ROOT (default s3://wow-ah), WOW_HOUSES (default
# "110 116") and WOW_DATES (default today and yesterday, UTC) are for tests.
data_addon="AuctionatorNeutralHouse_Data"

snapshot_epoch() { # 20261130T002611 -> epoch seconds
  local s="$1"
  date -u -d "${s:0:8} ${s:9:2}:${s:11:2}:${s:13:2}" +%s
}

collector_status() {
  local file="${1:-$addons/$data_addon}/Data.lua" now gen
  [[ -f "$file" ]] || { echo "no collector data at $file"; return; }
  now=$(date +%s)
  gen=$(sed -n 's/^  generated = \([0-9]*\),$/\1/p' "$file")
  echo "made $(( (now - gen) / 60 )) min ago ($(date -d "@$gen" '+%Y-%m-%d %H:%M %Z'))"
  sed -n 's/^    \[\([0-9]*\)\] = {time = \([0-9]*\), items = {$/\1 \2/p' "$file" | while read -r house t; do
    echo "house $house: snapshot $(( (now - t) / 60 )) min old, $(grep -c '^      \[' <(sed -n "/^    \[$house\] = /,/^    }},/p" "$file")) items"
  done
}

collector_data() {
  local out="$addons/$data_addon"
  if [[ "${1:-}" == status ]]; then collector_status "${2:-}"; return; fi
  if [[ "${1:-}" == --out ]]; then out="${2:?--out DIR}"; fi
  local root="${WOWAH_ROOT:-s3://wow-ah}" houses="${WOW_HOUSES:-110 116}"
  local dates="${WOW_DATES:-$(date -u +%F) $(date -u -d yesterday +%F)}"
  local work setup="" house d globs="" stamp="" files="" times=""
  work=$(mktemp -d)
  trap 'rm -rf "$work"' RETURN
  [[ "$root" == s3://* ]] && setup="$(cat "$share/s3-setup.sql")"

  # 1. The snapshot files of those dates.
  for house in $houses; do
    for d in $dates; do
      globs+="${globs:+ UNION ALL }SELECT file FROM glob('$root/listings/house=$house/date=$d/*.parquet')"
    done
  done
  duckdb -batch >/dev/null <<SQL
$setup
COPY ($globs) TO '$work/files.csv' (HEADER false);
SQL

  # 2. The newest auctions and commodities file of each house.
  for house in $houses; do
    local kind f newest=""
    for kind in auctions commodities; do
      f=$(grep "/house=$house/.*/$kind-[0-9T]*Z\.parquet$" "$work/files.csv" | sort | tail -1 || true)
      [[ -n "$f" ]] || continue
      files+="${files:+, }'$f'"
      f="${f##*/"$kind"-}"; f="${f%Z.parquet}"
      [[ "$f" > "$newest" ]] && newest="$f"
    done
    [[ -n "$newest" ]] || { echo "no snapshot of house $house on $dates" >&2; continue; }
    stamp+="${stamp:+ }$house=$newest"
    times+="${times:+,}$house:$(snapshot_epoch "$newest")"
  done
  [[ -n "$files" ]] || die "no snapshots found under $root"

  # Nothing new since the last run: leave the file alone.
  if [[ -f "$out/Data.lua" ]] && grep -qxF -- "-- snapshots: $stamp" "$out/Data.lua"; then
    echo "unchanged ($stamp)"
    return
  fi

  # 3. Per house and item variant: the lowest unit price and the units
  # listed. A variant is the item id plus its bonus ids (a random suffix such
  # as "of Shadow Wrath" is a bonus id), so each suffix gets its own price.
  # The key is 9849, or 9849:12761 (bonus ids joined by ";" here, by "," in
  # the Lua string key of step 4).
  duckdb -batch >/dev/null <<SQL
$setup
COPY (
  SELECT house,
         CASE WHEN coalesce(len(bonus_lists), 0) = 0 THEN item_id::VARCHAR
              ELSE item_id || ':' || array_to_string(bonus_lists, ';') END AS key,
         min(unit_price) AS price, sum(quantity) AS units
  FROM read_parquet([$files], hive_partitioning = true)
  GROUP BY ALL
  HAVING min(unit_price) IS NOT NULL
  ORDER BY house, key
) TO '$work/items.csv' (HEADER false);
SQL

  # 4. As Lua: pure data, written next to the old file and moved into place.
  mkdir -p "$out"
  awk -F, -v stamp="$stamp" -v times="$times" -v now="$(date +%s)" '
    BEGIN {
      n = split(times, pairs, ",")
      for (i = 1; i <= n; i++) { split(pairs[i], kv, ":"); t[kv[1]] = kv[2] }
      print "-- Generated by `nix run .#wow-addons -- collector-data` (packages/wow-addons);"
      print "-- the collector'"'"'s newest snapshot per house: item id (\"item id:bonus ids\" for"
      print "-- gear with a random suffix) = {lowest unit price, units}."
      print "-- snapshots: " stamp
      print "AUCTIONATOR_NEUTRAL_HOUSE_DATA = {"
      print "  generated = " now ","
      print "  houses = {"
      house = ""
    }
    {
      if ($1 != house) {
        if (house != "") print "    }},"
        house = $1
        print "    [" house "] = {time = " t[house] ", items = {"
      }
      key = $2
      if (key ~ /:/) { gsub(/;/, ",", key); key = "\"" key "\"" }
      print "      [" key "] = {" $3 ", " $4 "},"
    }
    END {
      if (house != "") print "    }},"
      print "  },"
      print "}"
    }' "$work/items.csv" > "$out/Data.lua.new"
  mv "$out/Data.lua.new" "$out/Data.lua"
  if [[ ! -f "$out/$data_addon.toc" ]]; then
    printf '%s\n' "## Interface: 16001" "## Title: Auctionator Neutral House Data" \
      "## Notes: The homelab collector's latest auction prices, for AuctionatorNeutralHouse's tooltips" \
      "" "Data.lua" > "$out/$data_addon.toc"
  fi
  echo "wrote $out/Data.lua ($stamp)"
}

# A buy list as a data addon: BuyList.lua in our addon makes it an Auctionator
# shopping list at the next auctioneer after a /reload. The input is a TSV,
# one item per line: item id, name, quantity, max buy per unit and list price
# per unit on Booty Bay (copper; 0 for none). Lines starting with # are skipped.
buylist_addon="AuctionatorNeutralHouse_BuyList"

buy_list() {
  local out="$addons/$buylist_addon" name file=""
  name="Carry $(date +%F)"
  case "${1:-}" in
  status)
    local f="${2:-$out}/BuyList.lua" gen
    [[ -f "$f" ]] || { echo "no buy list at $f"; return; }
    gen=$(sed -n 's/^  generated = \([0-9]*\),$/\1/p' "$f")
    echo "$(sed -n 's/^  name = "\(.*\)",$/\1/p' "$f"): $(grep -c '^    {id = ' "$f") items, made $(( ($(date +%s) - gen) / 60 )) min ago"
    return ;;
  clear)
    rm -rf "${2:-$out}"
    echo "removed the buy list; /reload to drop it from tooltips"
    return ;;
  esac
  while [[ $# -gt 0 ]]; do
    case "$1" in
    --name) name="${2:?--name NAME}"; shift 2 ;;
    --out) out="${2:?--out DIR}"; shift 2 ;;
    *) file="$1"; shift ;;
    esac
  done
  [[ -n "$file" && -f "$file" ]] || die "usage: buy-list FILE.tsv [--name NAME] [--out DIR]"
  [[ "$name" =~ ^[^\"\\]+$ ]] || die "the list name can't hold \" or \\"

  mkdir -p "$out"
  awk -F'\t' -v name="$name" -v now="$(date +%s)" '
    function fail(msg) { print "line " NR ": " msg > "/dev/stderr"; bad = 1; exit 1 }
    BEGIN {
      print "-- Generated by `nix run .#wow-addons -- buy-list` (packages/wow-addons)."
      print "AUCTIONATOR_NEUTRAL_HOUSE_BUYLIST = {"
      print "  generated = " now ","
      print "  name = \"" name "\","
      print "  items = {"
    }
    /^#/ || /^[[:space:]]*$/ { next }
    {
      if (NF != 5) fail("want 5 tab-separated fields, got " NF)
      if ($1 !~ /^[0-9]+$/ || $3 !~ /^[0-9]+$/ || $4 !~ /^[0-9]+$/ || $5 !~ /^[0-9]+$/) fail("id, quantity and prices must be whole numbers")
      if ($3 == 0 || $4 == 0) fail("quantity and max buy must be above 0")
      if ($2 == "" || $2 ~ /["\;^]/) fail("the name must be set and can'"'"'t hold \" \\ ; or ^")
      printf "    {id = %d, name = \"%s\", qty = %d, max = %d, list = %d},\n", $1, $2, $3, $4, $5
      n++
    }
    END {
      if (bad) exit 1
      if (n == 0) { print "no items in the file" > "/dev/stderr"; exit 1 }
      print "  },"
      print "}"
    }' "$file" > "$out/BuyList.lua.new" || { rm -f "$out/BuyList.lua.new"; die "buy list not written"; }
  mv "$out/BuyList.lua.new" "$out/BuyList.lua"
  if [[ ! -f "$out/$buylist_addon.toc" ]]; then
    printf '%s\n' "## Interface: 16001" "## Title: Auctionator Neutral House Buy List" \
      "## Notes: A buy list from the homelab, which AuctionatorNeutralHouse loads as an Auctionator shopping list" \
      "" "BuyList.lua" > "$out/$buylist_addon.toc"
  fi
  echo "wrote $out/BuyList.lua (\"$name\", $(grep -c '^    {id = ' "$out/BuyList.lua") items)"
  if running; then echo "WoW is running: /reload, then open an auctioneer"; fi
}

# Items for ItemData.lua in our addon to look up in the game client after the
# next login or /reload: a TSV with an item id and a bonus id (0 or empty for
# none) per line; lines starting with # are skipped. Written as the
# AuctionatorNeutralHouse_ItemRequests addon.
requests_addon="AuctionatorNeutralHouse_ItemRequests"

item_requests() {
  local out="$addons/$requests_addon" file=""
  case "${1:-}" in
  status)
    local f="${2:-$out}/ItemRequests.lua" gen
    [[ -f "$f" ]] || { echo "no item requests at $f"; return; }
    gen=$(sed -n 's/^  generated = \([0-9]*\),$/\1/p' "$f")
    echo "$(grep -c '^    {' "$f") items requested, $(( ($(date +%s) - gen) / 60 )) min ago"
    return ;;
  clear)
    rm -rf "${2:-$out}"
    echo "removed the item requests"
    return ;;
  esac
  while [[ $# -gt 0 ]]; do
    case "$1" in
    --out) out="${2:?--out DIR}"; shift 2 ;;
    *) file="$1"; shift ;;
    esac
  done
  [[ -n "$file" && -f "$file" ]] || die "usage: item-requests FILE.tsv [--out DIR]"

  mkdir -p "$out"
  awk -F'\t' -v now="$(date +%s)" '
    function fail(msg) { print "line " NR ": " msg > "/dev/stderr"; bad = 1; exit 1 }
    BEGIN {
      print "-- Generated by `nix run .#wow-addons -- item-requests` (packages/wow-addons)."
      print "AUCTIONATOR_NEUTRAL_HOUSE_ITEM_REQUESTS = {"
      print "  generated = " now ","
      print "  items = {"
    }
    /^#/ || /^[[:space:]]*$/ { next }
    {
      bonus = (NF >= 2 && $2 != "") ? $2 : 0
      if ($1 !~ /^[0-9]+$/ || bonus !~ /^[0-9]+$/) fail("want an item id and an optional bonus id, whole numbers")
      if (seen[$1 ":" bonus]++) next
      printf "    {%d, %d},\n", $1, bonus
      n++
    }
    END {
      if (bad) exit 1
      if (n == 0) { print "no items in the file" > "/dev/stderr"; exit 1 }
      print "  },"
      print "}"
    }' "$file" > "$out/ItemRequests.lua.new" || { rm -f "$out/ItemRequests.lua.new"; die "item requests not written"; }
  mv "$out/ItemRequests.lua.new" "$out/ItemRequests.lua"
  if [[ ! -f "$out/$requests_addon.toc" ]]; then
    printf '%s\n' "## Interface: 16001" "## Title: Auctionator Neutral House Item Requests" \
      "## Notes: Items the homelab wants AuctionatorNeutralHouse to look up in the game client" \
      "" "ItemRequests.lua" > "$out/$requests_addon.toc"
  fi
  echo "wrote $out/ItemRequests.lua ($(grep -c '^    {' "$out/ItemRequests.lua") items)"
  if running; then echo "WoW is running: /reload to start the lookups"; fi
}

# What ItemData.lua has recorded, and its last runs' instrumentation, from the
# account's saved variables (written on /reload or logout).
item_data() {
  local sv="${1:-}"
  if [[ -z "$sv" ]]; then
    sv=$(find "$wow/WTF/Account" -path '*/SavedVariables/AuctionatorNeutralHouse.lua' -not -path '*/WTF/Account/*/*/*/SavedVariables/*' | head -1)
  fi
  [[ -n "$sv" && -f "$sv" ]] || die "no AuctionatorNeutralHouse saved variables found"
  echo "saved $(date -d "@$(stat -c %Y "$sv")" '+%F %T') ($sv)"
  lua - "$sv" <<'LUA'
    dofile(arg[1])
    local d = AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA
    if type(d) ~= "table" then print("no item data yet") return end
    local function n(t) local c = 0 for _ in pairs(t or {}) do c = c + 1 end return c end
    print(string.format("build %s: %d items, %d gear variants, %d failed", tostring(d.build), n(d.items), n(d.variants), n(d.failed)))
    print(string.format("item scan: %s", d.scannedBuild == d.build and ("done for this build, last " .. os.date("%F %T", d.lastScan or 0))
      or "not done for this build"))
    if d.missing then
      print(string.format("missing at %s: %d of %d listed items without data (%d could not be loaded)",
        os.date("%F %T", d.missing.at), d.missing.count, d.missing.total, d.missing.failed or 0))
    end
    for i, sc in ipairs(d.scans or {}) do
      if sc.refused then
        print(string.format("\nscan %d: %s refused (%s%s); AH open %s; clocks: ours %s, Auctionator's %s",
          i, os.date("%F %T", sc.requested), sc.refused, sc.wait and (", " .. sc.wait .. " s to wait") or "",
          tostring(sc.ahOpen), sc.ourLast and os.date("%T", sc.ourLast) or "-",
          sc.auctionatorLast and os.date("%T", sc.auctionatorLast) or "-"))
      else
        print(string.format("\nscan %d: %s%s, AH open %s, request %s (%s); clocks before: ours %s, Auctionator's %s",
          i, os.date("%F %T", sc.requested),
          sc.forced and string.format(" FORCED %d:%02d after the last scan", math.floor(sc.sinceLast / 60), sc.sinceLast % 60) or "",
          tostring(sc.ahOpen), sc.called and "sent" or "failed", tostring(sc.result),
          sc.ourLast and os.date("%T", sc.ourLast) or "-", sc.auctionatorLast and os.date("%T", sc.auctionatorLast) or "-"))
        print(string.format("  data: %s; rows before %s; %d repeat events ignored; watched %s s",
          sc.dataAt and (sc.rows .. " rows after " .. sc.dataAt .. " s") or (sc.noData and "none (no-data message shown)" or "none yet"),
          tostring(sc.rowsBefore), sc.repeats or 0, tostring(sc.watched or "-")))
        if sc.read then
          print(string.format("  read: %d rows, %d new, %d already known or queued, in %s s; %d rows had no link yet,"
            .. " %d of them read again later, %s still without",
            sc.read.rows, sc.read.new, sc.read.known, tostring(sc.read.seconds), sc.read.noLink or 0,
            sc.read.relinked or 0, tostring(sc.read.stillNoLink or "-")))
        end
        if sc.finishedAt then
          print(string.format("  result: %d new items, %d new gear variants, %d failed; finished %s s after the request",
            sc.newItems or 0, sc.newVariants or 0, sc.failed or 0, tostring(sc.finishedAt)))
        end
        local polls = {}
        for _, p in ipairs(sc.polls or {}) do polls[#polls + 1] = p[1] .. "s:" .. p[2] end
        print("  replicate rows polled: " .. table.concat(polls, " "))
        for _, e in ipairs(sc.events or {}) do
          print(string.format("  %6.1f s  %s  %s%s", e[1], e[2], e[3],
            e[4] and string.format("  (x%d, last at %.1f s)", e[4], e[5]) or ""))
        end
      end
    end
    for i, r in ipairs(d.runs or {}) do
      print(string.format("\nrun %d: %s, version %s, cap %s, %s",
        i, os.date("%F %T", r.started), tostring(r.version), tostring(r.maxLoading),
        r.finished and ("finished in " .. tostring(r.seconds) .. " s") or "not finished at save"))
      print(string.format("  scanned %d auctions, requested %d, recorded %d; failed: %d unknown id, %d server, %d timed out",
        r.scanned or 0, r.requested, r.recorded, r.failed.unknown or 0, r.failed.server or 0,
        (r.failed.timeout or 0) + (r.failed.tries or 0)))
      print(string.format("  server: %d requests (%d repeats), %d answered ok, %d failed, peak %d waiting, %d answers for others",
        r.requests, r.rerequests, r.answersOk, r.answersFailed, r.peakWaiting, r.answersOther))
      local parts = {}
      for j, c in ipairs(r.latency) do
        local b = r.latencyBuckets[j]
        parts[#parts + 1] = (b and ("<=" .. b .. "s") or (">" .. r.latencyBuckets[#r.latencyBuckets] .. "s")) .. " " .. c
      end
      print("  answer times: " .. table.concat(parts, ", "))
      local t = r.timeline or {}
      local step = math.max(1, math.floor(#t / 12))
      print("  timeline (s, done, waiting, queued, in queue, requests, answers, fps):")
      for j = 1, #t, step do
        local row = {}
        for k = 1, 8 do row[k] = tostring(t[j][k] or "-") end
        print("    " .. table.concat(row, " "))
      end
      if #t > 0 and (#t - 1) % step ~= 0 then
        local row = {}
        for k = 1, 8 do row[k] = tostring(t[#t][k] or "-") end
        print("    " .. table.concat(row, " "))
      end
    end
LUA
}

# item-data export DIR [FILE]: the recorded items and gear variants as
# Parquet, for packages/wow-ah/gear-model.
#   items.parquet     item_id, name, sell (copper), ilvl, req, quality, class,
#                     subclass, equip, bind, seen, build
#   variants.parquet  item_id, bonus (0 for none), name, stats
#                     (MAP(VARCHAR, DOUBLE), the client's ITEM_MOD_*_SHORT and
#                     RESISTANCE<n>_NAME keys), lines, seen, build
item_data_export() {
  local out="${1:-}" sv="${2:-}"
  [[ -n "$out" ]] || die "usage: item-data export DIR [FILE]"
  if [[ -z "$sv" ]]; then
    sv=$(find "$wow/WTF/Account" -path '*/SavedVariables/AuctionatorNeutralHouse.lua' -not -path '*/WTF/Account/*/*/*/SavedVariables/*' | head -1)
  fi
  [[ -n "$sv" && -f "$sv" ]] || die "no AuctionatorNeutralHouse saved variables found"
  mkdir -p "$out"
  local tmp
  tmp=$(mktemp -d)
  lua - "$sv" "$tmp" <<'LUA'
    dofile(arg[1])
    local d = AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA
    if type(d) ~= "table" or type(d.items) ~= "table" then error("no item data in " .. arg[1]) end
    local function str(s)
      if s == nil then return "null" end
      return '"' .. tostring(s):gsub('[%c"\\]', function(c)
        if c == '"' then return '\\"' elseif c == "\\" then return "\\\\" end
        return string.format("\\u%04x", c:byte())
      end) .. '"'
    end
    local function num(n) return type(n) == "number" and string.format("%.17g", n) or "null" end
    local build = str(d.build)
    local f = assert(io.open(arg[2] .. "/items.jsonl", "w"))
    for id, it in pairs(d.items) do
      f:write(string.format('{"item_id":%d,"name":%s,"sell":%s,"ilvl":%s,"req":%s,"quality":%s,"class":%s,'
        .. '"subclass":%s,"equip":%s,"bind":%s,"seen":%s,"build":%s}\n', id, str(it.name), num(it.sell),
        num(it.ilvl), num(it.req), num(it.quality), num(it.class), num(it.subclass), str(it.equip),
        num(it.bind), num(it.seen), build))
    end
    f:close()
    f = assert(io.open(arg[2] .. "/variants.jsonl", "w"))
    for key, v in pairs(d.variants or {}) do
      local id, bonus = key:match("^(%d+):(%d*)$")
      if id then
        local stats = {}
        for k, x in pairs(v.stats or {}) do stats[#stats + 1] = str(k) .. ":" .. num(x) end
        table.sort(stats)
        local lines = {}
        for _, l in ipairs(v.lines or {}) do lines[#lines + 1] = str(l) end
        f:write(string.format('{"item_id":%s,"bonus":%s,"name":%s,"stats":{%s},"lines":[%s],"seen":%s,"build":%s}\n',
          id, bonus ~= "" and bonus or "0", str(v.name), table.concat(stats, ","), table.concat(lines, ","),
          num(v.seen), build))
      end
    end
    f:close()
LUA
  duckdb -c "
    COPY (SELECT item_id::INTEGER AS item_id, name, sell::BIGINT AS sell, ilvl::INTEGER AS ilvl, req::INTEGER AS req,
                 quality::INTEGER AS quality, class::INTEGER AS class, subclass::INTEGER AS subclass, equip,
                 bind::INTEGER AS bind, to_timestamp(seen) AS seen, build
          FROM read_json('$tmp/items.jsonl', format = 'newline_delimited',
               columns = {item_id: 'INTEGER', name: 'VARCHAR', sell: 'BIGINT', ilvl: 'INTEGER', req: 'INTEGER',
                          quality: 'INTEGER', class: 'INTEGER', subclass: 'INTEGER', equip: 'VARCHAR',
                          bind: 'INTEGER', seen: 'DOUBLE', build: 'VARCHAR'})
          ORDER BY item_id) TO '$out/items.parquet' (FORMAT parquet);
    COPY (SELECT item_id, bonus, name, stats, lines, to_timestamp(seen) AS seen, build
          FROM read_json('$tmp/variants.jsonl', format = 'newline_delimited',
               columns = {item_id: 'INTEGER', bonus: 'INTEGER', name: 'VARCHAR', stats: 'MAP(VARCHAR, DOUBLE)',
                          lines: 'VARCHAR[]', seen: 'DOUBLE', build: 'VARCHAR'})
          ORDER BY item_id, bonus) TO '$out/variants.parquet' (FORMAT parquet);
    SELECT (SELECT count(*) FROM '$out/items.parquet') AS items, (SELECT count(*) FROM '$out/variants.parquet') AS variants;
  "
  rm -rf "$tmp"
}

# holdings [FILE]: Holdings.lua's snapshot of every character's holdings as
# JSON lines (see the header comment).
holdings() {
  local sv="${1:-}"
  if [[ -z "$sv" ]]; then
    sv=$(find "$wow/WTF/Account" -path '*/SavedVariables/AuctionatorNeutralHouse.lua' -not -path '*/WTF/Account/*/*/*/SavedVariables/*' | head -1)
  fi
  [[ -n "$sv" && -f "$sv" ]] || die "no AuctionatorNeutralHouse saved variables found"
  if running; then
    echo "note: WoW is running; saved variables on disk are from its last /reload or logout" >&2
  fi
  lua - "$sv" <<'LUA'
    dofile(arg[1])
    local h = AUCTIONATOR_NEUTRAL_HOUSE_HOLDINGS
    if type(h) ~= "table" then error("no holdings in " .. arg[1] .. " (log in with AuctionatorNeutralHouse 1.9.0 or later, then /reload)") end
    local FIELDS = {"character", "faction", "location", "house", "item_id", "key", "name", "count", "bound",
      "unit_buyout", "unit_bid", "status", "time_left_s", "auction_id", "deposit", "posted_quantity", "duration_s",
      "posted", "days_left", "cod", "gold", "mail_money", "mail_cod", "updated"}
    local function str(s)
      return '"' .. tostring(s):gsub('[%c"\\]', function(c)
        if c == '"' then return '\\"' elseif c == "\\" then return "\\\\" end
        return string.format("\\u%04x", c:byte())
      end) .. '"'
    end
    local function json(v)
      if v == nil then return "null"
      elseif type(v) == "boolean" then return tostring(v)
      elseif type(v) == "number" then return string.format("%.14g", v)
      end
      return str(v)
    end
    local function emit(row)
      local parts = {}
      for i, f in ipairs(FIELDS) do parts[i] = str(f) .. ":" .. json(row[f]) end
      print("{" .. table.concat(parts, ",") .. "}")
    end
    local function sorted(t, by)
      local list = {}
      for _, v in ipairs(t or {}) do list[#list + 1] = v end
      table.sort(list, by or function(a, b)
        if a.key ~= b.key then return tostring(a.key) < tostring(b.key) end
        return tostring(a.bound) < tostring(b.bound)
      end)
      return list
    end
    local names = {}
    for name in pairs(h) do names[#names + 1] = name end
    table.sort(names)
    for _, name in ipairs(names) do
      local c = h[name]
      local base = {character = name, faction = c.faction}
      local function row(location, it, extra, updated)
        local r = {location = location, item_id = it.itemID, key = it.key, name = it.name, count = it.count,
          bound = it.bound, updated = updated}
        for k, v in pairs(base) do r[k] = v end
        for k, v in pairs(extra or {}) do r[k] = v end
        emit(r)
      end
      local gold, mail = c.gold or {}, c.mail or {}
      emit({character = name, faction = c.faction, location = "gold", gold = gold.copper,
        mail_money = mail.money, mail_cod = mail.cod, updated = gold.updated})
      for _, location in ipairs({"bags", "bank"}) do
        local l = c[location]
        if type(l) == "table" then
          for _, it in ipairs(sorted(l.items)) do row(location, it, nil, l.updated) end
        end
      end
      for _, it in ipairs(sorted(mail.items)) do
        row("mail", it, {days_left = it.daysLeft, cod = it.cod}, mail.updated)
      end
      local HOUSE = {faction = c.faction == "Alliance" and 110 or nil, neutral = 116}
      for _, key in ipairs({"faction", "neutral"}) do
        local l = type(c.auctions) == "table" and c.auctions[key]
        if type(l) == "table" then
          for _, a in ipairs(sorted(l.auctions, function(x, y) return (x.id or 0) < (y.id or 0) end)) do
            row("auction", {itemID = a.itemID, key = a.key, name = a.name, count = a.quantity, bound = false}, {
              house = HOUSE[key], unit_buyout = a.unitBuyout, unit_bid = a.unitBid, status = a.status,
              time_left_s = a.timeLeft, auction_id = a.id, deposit = a.deposit, posted_quantity = a.postedQuantity,
              duration_s = a.duration, posted = a.posted,
            }, l.updated)
          end
        end
      end
    end
LUA
}

cmd="${1:-}"
shift || true
# `check DIR` needs only DIR: flake-bot runs it on wabbajack, which has no game.
if [[ ! ( "$cmd" == check && $# -gt 0 ) ]]; then
  [[ -d "$addons" ]] || die "no AddOns folder at $addons"
fi
case "$cmd" in
snapshot) snapshot "$@" ;;
snapshots) snapshots ;;
restore) restore "$@" ;;
companion) companion_cmd "$@" ;;
check) check "$@" ;;
users) users ;;
collector-data) collector_data "$@" ;;
buy-list) buy_list "$@" ;;
item-requests) item_requests "$@" ;;
holdings) holdings "$@" ;;
item-data)
  case "${1:-}" in
  export) shift; item_data_export "$@" ;;
  status) shift; item_data "$@" ;;
  *) item_data "$@" ;;
  esac ;;
*) sed -n 's/^#   /  /p' "$0" >&2
   die "usage: wow-addons COMMAND" ;;
esac
