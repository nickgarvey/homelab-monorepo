# factory outputs: the check that the factory definition in this directory
# is valid, so a broken one cannot land. Imported by the root flake.nix.
{ self, nixpkgs, ... }:
let
  system = "x86_64-linux";
  pkgs = nixpkgs.legacyPackages.${system};
  # Runner images must name one of these.
  knownPackages = pkgs.writeText "factory-known-packages.json"
    (builtins.toJSON (builtins.attrNames self.packages.${system}));
in
{
  checks.${system}.factory-definition = pkgs.runCommand "factory-definition" { } ''
    ${pkgs.lib.getExe self.packages.${system}.factory} validate \
      --known-packages ${knownPackages} ${./.}
    touch $out
  '';
}
