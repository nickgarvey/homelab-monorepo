# jwt-svid-proxy: a local plain-HTTP forwarder that adds this workload's
# JWT-SVID (from the SPIRE agent) to every request to one HTTPS upstream.
# buildGoModule runs `go test ./...`, so the tests gate the build. Built by
# modules/services/vector-agent.nix, which runs it in front of VictoriaLogs.
{ buildGoModule }:
buildGoModule {
  pname = "jwt-svid-proxy";
  version = "0.1.0";
  src = ./.;
  vendorHash = "sha256-s9n73TMPTMzNmoaauu2dqpX5u/fmZjHMxWPJXQqvlXM=";
  env.CGO_ENABLED = "0";
  meta.mainProgram = "jwt-svid-proxy";
}
