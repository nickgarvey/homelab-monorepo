# wow-trade: the routine work of the WoW Forever trading system (sync, the
# freshness gate, the method portfolio, the wrong-house flags and the plan
# with its carry, recipe and gear screens), for the wow-trading skill.
# Runs duckdb on embedded SQL and reads journalator and wow-addons output, so
# those, the aws CLI, tar and zstd (the books' game save) and notify-send (the
# "plan written" notification) are on
# its PATH. Imported by packages/outputs.nix.
{ nixpkgs, system, journalator, wow-addons, gear-model }:
let
  pkgs = import nixpkgs { inherit system; };
  inherit (pkgs) lib;
in
{
  # buildGoModule runs `go test` here; with duckdb present the SQL test runs
  # carry.sql against small Parquet fixtures.
  package = pkgs.buildGoModule {
    pname = "wow-trade";
    version = "0.1.0";
    src = lib.fileset.toSource {
      root = ./.;
      fileset = lib.fileset.unions [
        ./go.mod
        ./sql
        (lib.fileset.fileFilter (f: f.hasExt "go") ./.)
      ];
    };
    vendorHash = null; # no external deps
    env.CGO_ENABLED = "0";
    ldflags = [ "-s" "-w" ];
    nativeBuildInputs = [ pkgs.makeWrapper ];
    nativeCheckInputs = [ pkgs.duckdb ];
    env.WOW_TRADE_NEED_DUCKDB = "1"; # the SQL test must run, not skip
    postFixup = ''
      wrapProgram $out/bin/wow-trade --prefix PATH : ${lib.makeBinPath [ pkgs.duckdb pkgs.awscli2 pkgs.gnutar pkgs.zstd pkgs.libnotify journalator wow-addons gear-model ]}
    '';
    meta.mainProgram = "wow-trade";
  };
}
