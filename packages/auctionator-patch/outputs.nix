# auctionator-patch: applies, reverts or checks patches/auctionator-neutral-house.patch
# on the Auctionator addon installed on talos (`nix run .#auctionator-patch -- status`).
# Imported by packages/outputs.nix.
{ nixpkgs, system }:
let
  pkgs = import nixpkgs { inherit system; };
in
{
  package = pkgs.writeShellApplication {
    name = "auctionator-patch";
    runtimeInputs = with pkgs; [ coreutils gnugrep gnused gnupatch procps ];
    runtimeEnv.AUCTIONATOR_PATCH = "${../../patches/auctionator-neutral-house.patch}";
    text = builtins.readFile ./auctionator-patch.bash;
  };
}
