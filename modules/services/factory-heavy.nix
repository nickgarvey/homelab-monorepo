# Runs the factory's heavy-runner worker (packages/factory, cmd/factory-heavy): a Temporal worker on the factory-heavy queue that runs one stage at a time in this host's MicroVM, with the key proxy that gives the VM litellm without a key (ait nix-eWI6l.3.4).
#
# Its identity is the SPIRE agent's SVID for this unit,
# spiffe://home.garvey.sh/host/<host>/factory-heavy (selector
# systemd:id:factory-heavy.service in k8s/manifests/spire/host-entries.yaml):
# the X.509-SVID for Temporal (k8s/manifests/temporal/authz-configmap.yaml),
# the JWT-SVID for agent-token, which answers with the factory-implementer
# litellm key (k8s/manifests/agents/agent-token-configmap.yaml). The worker
# holds that key in memory only; its key proxy on the tap's host address adds
# it to the VM's requests. There is no stored credential.
#
# For each stage it writes the job to /var/lib/factory-heavy/vm/in and starts
# factory-heavy-vm.service (modules/microvm/factory-heavy.nix), stopping it at
# the stage's time limit; a polkit rule lets it start and stop that unit and no
# other. Results are kept in /var/lib/factory-heavy/results, pi's sessions in
# /var/lib/factory-heavy/sessions, and its git cache in repo.git.
{ config, lib, pkgs, inputs, ... }:

let
  factory = inputs.self.packages.${pkgs.stdenv.hostPlatform.system}.factory;
  state = "/var/lib/factory-heavy";
in
{
  assertions = [
    {
      assertion = config.services.spire.agent.enable;
      message = "factory-heavy.nix needs modules/services/spire-agent.nix.";
    }
    {
      assertion = config.systemd.services ? factory-heavy-vm;
      message = "factory-heavy.nix needs modules/microvm/factory-heavy.nix.";
    }
  ];

  users.users.factory-heavy = {
    isSystemUser = true;
    group = "factory-heavy";
    home = state;
  };
  users.groups.factory-heavy = { };

  # The VM's shares must exist before it boots; out/ is made afresh by the
  # VM unit, as root.
  systemd.tmpfiles.rules = [
    "d ${state}/vm 0750 factory-heavy factory-heavy -"
    "d ${state}/vm/in 0755 factory-heavy factory-heavy -"
  ];

  systemd.services.factory-heavy = {
    description = "Factory heavy-runner worker: stages in the MicroVM";
    wantedBy = [ "multi-user.target" ];
    wants = [ "network-online.target" "spire-agent.service" ];
    after = [ "network-online.target" "spire-agent.service" ];
    serviceConfig = {
      ExecStart = lib.escapeShellArgs [
        (lib.getExe' factory "factory-heavy") "worker"
        "--spire-socket" "unix://${config.services.spire.agent.settings.agent.socket_path}"
        "--systemctl" "${config.systemd.package}/bin/systemctl"
        "--unit" "factory-heavy-vm.service"
        "--git" (lib.getExe pkgs.git)
        "--state" state
        "--in" "${state}/vm/in"
        "--out" "${state}/vm/out"
      ];
      User = "factory-heavy";
      Group = "factory-heavy";
      StateDirectory = "factory-heavy";
      StateDirectoryMode = "0750";
      Restart = "always";
      RestartSec = 30;
      NoNewPrivileges = true;
      PrivateTmp = true;
      ProtectHome = true;
      ProtectSystem = "strict";
    };
  };

  # The worker may start and stop one boot of the VM, and nothing else.
  security.polkit.enable = true;
  security.polkit.extraConfig = ''
    polkit.addRule(function(action, subject) {
      if (action.id == "org.freedesktop.systemd1.manage-units" &&
          action.lookup("unit") == "factory-heavy-vm.service" &&
          (action.lookup("verb") == "start" || action.lookup("verb") == "stop") &&
          subject.user == "factory-heavy") {
        return polkit.Result.YES;
      }
    });
  '';
}
