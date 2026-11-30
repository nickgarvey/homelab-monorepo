# wow-addons: snapshots of talos's WoW Forever addons and saved variables, our
# AuctionatorNeutralHouse addon, and its compatibility check against an
# Auctionator version.
#
#   snapshot [LABEL]       copy AddOns and WTF into ~/.local/share/wow-addon-backups
#   snapshots              list snapshots, with their Auctionator version
#   restore NAME           put a snapshot's AddOns and saved variables back
#   companion status       whether AuctionatorNeutralHouse is installed and current
#   companion install      install (or update) it from this build
#   companion remove       remove it
#   check [DIR]            run it against the Auctionator in DIR (default: installed)
#   users                  installed addons whose code uses Auctionator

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
      "$(find "$d/AddOns" -mindepth 1 -maxdepth 1 -type d | wc -l)"
  done
  [[ $found == 1 ]] || echo "no snapshots in $backups"
}

restore() {
  local name="${1:?usage: restore NAME (see snapshots)}" snap rel
  snap="$backups/$name"
  [[ -d "$snap/AddOns" && -d "$snap/WTF" ]] || die "no snapshot $snap"
  running && die "WoW is running; quit it first (it rewrites saved variables at logout)"
  echo "saving the current state first:"
  snapshot pre-restore
  cp -a --reflink=auto "$snap/AddOns" "$addons.restoring"
  rm -rf "$addons"
  mv "$addons.restoring" "$addons"
  # Saved variables only, account-wide and per character; WoW's own settings
  # (Config.wtf, keybindings, layouts) stay as they are.
  while IFS= read -r -d '' rel; do
    rel="${rel#"$snap/WTF/"}"
    rm -rf "$wow/WTF/$rel"
    mkdir -p "$(dirname "$wow/WTF/$rel")"
    cp -a --reflink=auto "$snap/WTF/$rel" "$wow/WTF/$rel"
  done < <(find "$snap/WTF" -type d -name SavedVariables -print0)
  echo "restored AddOns and saved variables from $name"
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
      echo "$companion $(toc_version "$dst/$companion.toc"): installed, differs from this build ($(toc_version "$src/$companion.toc")); run companion install"
    fi
    ;;
  install)
    rm -rf "$dst.new"
    cp -r "$src" "$dst.new"
    chmod -R u+w "$dst.new"
    rm -rf "$dst"
    mv "$dst.new" "$dst"
    echo "installed $companion $(toc_version "$dst/$companion.toc")"
    if running; then echo "WoW is running: restart it to load a newly added addon (/reload is enough for an update)"; fi
    ;;
  remove)
    [[ -d "$dst" ]] || { echo "$companion: not installed"; return; }
    rm -rf "$dst"
    echo "removed $companion; Neutral prices stay in Auctionator's saved variables"
    ;;
  *) die "usage: companion status|install|remove" ;;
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
  lua "$share/compat-test.lua" "$dir" "$share/$companion/NeutralHouse.lua" || failed=1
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
    [[ "$name" == Auctionator || "$name" == "$companion" ]] && continue
    if grep -rqIE --include='*.lua' --include='*.xml' --include='*.toc' --exclude-dir=Locales \
        'Auctionator\.|AUCTIONATOR_|Deps:.*Auctionator' "$d"; then
      printf '%-28s %s\n' "$name" "$(toc_version "$(find "$d" -maxdepth 1 -name '*.toc' | head -1)")"
    fi
  done
}

[[ -d "$addons" ]] || die "no AddOns folder at $addons"
cmd="${1:-}"
shift || true
case "$cmd" in
snapshot) snapshot "$@" ;;
snapshots) snapshots ;;
restore) restore "$@" ;;
companion) companion_cmd "$@" ;;
check) check "$@" ;;
users) users ;;
*) sed -n 's/^#   /  /p' "$0" >&2
   die "usage: wow-addons COMMAND" ;;
esac
