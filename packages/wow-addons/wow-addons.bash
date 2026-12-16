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
#                          max buy, list price, and optionally the house to list
#                          on, 110 or 116, and the house to buy on, 110 by
#                          default; tab-separated, copper) as the
#                          AuctionatorNeutralHouse_BuyList addon; /reload to load it
#   buy-list status [DIR]  the current buy list
#   buy-list clear [DIR]   remove it
#   advice FILE.tsv [--interval H] [--cancel FILE.tsv] [--out DIR]  write the
#                          advice (id, name, action list|stop, house, price,
#                          expiries, target, vendor; tab-separated, copper;
#                          from wow-trade advice), and the auctions to cancel,
#                          as the AuctionatorNeutralHouse_Advice addon
#   advice status [DIR]    the current advice
#   advice clear [DIR]     remove it
#   values FILE.tsv [--deployable COPPER] [--share F] [--out DIR]  write the
#                          bargain table (from wow-trade values) as the
#                          AuctionatorNeutralHouse_Values addon
#   values status [DIR]    the current bargain table
#   values clear [DIR]     remove it
#   price-net FILE [--out DIR]  install the gear model's addon_net.lua (the
#                          gear price network) as the AuctionatorNeutralHouse_PriceNet
#                          addon, once its test vectors pass in our PriceNet.lua
#   price-net status [DIR] the installed network, rechecked
#   price-net clear [DIR]  remove it
#   bargains [FILE]        the bargain lists Bargains.lua made after scans
#   scans [FILE]           the whole-house scans Bargains.lua recorded
#                          (after a /reload), as JSON lines
#   item-data status [FILE]  what our addon has recorded about items (after a
#                          /reload)
#   item-data export DIR [FILE]  those items and gear variants as Parquet
#                          (items.parquet, variants.parquet), for the gear model
#   post-log [FILE]        the auctions posted with a post-time price, as
#                          JSON lines (post_log below), for `wow-trade pricing`
#   holdings [FILE]        every character's holdings as Holdings.lua last saw
#                          them (after a /reload or logout), as JSON lines. Every
#                          line has every field, null where it doesn't apply:
#                          character, faction, location (gold|bags|bank|mail|
#                          auction|auction_house), house (110/116 for auctions), item_id, key
#                          ("<id>:<bonus ids>"), name, count, bound (soulbound:
#                          not tradable stock; null if unknown), unit_buyout and
#                          unit_bid (copper per unit), status (active|sold),
#                          time_left_s, auction_id, deposit (copper, the whole
#                          post's), posted_quantity, duration_s, posted (epoch),
#                          days_left and cod (mail), and updated (epoch, when
#                          that location was read). One "gold" line per
#                          character carries gold, mail_money and mail_cod
#                          (copper; updated is the gold's), mail_letters (the
#                          letters the inbox showed) and mail_letters_total
#                          (with those waiting on the server behind a full
#                          inbox, whose contents are not read) and mail_updated
#                          (when the mailbox was read). Bank, mail and each
#                          house's auctions are as of the last visit there; one
#                          "auction_house" line per house visited carries only
#                          house and updated, so a visit with no auctions shows.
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
  # The Selling tab's advice line and price (Advice.lua's HookSelling).
  local sale=Source_ModernAH/Tabs/Selling/Mixins/SaleItem.lua
  for method in UpdateForNewItem UpdateForNoItem ProcessItemResults UpdateSalesPrice; do
    tripwire "$sale" "^function AuctionatorSaleItemMixin:$method\\(" "the Selling tab has $method"
  done
  tripwire "$sale" '\[12\] = 1,' "the Selling tab's duration values are 12, 24, 48"
  tripwire Source_ModernAH/Tabs/Selling/Frames/SaleItem.xml 'mixin="AuctionatorSaleItemMixin"' "the Selling tab's item frame uses AuctionatorSaleItemMixin"
  tripwire Source_ModernAH/Tabs/Selling/Frames/SaleItem.xml 'parentKey="TitleArea"' "the Selling tab's item frame has a TitleArea"
  # The Selling tab's prefetch of the next item (Prefetch.lua).
  for method in DoSearch ProcessCommodityResults RefreshButtonClicked; do
    tripwire "$sale" "^function AuctionatorSaleItemMixin:$method\\(" "the Selling tab has $method"
  done
  tripwire "$sale" 'Auctionator\.AH\.SendSearchQueryByItemKey\(self\.expectedItemKey' "the Selling tab searches through Auctionator.AH.SendSearchQueryByItemKey"
  tripwire "$sale" 'Auctionator\.AH\.SendSellSearchQueryByItemKey\(self\.expectedItemKey' "the Selling tab searches gear through Auctionator.AH.SendSellSearchQueryByItemKey"
  tripwire "$sale" 'itemLevel = 0, itemSuffix = 0, battlePetSpeciesID = 0' "the Selling tab searches gear on the level-0 key"
  tripwire Source/Tabs/Selling/Mixins/BagUse.lua 'postingInfo\.nextItem = button\.nextItem' "the Selling tab's next item comes from the bag view's button"
  tripwire Source/Groups/View.lua 'self\.itemMap\[keyName\]\[button\.itemInfo\.sortKey\] = button' "the bag view maps keyName and sortKey to its buttons"
  tripwire Source_ModernAH/Tabs/Selling/Frames/Main.xml 'parentKey="CurrentPricesProvider"' "the Selling tab's listings come from CurrentPricesProvider"
  tripwire Source_ModernAH/Tabs/DataProviders/SearchProvider.lua 'eventName == "COMMODITY_SEARCH_RESULTS_UPDATED" and self\.expectedItemKey' "the listings panel reads commodity results on COMMODITY_SEARCH_RESULTS_UPDATED"
  tripwire Source_ModernAH/AH/Mixins/SearchScan.lua 'self\.searchFunc = function\(\)' "the search scan queues its search as searchFunc"
  tripwire Source_ModernAH/AH/Mixins/SearchScan.lua 'Events\.CommoditySearchResultsReady, itemID' "the search scan fires CommoditySearchResultsReady"
  tripwire Source/AH/Mixins/Queue.lua '^function Auctionator\.AH\.QueueMixin:Remove\(' "the AH queue can remove a queued search"
  # The plan bar (PlanBar.lua) drives Auctionator's commodity buy view.
  local buy=Source_ModernAH/Tabs/Buying/Commodity
  tripwire Source_ModernAH/Core/Mixin.lua '"AuctionatorBuyCommodityFrame",' "the commodity buy view is the global AuctionatorBuyCommodityFrame"
  tripwire Source_ModernAH/Core/Mixin.lua 'AuctionatorShoppingFrame,' "the commodity buy view sits in AuctionatorShoppingFrame"
  tripwire "$buy/Mixins/Main.lua" 'eventName == Auctionator\.Buying\.Events\.ShowCommodityBuy then' "the buy view opens on ShowCommodityBuy"
  tripwire "$buy/Mixins/Main.lua" 'self\.selectedQuantity = rowData\.purchaseQuantity or 1' "the buy view takes its quantity from rowData.purchaseQuantity"
  tripwire "$buy/Mixins/Main.lua" 'Auctionator\.AH\.SendSearchQueryByItemKey\(self\.itemKey' "the buy view searches through Auctionator.AH.SendSearchQueryByItemKey"
  for method in OnEvent UpdateView BuyClicked; do
    tripwire "$buy/Mixins/Main.lua" "^function AuctionatorBuyCommodityFrameTemplateMixin:$method\\(" "the buy view has $method"
  done
  tripwire "$buy/Mixins/Main.lua" 'self\.FinalConfirmationDialog:SetDetails\(\{' "the buy view's quote goes to FinalConfirmationDialog:SetDetails"
  tripwire "$buy/Mixins/Main.lua" 'unitPrice = newUnitPrice,' "the quote carries the price per unit"
  tripwire "$buy/Mixins/Dialogs.lua" '^function AuctionatorBuyCommodityFinalConfirmationDialogMixin:ConfirmPurchase\(' "the confirmation dialog has ConfirmPurchase"
  tripwire "$buy/Mixins/Dialogs.lua" '^function AuctionatorBuyCommodityWidePriceRangeWarningDialogMixin:StartPurchase\(' "the wide-price warning has StartPurchase"
  tripwire "$buy/Frames/Main.xml" 'parentKey="FinalConfirmationDialog"' "the buy view has a FinalConfirmationDialog"
  # ... and its item buy view, for bargains.
  local item=Source_ModernAH/Tabs/Buying/Item
  tripwire Source_ModernAH/Core/Mixin.lua '"AuctionatorBuyItemFrame",' "the item buy view is the global AuctionatorBuyItemFrame"
  tripwire "$item/Mixins/Main.lua" 'self\.expectedItemKey = rowData\.itemKey' "the item buy view opens on ShowItemBuy's itemKey"
  tripwire "$item/Mixins/Main.lua" 'Auctionator\.AH\.SendSearchQueryByItemKey\(self\.expectedItemKey' "the item buy view searches through Auctionator.AH.SendSearchQueryByItemKey"
  tripwire "$item/Frames/Main.xml" 'parentKey="BuyDialog"' "the item buy view has a BuyDialog"
  tripwire "$item/Frames/Main.xml" 'parentKey="DataProvider" mixin="AuctionatorBuyItemDataProviderMixin"' "the item buy view's listings come from its DataProvider"
  tripwire "$item/Mixins/Dialog.lua" 'Auctionator\.Buying\.Events\.ShowItemConfirmation,' "the item confirmation opens on ShowItemConfirmation"
  tripwire "$item/Mixins/Dialog.lua" 'C_AuctionHouse\.PlaceBid\(self\.auctionID, self\.price\)' "the item confirmation buys with PlaceBid at its price"
  tripwire Source_ModernAH/Tabs/DataProviders/BuyItem.lua 'eventName == "ITEM_SEARCH_RESULTS_UPDATED" and self\.expectedItemKey' "the item listings read results on ITEM_SEARCH_RESULTS_UPDATED"
  tripwire Source_ModernAH/Search/GetBuyResult.lua '^function Auctionator\.Search\.GetBuyItemResult\(' "Auctionator.Search.GetBuyItemResult makes an item row"
  # The Cancelling tab's rows and list (Cancel.lua).
  tripwire Source_ModernAH/Tabs/ResultsListing/Mixins/CancellingListResultsRow.lua '^function AuctionatorCancellingListResultsRowMixin:Populate\(' "the Cancelling tab's rows have Populate"
  tripwire Source_ModernAH/Tabs/DataProviders/Cancelling.lua 'self:AppendEntries\(results, true\)' "the Cancelling tab lists all auctions in one AppendEntries"
  tripwire Source_ModernAH/Tabs/DataProviders/Cancelling.lua 'headerText = AUCTIONATOR_L_IS_UNDERCUT,' "the Cancelling tab's Undercut? column is AUCTIONATOR_L_IS_UNDERCUT"
  tripwire Source_ModernAH/Tabs/DataProviders/Cancelling.lua 'headerText = AUCTIONATOR_L_ITEMS_AHEAD,' "the Cancelling tab's Items Ahead column is AUCTIONATOR_L_ITEMS_AHEAD"
  lua "$share/compat-test.lua" "$dir" "$share/$companion/NeutralHouse.lua" "$share/$companion/Deposits.lua" "$share/$companion/BuyList.lua" "$share/$companion/Cancel.lua" || failed=1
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
    [[ "$name" == Auctionator || "$name" == "$companion" || "$name" == "$data_addon" || "$name" == "$buylist_addon" || "$name" == "$advice_addon" ]] && continue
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
# one item per line: item id, name, quantity, max buy per unit, list price per
# unit (copper; 0 for none) and optionally the house to list on (110, 116, or
# 0 for unknown), the house to buy on (110 or 116) and the item key ("<id>"
# or "<id>:<suffix bonus id>"; empty for any). Lines starting with # are skipped.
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
      if (NF < 5 || NF > 8) fail("want 5 to 8 tab-separated fields, got " NF)
      house = (NF >= 6) ? $6 : 0
      if (house !~ /^(0|110|116)$/) fail("the sell house must be 110, 116 or 0 (unknown)")
      buy = (NF >= 7) ? $7 : 110
      key = (NF == 8) ? $8 : ""
      if (key !~ /^([0-9]+(:[0-9]+)?)?$/ || (key != "" && key !~ "^" $1 "(:|$)")) fail("the key must be <id> or <id>:<suffix bonus id> of the line'"'"'s item")
      if (buy !~ /^(110|116)$/) fail("the buy house must be 110 or 116")
      if ($1 !~ /^[0-9]+$/ || $3 !~ /^[0-9]+$/ || $4 !~ /^[0-9]+$/ || $5 !~ /^[0-9]+$/) fail("id, quantity and prices must be whole numbers")
      if ($3 == 0 || $4 == 0) fail("quantity and max buy must be above 0")
      if ($2 == "" || $2 ~ /["\;^]/) fail("the name must be set and can'"'"'t hold \" \\ ; or ^")
      printf "    {id = %d, name = \"%s\", qty = %d, max = %d, list = %d, house = %d, buy = %d%s},\n", $1, $2, $3, $4, $5, house, buy, (key == "" ? "" : ", key = \"" key "\"")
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

# The advice as a data addon: Advice.lua in our addon rings each item's bag
# slot, adds a tooltip line and checks posts. The input is `wow-trade
# advice`'s TSV, one item per line: item id, name, action (list, hold or stop),
# house (110, 116, or 0), price per unit, expiries in the current price run,
# the price that sells, vendor sell per unit (copper), and optionally the item
# key's bonus ids (comma-separated; empty for none), which tell suffixes apart,
# and optionally probe (1: a probe still learning its sell-through), and
# optionally, all four or none, for the Selling tab's post-time price: what a
# copy cost, the deposit at the check interval, the hours of snapshots behind
# the key's sales and their unit prices (comma-separated). Lines starting with #
# are skipped. --interval is the agreed check interval in hours.
# --cancel is `wow-trade advice`'s cancel advice, which Cancel.lua highlights
# in the Cancelling tab: one live auction per line: auction id, item id, action
# (reprice, repost, move or stop), the house to post it on, the price to post
# at (0: none), the gain over leaving it (copper) and why.
advice_addon="AuctionatorNeutralHouse_Advice"

advice() {
  local out="$addons/$advice_addon" file="" interval=8 cancel=""
  case "${1:-}" in
  status)
    local f="${2:-$out}/Advice.lua" gen
    [[ -f "$f" ]] || { echo "no advice at $f"; return; }
    gen=$(sed -n 's/^  generated = \([0-9]*\),$/\1/p' "$f")
    echo "advice: $(grep -c "^    {id = " "$f") items ($(grep -c "action = \"stop\"" "$f") stop, $(grep -c "action = \"hold\"" "$f") hold), $(grep -c "^    \[" "$f") auctions to cancel, made $(( ($(date +%s) - gen) / 60 )) min ago"
    return ;;
  clear)
    rm -rf "${2:-$out}"
    echo "removed the advice; /reload to drop its rings and tooltips"
    return ;;
  esac
  while [[ $# -gt 0 ]]; do
    case "$1" in
    --interval) interval="${2:?--interval H}"; shift 2 ;;
    --cancel) cancel="${2:?--cancel FILE.tsv}"; shift 2 ;;
    --out) out="${2:?--out DIR}"; shift 2 ;;
    *) file="$1"; shift ;;
    esac
  done
  [[ -n "$file" && -f "$file" ]] || die "usage: advice FILE.tsv [--interval H] [--cancel FILE.tsv] [--out DIR]"
  [[ -z "$cancel" || -f "$cancel" ]] || die "no cancel advice at $cancel"
  [[ "$interval" =~ ^(2|8|24)$ ]] || die "--interval must be 2, 8 or 24 (hours)"

  mkdir -p "$out"
  awk -F'\t' -v now="$(date +%s)" -v interval="$interval" '
    function fail(msg) { print "line " NR ": " msg > "/dev/stderr"; bad = 1; exit 1 }
    BEGIN {
      print "-- Generated by `nix run .#wow-addons -- advice` (packages/wow-addons)."
      print "AUCTIONATOR_NEUTRAL_HOUSE_ADVICE = {"
      print "  generated = " now ","
      print "  interval_h = " interval ","
      print "  items = {"
    }
    /^#/ || /^[[:space:]]*$/ { next }
    {
      if (NF < 8 || NF > 14 || (NF > 10 && NF < 14)) fail("want 8 to 10 or 14 tab-separated fields, got " NF)
      if (NF >= 9 && $9 !~ /^[0-9,]*$/) fail("the bonus ids must be comma-separated whole numbers")
      if (NF >= 10 && $10 !~ /^[01]$/) fail("probe must be 0 or 1")
      if ($3 != "list" && $3 != "hold" && $3 != "stop") fail("the action must be list, hold or stop")
      if ($4 !~ /^(0|110|116)$/) fail("the house must be 110, 116 or 0 (unknown)")
      if ($1 !~ /^[0-9]+$/ || $5 !~ /^[0-9]+$/ || $6 !~ /^[0-9]+$/ || $7 !~ /^[0-9]+$/ || $8 !~ /^[0-9]+$/) fail("id, price, expiries, target and vendor must be whole numbers")
      if ($2 == "" || $2 ~ /["\\^]/) fail("the name must be set and can'"'"'t hold \" \\ or ^")
      sale = ""
      if (NF == 14) {
        if ($11 !~ /^[0-9]+$/ || $12 !~ /^[0-9]+$/) fail("cost and deposit must be whole numbers")
        if ($13 !~ /^[0-9]+(\.[0-9]+)?$/) fail("sale hours must be a number")
        if ($14 !~ /^[0-9,]*$/) fail("the sale prices must be comma-separated whole numbers")
        sale = sprintf(", cost = %d, deposit = %d, sale_hours = %s, sales = {%s}", $11, $12, $13, $14)
      }
      printf "    {id = %d, name = \"%s\", action = \"%s\", house = %d, price = %d, expiries = %d, target = %d, vendor = %d, bonus = \"%s\", probe = %s%s},\n", $1, $2, $3, $4, $5, $6, $7, $8, (NF >= 9 ? $9 : ""), (NF >= 10 && $10 == "1" ? "true" : "false"), sale
      n++
    }
    END {
      if (bad) exit 1
      print "  },"
    }' "$file" > "$out/Advice.lua.new" || { rm -f "$out/Advice.lua.new"; die "advice not written"; }
  # The cancel advice: the live auctions the Cancelling tab highlights.
  if [[ -n "$cancel" ]]; then
    awk -F'\t' '
      function fail(msg) { print "cancel line " NR ": " msg > "/dev/stderr"; bad = 1; exit 1 }
      BEGIN { print "  cancel = {" }
      /^#/ || /^[[:space:]]*$/ { next }
      {
        if (NF != 7) fail("want 7 tab-separated fields, got " NF)
        if ($1 !~ /^[0-9]+$/ || $2 !~ /^[0-9]+$/ || $5 !~ /^[0-9]+$/ || $6 !~ /^[0-9]+$/) fail("auction id, item id, price and gain must be whole numbers")
        if ($3 != "reprice" && $3 != "repost" && $3 != "move" && $3 != "stop") fail("the action must be reprice, repost, move or stop")
        if ($4 !~ /^(0|110|116)$/) fail("the house must be 110, 116 or 0")
        if ($7 ~ /["\\]/) fail("the reason can'"'"'t hold \" or \\")
        printf "    [%d] = {item = %d, action = \"%s\", house = %d, price = %d, gain = %d, why = \"%s\"},\n", $1, $2, $3, $4, $5, $6, $7
      }
      END { if (bad) exit 1; print "  }," }' "$cancel" >> "$out/Advice.lua.new" || { rm -f "$out/Advice.lua.new"; die "advice not written"; }
  fi
  echo "}" >> "$out/Advice.lua.new"
  mv "$out/Advice.lua.new" "$out/Advice.lua"
  if [[ ! -f "$out/$advice_addon.toc" ]]; then
    printf '%s\n' "## Interface: 16001" "## Title: Auctionator Neutral House Advice" \
      "## Notes: The homelab's advice for each item the bank alt holds, which AuctionatorNeutralHouse shows as bag rings, tooltips and a post check" \
      "" "Advice.lua" > "$out/$advice_addon.toc"
  fi
  echo "wrote $out/Advice.lua ($(grep -c '^    {id = ' "$out/Advice.lua") items, ${interval}h interval)"
  if running; then echo "WoW is running: /reload to see it"; fi
}

# The bargain table as a data addon: Bargains.lua in our addon compares each
# full Auctionator scan with it and makes a shopping list of the copies under
# their cap. The input is `wow-trade values`'s TSV, one key per line: the
# house it is bought on (110 or 116), the addon's key ("<id>" or "<id>:<suffix
# name>"), wow-trade's key ("<id>" or "<id>:<bonus>"), item id, name (with the
# suffix), cap, list price, the house to sell on, expected profit at the cap
# (copper). Lines starting with # are skipped. --deployable is the bank alt's
# deployable gold (copper), the most a list's prices may total; --share the
# cap's share of the list price, for the record. Entries go in chunks of
# 1000, each in its own function: Lua 5.1 allows 2^18 constants per function.
values_addon="AuctionatorNeutralHouse_Values"

values() {
  local out="$addons/$values_addon" file="" deployable="nil" share="nil"
  case "${1:-}" in
  status)
    local f="${2:-$out}/Values.lua" gen
    [[ -f "$f" ]] || { echo "no bargain table at $f"; return; }
    gen=$(sed -n 's/^  generated = \([0-9]*\),$/\1/p' "$f")
    echo "bargain table: $(grep -c '^  \["' "$f") keys, made $(( ($(date +%s) - gen) / 60 )) min ago"
    return ;;
  clear)
    rm -rf "${2:-$out}"
    echo "removed the bargain table; /reload to stop making bargain lists"
    return ;;
  esac
  while [[ $# -gt 0 ]]; do
    case "$1" in
    --deployable) deployable="${2:?--deployable COPPER}"; shift 2 ;;
    --share) share="${2:?--share FRACTION}"; shift 2 ;;
    --out) out="${2:?--out DIR}"; shift 2 ;;
    *) file="$1"; shift ;;
    esac
  done
  [[ -n "$file" && -f "$file" ]] || die "usage: values FILE.tsv [--deployable COPPER] [--share FRACTION] [--out DIR]"
  [[ "$deployable" == nil || "$deployable" =~ ^[0-9]+$ ]] || die "--deployable must be whole copper"
  [[ "$share" == nil || "$share" =~ ^0?\.[0-9]+$|^1$ ]] || die "--share must be a fraction"

  mkdir -p "$out"
  awk -F'\t' -v now="$(date +%s)" -v deployable="$deployable" -v share="$share" '
    function fail(msg) { print "line " NR ": " msg > "/dev/stderr"; bad = 1; exit 1 }
    function open_chunk(h) { print "add(" h ", {"; open = 1; inchunk = 0; chunkhouse = h }
    function close_chunk() { if (open) print "})"; open = 0 }
    BEGIN {
      print "-- Generated by `nix run .#wow-addons -- values` (packages/wow-addons)."
      print "AUCTIONATOR_NEUTRAL_HOUSE_VALUES = {"
      print "  generated = " now ","
      print "  share = " share ","
      print "  deployable = " deployable ","
      print "  items = {[110] = {}, [116] = {}},"
      print "}"
      print "local items = AUCTIONATOR_NEUTRAL_HOUSE_VALUES.items"
      print "local function add(house, t) for k, v in pairs(t) do items[house][k] = v end end"
      print "local function run(f) f() end"
    }
    /^#/ || /^[[:space:]]*$/ { next }
    {
      if (NF != 9) fail("want 9 tab-separated fields, got " NF)
      if ($1 !~ /^(110|116)$/ || $8 !~ /^(110|116)$/) fail("the scan and sell houses must be 110 or 116")
      if ($4 !~ /^[0-9]+$/ || $6 !~ /^[0-9]+$/ || $7 !~ /^[0-9]+$/ || $9 !~ /^-?[0-9]+$/) fail("id, cap, list and expected must be whole numbers")
      if ($6 == 0 || $7 == 0) fail("cap and list must be above 0")
      if ($2 == "" || $2 ~ /["\\]/ || $5 == "" || $5 ~ /["\\^]/) fail("keys and names must be set and can'"'"'t hold \" or \\")
      if ($3 !~ /^[0-9]+(:[0-9]+)?$/) fail("the key must be <id> or <id>:<bonus>")
      if (open && ($1 != chunkhouse || inchunk >= 1000)) close_chunk()
      if (!open) open_chunk($1)
      printf "  [\"%s\"] = {id = %d, key = \"%s\", name = \"%s\", cap = %d, list = %d, sell = %d, expected = %d},\n", $2, $4, $3, $5, $6, $7, $8, $9
      inchunk++; n++
    }
    END {
      if (bad) exit 1
      close_chunk()
    }' "$file" > "$out/Values.lua.new" || { rm -f "$out/Values.lua.new"; die "bargain table not written"; }
  # each chunk in its own function (its own constant table)
  sed -i 's/^add(\(11[06]\), {$/run(function() add(\1, {/; s/^})$/}) end)/' "$out/Values.lua.new"
  mv "$out/Values.lua.new" "$out/Values.lua"
  if [[ ! -f "$out/$values_addon.toc" ]]; then
    printf '%s\n' "## Interface: 16001" "## Title: Auctionator Neutral House Values" \
      "## Notes: The homelab's bargain table: the most worth paying for each gear key, which AuctionatorNeutralHouse compares with every full scan" \
      "" "Values.lua" > "$out/$values_addon.toc"
  fi
  echo "wrote $out/Values.lua ($(grep -c '^  \["' "$out/Values.lua") keys)"
  if running; then echo "WoW is running: /reload to use it"; fi
}

