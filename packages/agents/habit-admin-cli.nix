# The habit-admin CLI (cmd/habit-admin), the habit-admin agent's way to the
# Matrix bridge's admin API, from the agents Go module, which default.nix
# leaves out. Its vendorHash is habit-cli.nix's (the whole source). Static
# (CGO_ENABLED=0), so it runs in any sandbox image. Built by
# agents/outputs.nix as habit-admin-cli.
{ buildGoModule, agents }:
buildGoModule {
  pname = "habit-admin-cli";
  version = "0.1.0";
  src = ./.;
  vendorHash = "sha256-eK9d8tUgAOBDErDATaf0uQxBCsL9/1QY+BfDcus2HPo=";
  subPackages = [ "cmd/habit-admin" ];
  ldflags = [ "-s" "-w" ];
  env.CGO_ENABLED = "0";

  meta.mainProgram = "habit-admin";
}
