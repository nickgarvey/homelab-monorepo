# The wow-gamedata Go module: keeps forever-db's WoW Forever game database in
# the RGW bucket wow-gamedata as raw releases and Parquet tables (ait epic
# nix-QXYA4). buildGoModule runs `go test ./...`. Built by ./outputs.nix.
{ buildGoModule }:
buildGoModule {
  pname = "wow-gamedata";
  version = "0.1.0";
  src = ./.;
  vendorHash = "sha256-shaeQyl65oMTuL+cXM4LtVockuCN0aK9FKZCT504yWQ=";
  env.CGO_ENABLED = "0";
  meta.mainProgram = "wow-gamedata";
}