# The gear price network as a data addon, for Estimate.lua's tooltip line:
# FILE is the gear model's addon_net.lua (packages/wow-ah/gear-model,
# nn/addonnet.py). It is installed only when our PriceNet.lua gives what torch
# gave on the network's own test vectors, and only when it changed.
pricenet_addon="AuctionatorNeutralHouse_PriceNet"

price_net_check() {
  lua - "$share/$companion/PriceNet.lua" "$1" <<'LUA'
local ns = assert(loadfile(arg[1]))(nil, {})
dofile(arg[2])
local net = AUCTIONATOR_NEUTRAL_HOUSE_PRICENET
local ok, worst = ns.PriceNetCheck(net)
if not ok then
  io.stderr:write("the network fails its test vectors (worst difference " .. worst .. ")\n")
  os.exit(1)
end
local r = net.report or {}
print(string.format("%d test vectors pass (worst difference %.2g); trained on %s variants, held-out items |log error| %s vs the teacher, %s vs their own sales",
  #net.tests, worst, tostring(r.rows), tostring(r.val_log_err), tostring(r.sale_log_err)))
LUA
}

price_net() {
  local out="$addons/$pricenet_addon" file=""
  case "${1:-}" in
  status)
    local f="${2:-$out}/Net.lua" gen
    [[ -f "$f" ]] || { echo "no price network at $f"; return; }
    gen=$(sed -n 's/^  generated = \([0-9]*\),$/\1/p' "$f")
    echo "price network: made $(( ($(date +%s) - gen) / 60 )) min ago; $(price_net_check "$f")"
    return ;;
  clear)
    rm -rf "${2:-$out}"
    echo "removed the price network; /reload to drop the Estimate line"
    return ;;
  esac
  while [[ $# -gt 0 ]]; do
    case "$1" in
    --out) out="${2:?--out DIR}"; shift 2 ;;
    *) file="$1"; shift ;;
    esac
  done
  [[ -n "$file" && -f "$file" ]] || die "usage: price-net FILE [--out DIR]"
  if [[ -f "$out/Net.lua" ]] && cmp -s "$file" "$out/Net.lua"; then
    echo "unchanged"
    return
  fi
  price_net_check "$file" || die "price network not installed"
  mkdir -p "$out"
  cp "$file" "$out/Net.lua.new"
  mv "$out/Net.lua.new" "$out/Net.lua"
  if [[ ! -f "$out/$pricenet_addon.toc" ]]; then
    printf '%s\n' "## Interface: 16001" "## Title: Auctionator Neutral House PriceNet" \
      "## Notes: The homelab's gear price network, which AuctionatorNeutralHouse runs for its Estimate tooltip line" \
      "" "Net.lua" > "$out/$pricenet_addon.toc"
  fi
  echo "wrote $out/Net.lua"
  if running; then echo "WoW is running: /reload to use it"; fi
}

