# The wow-ah Go module: the WoW Forever auction collector, the MCP server and
# the HTTP API over its bucket, the WoW Forever MCP front end (over that API
# and the game data API), and the Battle.net rate limiter shared through
# Valkey (ait epics nix-kgIKT, nix-QXYA4). buildGoModule runs `go test ./...`;
# valkey-server is on PATH so the limiter's tests run against a real one.
# Built by ./outputs.nix.
{ buildGoModule, valkey }:
buildGoModule {
  pname = "wow-ah";
  version = "0.1.0";
  src = ./.;
  vendorHash = "sha256-vTgS+jYHshi4Glv1jzd5rz7F1DMh4X/zPXxUGkA17lg=";
  env.CGO_ENABLED = "0";
  nativeCheckInputs = [ valkey ];
  meta.mainProgram = "wow-ah-collector";
}
