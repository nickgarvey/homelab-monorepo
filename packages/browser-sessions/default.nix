# The browser-sessions Go module: the MCP server that runs browser sessions
# (ephemeral Incus VMs on lydia exiting through per-session Linodes, ait epic
# nix-8nhR0), and list-tools, which the build uses to record the session VM's
# MCP tools. buildGoModule runs `go test ./...`. Built by ./outputs.nix.
{ buildGoModule }:
buildGoModule {
  pname = "browser-sessions";
  version = "0.1.0";
  src = ./.;
  vendorHash = "sha256-q7RF2g7DUe69l96DVRJ4uIbOvw+idVQQ+ascka9Cwmw=";
  env.CGO_ENABLED = "0";
  meta.mainProgram = "browser-sessions";
}