# bargains [FILE]: the bargain lists Bargains.lua saved (after a /reload or
# logout), one JSON line per list: name, created (unix time), house (scanned
# and bought on), items [{id, key, name, cap, list, sell, price}].
bargains() {
  local sv="${1:-}"
  if [[ -z "$sv" ]]; then
    sv=$(find "$wow/WTF/Account" -path '*/SavedVariables/AuctionatorNeutralHouse.lua' -not -path '*/WTF/Account/*/*/*/SavedVariables/*' | head -1)
  fi
  [[ -n "$sv" && -f "$sv" ]] || die "no AuctionatorNeutralHouse saved variables found"
  lua - "$sv" <<'LUA'
    dofile(arg[1])
    local b = AUCTIONATOR_NEUTRAL_HOUSE_BARGAINS
    if type(b) ~= "table" or type(b.lists) ~= "table" then
      io.stderr:write("no bargain lists saved yet\n")
      os.exit(1)
    end
    local function str(s)
      if s == nil then return "null" end
      return '"' .. tostring(s):gsub('[%c"\\]', function(c)
        if c == '"' then return '\\"' elseif c == "\\" then return "\\\\" end
        return string.format("\\u%04x", c:byte())
      end) .. '"'
    end
    local function num(n) return type(n) == "number" and string.format("%d", n) or "null" end
    for _, l in ipairs(b.lists) do
      local items = {}
      for _, it in ipairs(l.items or {}) do
        items[#items + 1] = string.format('{"id":%s,"key":%s,"name":%s,"cap":%s,"list":%s,"sell":%s,"price":%s}',
          num(it.id), str(it.key), str(it.name), num(it.cap), num(it.list), num(it.sell), num(it.price))
      end
      print(string.format('{"name":%s,"created":%s,"house":%s,"items":[%s]}', str(l.name), num(l.created),
        num(l.house), table.concat(items, ",")))
    end
LUA
}

