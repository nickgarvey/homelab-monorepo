# pi-box-create (cmd/pi-box-create), the step of pi-box that creates a
# sandbox through the OpenShell SDK, from the agents Go module. default.nix
# leaves cmd/pi-box-create out, so changing it does not change agents-worker's
# store path or image tag. It vendors one more SDK package (the CLI-config
# reader) than default.nix, hence its own vendorHash. Built by
# agents/outputs.nix as part of pi-box.
{ buildGoModule }:
buildGoModule {
  pname = "pi-box-create";
  version = "0.1.0";
  src = ./.;
  vendorHash = "sha256-eK9d8tUgAOBDErDATaf0uQxBCsL9/1QY+BfDcus2HPo=";
  subPackages = [ "cmd/pi-box-create" ];
  ldflags = [ "-s" "-w" ];
  env.CGO_ENABLED = "0";

  meta.mainProgram = "pi-box-create";
}
