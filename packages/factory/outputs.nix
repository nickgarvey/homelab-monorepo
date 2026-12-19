# The software factory's Go module: the factory-definition command, which
# validates and resolves the factory's Open Factory Spec tree (factory/).
# buildGoModule runs `go test ./...`, so the tests gate the build. Imported by
# packages/outputs.nix.
{ nixpkgs, system }:
let
  pkgs = import nixpkgs { inherit system; };
in
{
  package = pkgs.buildGoModule {
    pname = "factory";
    version = "0.1.0";
    src = ./.;
    vendorHash = "sha256-i/+60LvUU5iRwgmSeOYq32FMM9+5jHM4zXg+bMDDphU=";
    env.CGO_ENABLED = "0";
    nativeCheckInputs = [ pkgs.git ];
    meta.mainProgram = "factory-definition";
  };
}