# scans [FILE]: the whole-house scans Bargains.lua recorded (after a /reload
# or logout), one JSON line per scan, oldest first: time (unix), house,
# character (GetUnitName, as Journalator names it).
scans() {
  local sv="${1:-}"
  if [[ -z "$sv" ]]; then
    sv=$(find "$wow/WTF/Account" -path '*/SavedVariables/AuctionatorNeutralHouse.lua' -not -path '*/WTF/Account/*/*/*/SavedVariables/*' | head -1)
  fi
  [[ -n "$sv" && -f "$sv" ]] || die "no AuctionatorNeutralHouse saved variables found"
  lua - "$sv" <<'LUA'
    dofile(arg[1])
    local b = AUCTIONATOR_NEUTRAL_HOUSE_BARGAINS
    if type(b) ~= "table" or type(b.scans) ~= "table" then
      os.exit(0)
    end
    local function str(s)
      if s == nil then return "null" end
      return '"' .. tostring(s):gsub('[%c"\\]', function(c)
        if c == '"' then return '\\"' elseif c == "\\" then return "\\\\" end
        return string.format("\\u%04x", c:byte())
      end) .. '"'
    end
    local function num(n) return type(n) == "number" and string.format("%d", n) or "null" end
    for _, sc in ipairs(b.scans) do
      print(string.format('{"time":%s,"house":%s,"character":%s}', num(sc.time), num(sc.house), str(sc.character)))
    end
LUA
}

