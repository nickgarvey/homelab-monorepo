# The wow-addon-pin command (./pin.bash), shared by ./addons.nix (installed on talos) and ./outputs.nix (the update-wow-addons app flake-bot runs).
{ pkgs, nix, wow-addons }:
pkgs.writeShellApplication {
  name = "wow-addon-pin";
  runtimeInputs = with pkgs; [ coreutils curl gnugrep gnused jq unzip util-linux git nix ];
  # Auctionator is pinned only if it passes our addon's compatibility check.
  # WOW_ADDONS_CHECK, when set, overrides it (e.g. a worktree's wow-addons
  # holding a fix for a new Auctionator).
  runtimeEnv.WOW_ADDONS_CHECK_DEFAULT = pkgs.lib.getExe wow-addons;
  text = builtins.readFile ./pin.bash;
}
