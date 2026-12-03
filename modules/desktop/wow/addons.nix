# World of Warcraft: Forever on talos: home-manager installs the addons pinned in ./addons.json, and our AuctionatorNeutralHouse, into the game's AddOns folder.
#
# Everything for WoW on this host lives in this directory:
#   addons.nix      this module: the pinned addons and our addon
#   addons.json     the lock: one entry per zip (CurseForge, or a URL for an
#                   addon not on CurseForge), edited with `wow-addon-pin`
#                   (./pin.bash, installed here)
#   addon-data.nix  the hourly timer that writes the collector-price data addon
#
# Each managed addon folder is a symlink into the Nix store. The data addons
# written at runtime (AuctionatorNeutralHouse_Data and _BuyList) stay plain
# folders, and the game's saved variables (WTF/) are never touched.
#
# To remove all of it: delete this directory and its import in
# hosts/talos/configuration.nix, then deploy talos. home-manager removes the
# addon links; the runtime data addons and WTF/ stay until deleted by hand.
{ lib, pkgs, ... }:
let
  lock = lib.importJSON ./addons.json;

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

  wow-addon-pin = pkgs.writeShellApplication {
    name = "wow-addon-pin";
    runtimeInputs = with pkgs; [ coreutils curl gnugrep jq unzip util-linux git ];
    text = builtins.readFile ./pin.bash;
  };
in
{
  imports = [ ./addon-data.nix ];

  assertions = [
    {
      assertion = lib.length folders == lib.length (lib.unique folders);
      message = "modules/desktop/wow/addons.json: two entries install the same addon folder";
    }
    {
      assertion = !lib.any (f: lib.elem f [ "AuctionatorNeutralHouse_Data" "AuctionatorNeutralHouse_BuyList" ]) folders;
      message = "modules/desktop/wow: AuctionatorNeutralHouse_Data and _BuyList are written at runtime and must not be managed";
    }
  ];

  environment.systemPackages = [ wow-addon-pin ];

  home-manager.users.ngarvey.home.file = lib.listToAttrs (map
    (a: lib.nameValuePair "${addonsDir}/${a.folder}" { inherit (a) source; })
    managed);
}