# What ItemData.lua has recorded, from the account's saved variables (written
# on /reload or logout).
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
    print("full scan: " .. (d.scannedBuild == d.build and "read on this build" or "not read on this build yet"))
    if d.missing then
      print(string.format("missing at %s: %d of %d listed items without data (%d could not be loaded)",
        os.date("%F %T", d.missing.at), d.missing.count, d.missing.total, d.missing.failed or 0))
    end
LUA
}

# item-data export DIR [FILE]: the recorded items and gear variants as
# Parquet, for packages/wow-ah/gear-model.
#   items.parquet     item_id, name, sell (copper), ilvl, req, quality, class,
#                     subclass, equip, bind, stack, seen, build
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
        .. '"subclass":%s,"equip":%s,"bind":%s,"stack":%s,"seen":%s,"build":%s}\n', id, str(it.name), num(it.sell),
        num(it.ilvl), num(it.req), num(it.quality), num(it.class), num(it.subclass), str(it.equip),
        num(it.bind), num(it.stack), num(it.seen), build))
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
                 bind::INTEGER AS bind, stack::INTEGER AS stack, to_timestamp(seen) AS seen, build
          FROM read_json('$tmp/items.jsonl', format = 'newline_delimited',
               columns = {item_id: 'INTEGER', name: 'VARCHAR', sell: 'BIGINT', ilvl: 'INTEGER', req: 'INTEGER',
                          quality: 'INTEGER', class: 'INTEGER', subclass: 'INTEGER', equip: 'VARCHAR',
                          bind: 'INTEGER', stack: 'INTEGER', seen: 'DOUBLE', build: 'VARCHAR'})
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
      "posted", "days_left", "cod", "gold", "mail_money", "mail_cod", "mail_letters", "mail_letters_total", "mail_updated", "slots", "stack_size", "bag_slots", "bag_free",
      "updated"}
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
          bound = it.bound, updated = updated, slots = it.slots, stack_size = it.stack}
        for k, v in pairs(base) do r[k] = v end
        for k, v in pairs(extra or {}) do r[k] = v end
        emit(r)
      end
      local gold, mail = c.gold or {}, c.mail or {}
      emit({character = name, faction = c.faction, location = "gold", gold = gold.copper,
        mail_money = mail.money, mail_cod = mail.cod, mail_letters = mail.letters, mail_letters_total = mail.lettersTotal, mail_updated = mail.updated,
        bag_slots = type(c.bags) == "table" and c.bags.slots or nil, bag_free = type(c.bags) == "table" and c.bags.free or nil,
        updated = gold.updated})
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
          emit({character = name, faction = c.faction, location = "auction_house", house = HOUSE[key], updated = l.updated})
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

