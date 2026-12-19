# The software factory's Go module: the factory-definition command, which
# validates and resolves the factory's Open Factory Spec tree (factory/), and
# lightrunner, the light runner's sandbox lifecycle on the OpenShell gateway.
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
    vendorHash = "sha256-lBAsmWw24+VejKsLzEfqzS8H7fkDcLvJRPyRc6UNYHo=";
    env.CGO_ENABLED = "0";
    nativeCheckInputs = [ pkgs.git ];
    meta.mainProgram = "factory-definition";
  };
}
