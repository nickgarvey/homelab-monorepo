# World of Warcraft: Forever on talos: home-manager installs the addons pinned in ./addons.json, and our AuctionatorNeutralHouse, into the game's AddOns folder.
#
# Everything for WoW on this host lives in this directory:
#   addons.nix      this module: the pinned addons and our addon
#   addons.json     the lock: one entry per zip (CurseForge, a GitHub release,
#                   or a fixed URL), edited with `wow-addon-pin`
#                   (./pin.nix, ./pin.bash; installed here)
#   outputs.nix     the update-wow-addons app: flake-bot's WowAddonUpdate runs it
#                   on dev daily and lands the re-pinned addons.json there
#   addon-data.nix  the hourly timer that writes the collector-price data addon
#   advice.nix      the hourly timer that writes the advice data addon (bag
#                   rings, tooltips and the post check, from wow-trade advice)
#   bargain-table.nix  the hourly timer that writes the bargain table data
#                   addon (wow-trade values), which the addon checks scans with,
#                   and installs the gear price network addon (wow-addons
#                   price-net) behind the Estimate tooltip line
#   auto-plan.nix   writes the trading plan after each game save that follows
#                   a new scan of 110 by the bank alt (wow-trade autoplan)
#   books.nix       the hourly timer that uploads the bank alt's Beancount
#                   ledger for the wow-books statements (wow-trade books)
#
# Each managed addon folder is a symlink into the Nix store. The data addons
# written at runtime (AuctionatorNeutralHouse_Data, _BuyList, _Advice, _Values and _PriceNet) stay plain
# folders, and the game's saved variables (WTF/) are never touched.
#
# To remove all of it: delete this directory, its import in
# hosts/talos/configuration.nix and its outputs.nix line in flake.nix, then
# deploy talos. home-manager removes the addon links; the runtime data addons
# and WTF/ stay until deleted by hand.
{ config, lib, pkgs, inputs, ... }:
let
  lock = lib.importJSON ./addons.json;

  # Questie refuses to start without a QuestieDB that provides the contract
  # its TOC names; wow-addon-pin records both sides.
  questiedbContracts = lib.filter (r: r != null) (map (e: e.questiedbContract or null) (lib.attrValues lock));
  unmetContracts = lib.filterAttrs
    (_: e: e ? requiresQuestiedbContract && !lib.any
      (r: e.requiresQuestiedbContract >= lib.elemAt r 0 && e.requiresQuestiedbContract <= lib.elemAt r 1)
      questiedbContracts)
    lock;

  addonsDir = ".local/share/Steam/steamapps/compatdata/2762441279/pfx/drive_c/Program Files (x86)/World of Warcraft/_forever_/Interface/AddOns";

  # One pinned zip, with only its installed folders unpacked. The build fails
  # if the zip has an entry outside a top-level folder, or other top-level
  # folders than the lock's zipFolders (which must include every installed one).
  unpack = name: e:
    assert lib.assertMsg (lib.all (f: lib.elem f e.zipFolders) e.folders)
      "modules/desktop/wow/addons.json: ${name} installs folders its zip doesn't have";
    pkgs.runCommandLocal "wow-addon-${name}"
      {
        src = pkgs.fetchurl { inherit (e) url hash; };
        nativeBuildInputs = [ pkgs.unzip ];
        zipFolders = lib.concatStringsSep " " (lib.sort lib.lessThan e.zipFolders);
        folders = e.folders;
      } ''
      export LC_ALL=C
      bad=$(unzip -Z1 "$src" | grep -E '^/|(^|/)\.\.(/|$)|^[^/]+$' || true)
      if [ -n "$bad" ]; then
        echo "${name}: entries outside a top-level folder:"; echo "$bad"; exit 1
      fi
      found=$(unzip -Z1 "$src" | cut -d/ -f1 | sort -u | paste -sd' ')
      if [ "$found" != "$zipFolders" ]; then
        echo "${name}: the zip has folders: $found"; echo "addons.json zipFolders: $zipFolders"; exit 1
      fi
      mkdir "$out"
      for f in $folders; do
        unzip -q "$src" "$f/*" -d "$out"
      done
    '';

  pinned = lib.concatLists (lib.mapAttrsToList
    (name: e: map (folder: { inherit folder; source = "${unpack name e}/${folder}"; }) e.folders)
    lock);

  ours = [{ folder = "AuctionatorNeutralHouse"; source = ../../../packages/wow-addons/AuctionatorNeutralHouse; }];

  managed = pinned ++ ours;
  folders = map (a: a.folder) managed;

  wow-addon-pin = import ./pin.nix {
    inherit pkgs;
    nix = config.nix.package;
    wow-addons = inputs.self.packages.${pkgs.stdenv.hostPlatform.system}.wow-addons;
  };
in
{
  imports = [ ./addon-data.nix ./advice.nix ./auto-plan.nix ./bargain-table.nix ./books.nix ];

  assertions = [
    {
      # 2026-12-22 UTC: the Selling tab trace in AuctionatorNeutralHouse's
      # Advice.lua (AUCTIONATOR_NEUTRAL_HOUSE_SELLTRACE) is temporary.
      assertion = lib.max inputs.self.lastModified inputs.nixpkgs.lastModified < 1797897600;
      message = "modules/desktop/wow: the Selling tab trace (Trace, AUCTIONATOR_NEUTRAL_HOUSE_SELLTRACE in packages/wow-addons/AuctionatorNeutralHouse/Advice.lua and its .toc) is past its 2026-12-22 deadline; remove it, or extend the deadline deliberately.";
    }
    {
      assertion = lib.length folders == lib.length (lib.unique folders);
      message = "modules/desktop/wow/addons.json: two entries install the same addon folder";
    }
    {
      assertion = !lib.any (f: lib.elem f [ "AuctionatorNeutralHouse_Data" "AuctionatorNeutralHouse_BuyList" "AuctionatorNeutralHouse_Advice" "AuctionatorNeutralHouse_Values" "AuctionatorNeutralHouse_PriceNet" ]) folders;
      message = "modules/desktop/wow: AuctionatorNeutralHouse_Data, _BuyList, _Advice, _Values and _PriceNet are written at runtime and must not be managed";
    }
    {
      assertion = unmetContracts == { };
      message = "modules/desktop/wow/addons.json: no pinned QuestieDB provides the contract that "
        + lib.concatStringsSep ", " (lib.mapAttrsToList (n: e: "${n} needs (${toString e.requiresQuestiedbContract})") unmetContracts)
        + "; QuestieDB provides " + lib.concatMapStringsSep ", " (r: "${toString (lib.elemAt r 0)}-${toString (lib.elemAt r 1)}") questiedbContracts;
    }
  ];

  environment.systemPackages = [ wow-addon-pin ];

  home-manager.users.ngarvey.home.file = lib.listToAttrs (map
    (a: lib.nameValuePair "${addonsDir}/${a.folder}" { inherit (a) source; })
    managed);
}