# post-log [FILE]: Advice.lua's log of auctions posted with a post-time
# price (AUCTIONATOR_NEUTRAL_HOUSE_POSTLOG) as JSON lines, oldest first: one
# post each, with the price suggested, the price posted, the model's p and
# expected profit at each, and the live asks seen. Nothing when none is
# logged yet.
post_log() {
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
    local log = AUCTIONATOR_NEUTRAL_HOUSE_POSTLOG
    if type(log) ~= "table" or type(log.posts) ~= "table" then return end
    local FIELDS = {"t", "character", "item", "suffix", "house", "hours", "qty", "posted", "posted_p", "posted_net",
      "posted_ev", "posted_ahead", "advice", "cost", "deposit", "suggested", "suggested_p", "suggested_ev",
      "free", "free_p", "free_ev"}
    local function json(v)
      if v == nil then return "null"
      elseif type(v) == "number" then return string.format("%.14g", v)
      end
      return '"' .. tostring(v):gsub('[%c"\\]', function(c)
        if c == '"' then return '\\"' elseif c == "\\" then return "\\\\" end
        return string.format("\\u%04x", c:byte())
      end) .. '"'
    end
    local posts = {}
    for _, r in ipairs(log.posts) do
      if type(r) == "table" then posts[#posts + 1] = r end
    end
    table.sort(posts, function(a, b) return (a.t or 0) < (b.t or 0) end)
    for _, r in ipairs(posts) do
      local parts = {}
      for i, f in ipairs(FIELDS) do parts[i] = '"' .. f .. '":' .. json(r[f]) end
      local asks = {}
      for i, a in ipairs(type(r.asks) == "table" and r.asks or {}) do asks[i] = json(a) end
      parts[#parts + 1] = '"asks":[' .. table.concat(asks, ",") .. "]"
      print("{" .. table.concat(parts, ",") .. "}")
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
advice) advice "$@" ;;
values) values "$@" ;;
price-net) price_net "$@" ;;
bargains) bargains "$@" ;;
scans) scans "$@" ;;
holdings) holdings "$@" ;;
post-log) post_log "$@" ;;
item-data)
  case "${1:-}" in
  export) shift; item_data_export "$@" ;;
  status) shift; item_data "$@" ;;
  *) item_data "$@" ;;
  esac ;;
*) sed -n 's/^#   /  /p' "$0" >&2
   die "usage: wow-addons COMMAND" ;;
esac
