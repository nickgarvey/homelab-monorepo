# The software factory's Go module: factory-definition, which validates and
# resolves the factory's Open Factory Spec tree (factory/); harness, the
# contract with the agent both runners use (prompt, pi command line,
# outcome.json, usage); lightrunner, the light runner's sandboxes on the
# OpenShell gateway and its stage execution; and factory-heavy, the heavy
# runner (modules/services/factory-heavy.nix,
# modules/microvm/factory-heavy.nix).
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
    vendorHash = "sha256-G1rRNHKtRsWR34lA84Xq+hTx348ounapGmr2yxUGNqI=";
    env.CGO_ENABLED = "0";
    nativeCheckInputs = [ pkgs.git ];
    meta.mainProgram = "factory-definition";
  };
}
