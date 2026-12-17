# The wow-corpus Go module (ait epic nix-vuUmz): the WowCorpusUpdate Temporal
# worker and the CLI that runs its stages by hand. buildGoModule runs
# `go test ./...`, so the tests, which fake wago.tools, the forum, Warcraft
# Tavern and Temporal, gate the build. Built by ./outputs.nix.
{ buildGoModule }:
buildGoModule {
  pname = "wow-corpus";
  version = "0.1.0";
  src = ./.;
  vendorHash = "sha256-91joufj5+gaxv4UAyjbTA1VI+jPhgcvaQvbifXNezCk=";
  env.CGO_ENABLED = "0";
  meta.mainProgram = "wow-corpus";
}
