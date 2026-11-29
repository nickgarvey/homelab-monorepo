# Apply, revert or check patches/auctionator-neutral-house.patch on talos's installed Auctionator.
#
#   auctionator-patch status   whether the patch is in, and the installed version
#   auctionator-patch apply    back up the addon and its saved prices, then patch
#   auctionator-patch revert   take the patch out again (patch -R)
#
# Changes take effect at the next game start (the patch adds a file, which a
# /reload does not pick up).

patchfile="${AUCTIONATOR_PATCH:?set by the nix wrapper}"
wow="$HOME/.local/share/Steam/steamapps/compatdata/2762441279/pfx/drive_c/Program Files (x86)/World of Warcraft/_forever_"
addon="$wow/Interface/AddOns/Auctionator"
backups="$HOME/.local/share/wow-addon-backups"

[[ -d "$addon" ]] || { echo "no Auctionator at $addon" >&2; exit 1; }
version="$(sed -n 's/^## Version: *//p' "$addon/Auctionator.toc" | tr -d '\r')"

applied() { grep -q 'NeutralHouse.lua' "$addon/Source_ModernAH/Variables/Manifest.xml"; }

running_note() {
  if pgrep -f Wow.exe >/dev/null; then
    echo "WoW is running: restart the game (not just /reload) for this to take effect."
  fi
}

case "${1:-status}" in
status)
  if applied; then echo "Auctionator $version: patched"; else echo "Auctionator $version: not patched"; fi
  ;;
apply)
  if applied; then echo "Auctionator $version is already patched"; exit 0; fi
  patch -p1 -d "$addon" --forward --dry-run -s < "$patchfile" || {
    echo "the patch does not apply to Auctionator $version; nothing changed" >&2
    exit 1
  }
  # One upstream copy per version; saved prices every time.
  upstream="$backups/auctionator-$version-upstream"
  if [[ ! -d "$upstream" ]]; then
    mkdir -p "$backups"
    cp -a "$addon" "$upstream.tmp"
    mv "$upstream.tmp" "$upstream"
  fi
  stamp="$(date +%Y%m%d-%H%M%S)"
  for sv in "$wow"/WTF/Account/*/SavedVariables/Auctionator.lua; do
    [[ -e "$sv" ]] || continue
    acct="$(basename "$(dirname "$(dirname "$sv")")")"
    cp -a "$sv" "$backups/Auctionator.lua.$acct.$stamp"
  done
  patch -p1 -d "$addon" --forward -s < "$patchfile"
  echo "patched Auctionator $version"
  echo "upstream copy: $upstream; saved prices: $backups/Auctionator.lua.*.$stamp"
  running_note
  ;;
revert)
  if ! applied; then echo "Auctionator $version is not patched"; exit 0; fi
  patch -p1 -d "$addon" -R -E --dry-run -s < "$patchfile" || {
    echo "the patch does not reverse cleanly; nothing changed." >&2
    echo "The upstream copy is $backups/auctionator-$version-upstream (copy it over $addon)." >&2
    exit 1
  }
  patch -p1 -d "$addon" -R -E -s < "$patchfile"
  echo "reverted Auctionator $version to upstream"
  echo "Neutral-house prices stay in the saved variables under \"<ruleset> Neutral\"; upstream ignores that table."
  running_note
  ;;
*)
  echo "usage: $0 status|apply|revert" >&2
  exit 2
  ;;
esac
