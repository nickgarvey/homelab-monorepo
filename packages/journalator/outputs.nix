# journalator: reads WoW addons' SavedVariables (Journalator's compressed log
# archives and per-item statistics, Auctionator's price scans, posting history
# and vendor prices, our AuctionatorNeutralHouse item data) and prints them as
# JSON lines, a summary, or a ledger of lots by trading method. Imported by
# packages/outputs.nix.
{ nixpkgs, system }:
let
  pkgs = import nixpkgs { inherit system; };
  inherit (pkgs) lib;
in
{
  # buildGoModule runs `go test` here, against the fixtures in testdata/.
  package = pkgs.buildGoModule {
    pname = "journalator";
    version = "0.1.0";
    src = lib.fileset.toSource {
      root = ./.;
      fileset = lib.fileset.unions [
        ./go.mod
        (lib.fileset.fileFilter (f: f.hasExt "go") ./.)
        ./testdata
      ];
    };
    vendorHash = null; # no external deps
    env.CGO_ENABLED = "0";
    ldflags = [ "-s" "-w" ];
    meta.mainProgram = "journalator";
  };
}
