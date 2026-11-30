# wow-addons: snapshots of talos's WoW Forever addons, our AuctionatorNeutralHouse
# addon, and its compatibility check against an Auctionator version
# (`nix run .#wow-addons -- check`). Imported by packages/outputs.nix.
{ nixpkgs, system }:
let
  pkgs = import nixpkgs { inherit system; };
  inherit (pkgs) lib;

  # The addon and the tests, as installed and run.
  share = lib.fileset.toSource {
    root = ./.;
    fileset = lib.fileset.unions [
      ./AuctionatorNeutralHouse
      ./compat-test.lua
      ./unit-test.lua
    ];
  };
in
{
  package = pkgs.writeShellApplication {
    name = "wow-addons";
    runtimeInputs = with pkgs; [ coreutils diffutils findutils gnugrep gnused procps lua5_1 ];
    runtimeEnv.WOW_ADDONS_SHARE = "${share}";
    text = builtins.readFile ./wow-addons.bash;
  };

  # Our addon against fake Auctionator mixins; compat-test.lua needs
  # Auctionator's own code, which isn't in the repo, so `check` runs it on talos.
  tests = pkgs.runCommand "wow-addons-tests" { nativeBuildInputs = [ pkgs.lua5_1 ]; } ''
    lua ${share}/unit-test.lua ${share}/AuctionatorNeutralHouse/NeutralHouse.lua
    lua ${share}/unit-test.lua ${share}/AuctionatorNeutralHouse/NeutralHouse.lua missing
    luac -p ${share}/AuctionatorNeutralHouse/NeutralHouse.lua ${share}/compat-test.lua
    touch $out
  '';
}
