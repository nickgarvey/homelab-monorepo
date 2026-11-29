# The wow-ah Go module (WoW Forever auction collector and the shared
# Battle.net rate limiter). Imported by packages/outputs.nix.
{ nixpkgs, system }:
let
  pkgs = import nixpkgs { inherit system; };
in
{
  package = pkgs.callPackage ./. { };
}
