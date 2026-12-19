# The factory's heavy-runner MicroVM: one fresh boot per stage attempt, with the host's store read-only under a writable overlay, and a network that reaches only litellm (through the worker's key proxy) and the binary caches (ait nix-eWI6l.3.4).
#
# The worker (modules/services/factory-heavy.nix, packages/factory
# heavyrunner) writes a job to /var/lib/factory-heavy/vm/in (job.json,
# prompt.md, a git bundle of the run branch, pi's session from the worker's
# last stage) and starts factory-heavy-vm.service, which boots the VM and
# waits for it to power off. Inside, pi works on a clone of the bundle, and
# the VM leaves its transcript, outcome.json, pi's session and `git
# format-patch` files in /var/lib/factory-heavy/vm/out. The worker reads
# plain files there only; it never runs git in, or fetches from, anything
# the VM can write.
#
# What the VM shares with the host:
#   - /nix/store, read-only (virtiofs), under a writable overlay on a disk
#     image made afresh for every boot. The host's store database is loaded
#     at boot, so the VM's nix daemon sees what the host has built.
#   - vm/in read-only, vm/out writable.
# It holds no credential (decision D6). Its network is a tap to the host,
# with no route anywhere: on 10.232.0.1:4000 the worker's key proxy forwards
# the OpenAI API to litellm, adding the role's key; on 10.232.0.1:3129 an
# HTTPS proxy connects only to the binary caches, for the VM's nix. The
# host's firewall drops everything else from the tap and forwards nothing to
# or from it, so fixed-output builds in the VM cannot fetch from anywhere
# else either. A job may add substituters (a run's own cache, decision D4):
# its nix.conf includes /run/factory-heavy/nix.conf, written from the job at
# boot; the proxy still reaches only the hosts below.
{ config, lib, pkgs, inputs, ... }:

let
  name = "factory-heavy";
  tap = "vm-factory";
  hostIP = "10.232.0.1";
  guestIP = "10.232.0.2";
  state = "/var/lib/factory-heavy";
  jobIn = "${state}/vm/in";
  jobOut = "${state}/vm/out";
  # The worker's key proxy (modules/services/factory-heavy.nix) and the
  # cache proxy below.
  keyProxyPort = 4000;
  cacheProxyPort = 3129;
  # Hosts the VM's nix may reach through the cache proxy.
  caches = [ "cache.nixos.org" "cache.nixos-cuda.org" "celler.home.garvey.sh" ];
  heavyBin = lib.getExe' inputs.self.packages.${pkgs.stdenv.hostPlatform.system}.factory "factory-heavy";
  identity = [
    "GIT_AUTHOR_NAME=homelab-factory"
    "GIT_AUTHOR_EMAIL=factory@home.garvey.sh"
    "GIT_COMMITTER_NAME=homelab-factory"
    "GIT_COMMITTER_EMAIL=factory@home.garvey.sh"
  ];

  cacheProxyConfig = pkgs.writeText "factory-heavy-cache-proxy.conf" ''
    Port ${toString cacheProxyPort}
    Listen 0.0.0.0
    Allow ${guestIP}
    ConnectPort 443
    Filter "${pkgs.writeText "factory-heavy-cache-proxy-allow"
      (lib.concatMapStrings (h: "^${lib.escapeRegex h}$\n") caches)}"
    FilterType ere
    FilterURLs no
    FilterDefaultDeny yes
    DisableViaHeader yes
  '';
  ports = "${toString cacheProxyPort},${toString keyProxyPort}";
in
{
  # The host end of the tap. networkd configures it whenever microvm.nix
  # creates it, at each boot of the VM.
  systemd.network.networks."40-${tap}" = {
    matchConfig.Name = tap;
    address = [ "${hostIP}/30" ];
    networkConfig = {
      LinkLocalAddressing = "no";
      IPv6AcceptRA = false;
    };
  };

  # The binary caches for the VM's nix: CONNECT to port 443 of those hosts
  # only, for the VM only. It listens on every address because the tap's
  # exists only while the VM runs; the firewall opens the port on the tap
  # alone, and Allow admits the guest's address alone.
  systemd.services.factory-heavy-cache-proxy = {
    description = "HTTPS proxy to the binary caches for the factory's heavy-runner VM";
    after = [ "network.target" ];
    wantedBy = [ "multi-user.target" ];
    serviceConfig = {
      ExecStart = "${lib.getExe pkgs.tinyproxy} -d -c ${cacheProxyConfig}";
      DynamicUser = true;
      KillSignal = "SIGINT";
      Restart = "on-failure";
      NoNewPrivileges = true;
      ProtectSystem = "strict";
      ProtectHome = true;
      PrivateTmp = true;
    };
  };

  # From the tap: the two proxies, nothing else; and no forwarding at all
  # (wabbajack forwards IPv6 for garage, and FORWARD accepts by default).
  networking.firewall.interfaces.${tap}.allowedTCPPorts = [ cacheProxyPort keyProxyPort ];
  networking.firewall.extraCommands = ''
    for ipt in iptables ip6tables; do
      $ipt -D FORWARD -i ${tap} -j DROP 2>/dev/null || true
      $ipt -D FORWARD -o ${tap} -j DROP 2>/dev/null || true
      $ipt -I FORWARD -i ${tap} -j DROP
      $ipt -I FORWARD -o ${tap} -j DROP
    done
    iptables -D INPUT -i ${tap} -p tcp -m multiport ! --dports ${ports} -j DROP 2>/dev/null || true
    iptables -D INPUT -i ${tap} ! -p tcp -j DROP 2>/dev/null || true
    iptables -I INPUT -i ${tap} -p tcp -m multiport ! --dports ${ports} -j DROP
    iptables -I INPUT -i ${tap} ! -p tcp -j DROP
    ip6tables -D INPUT -i ${tap} -j DROP 2>/dev/null || true
    ip6tables -I INPUT -i ${tap} -j DROP
  '';
  networking.firewall.extraStopCommands = ''
    for ipt in iptables ip6tables; do
      $ipt -D FORWARD -i ${tap} -j DROP 2>/dev/null || true
      $ipt -D FORWARD -o ${tap} -j DROP 2>/dev/null || true
    done
    iptables -D INPUT -i ${tap} -p tcp -m multiport ! --dports ${ports} -j DROP 2>/dev/null || true
    iptables -D INPUT -i ${tap} ! -p tcp -j DROP 2>/dev/null || true
    ip6tables -D INPUT -i ${tap} -j DROP 2>/dev/null || true
  '';

  # One stage attempt: a fresh overlay disk and out/, the host's store
  # database for the guest, a boot, and the wait for the VM to power off.
  # The worker starts it, and stops it at the stage's time limit (polkit,
  # modules/services/factory-heavy.nix); `systemctl start` returns when it
  # has finished.
  systemd.services.factory-heavy-vm = {
    description = "Factory heavy runner: one boot of the ${name} MicroVM";
    serviceConfig = {
      Type = "oneshot";
      # A ceiling above any stage's; the worker stops it at the stage's
      # own limit.
      TimeoutStartSec = "12h 15min";
      ExecStart = lib.escapeShellArgs [
        heavyBin "host"
        "--systemctl" "${config.systemd.package}/bin/systemctl"
        "--nix-store" "${config.nix.package}/bin/nix-store"
        "--vm" name
        "--overlay" "/var/lib/microvms/${name}/nix-rw-store.img"
        "--in" jobIn
        "--out" jobOut
        "--in-owner" "factory-heavy"
      ];
      # Also when the worker stops it, or the start timeout kills the wait.
      ExecStopPost = "${config.systemd.package}/bin/systemctl stop microvm@${name}.service";
    };
  };
  # Once per attempt: never restarted after it powers off, never at boot.
  systemd.services."microvm@${name}".serviceConfig.Restart = lib.mkForce "no";

  microvm.vms.${name} = {
    autostart = false;
    config = { config, pkgs, lib, ... }: {
      imports = [ inputs.microvm.nixosModules.microvm ];

      # microvm.nix bind-mounts /nix/store from /nix/.ro-store without an
      # fsType; current nixpkgs requires one on every fileSystems entry.
      fileSystems."/nix/store".fsType = lib.mkDefault "none";

      microvm = {
        hypervisor = "qemu";
        vcpu = 16;
        mem = 32768;
        interfaces = [{ type = "tap"; id = tap; mac = "02:00:00:fa:c7:01"; }];
        shares = [
          { source = "/nix/store"; mountPoint = "/nix/.ro-store"; tag = "ro-store"; proto = "virtiofs"; }
          { source = jobIn; mountPoint = "/job/in"; tag = "job-in"; proto = "virtiofs"; readOnly = true; }
          { source = jobOut; mountPoint = "/job/out"; tag = "job-out"; proto = "virtiofs"; }
        ];
        writableStoreOverlay = "/nix/.rw-store";
        volumes = [{
          image = "nix-rw-store.img";
          mountPoint = "/nix/.rw-store";
          size = 100 * 1024;
          autoCreate = true;
          fsType = "ext4";
        }];
      };

      nix.settings = {
        experimental-features = [ "nix-command" "flakes" ];
        substituters = map (h: "https://${h}" + lib.optionalString (h == "celler.home.garvey.sh") "/homelab") caches;
        trusted-public-keys = [
          "cache.nixos.org-1:6NCHdD59X431o0gWypbMrAURkbJ16ZPMQFGspcDShjY="
          "cache.nixos-cuda.org:74DUi4Ye579gUqzH4ziL9IyiJBlDpMRn9MBN8oNan9M="
          "homelab:6sDcOpt7utnF/hUg3mhEM5J35n+Qh5XTIIckJayzRxw="
        ];
        connect-timeout = 5;
      };
      # The job's own settings (extra substituters), written at boot by
      # factory-heavy-load-db; nix ignores the include while it is missing.
      nix.extraOptions = ''
        !include /run/factory-heavy/nix.conf
      '';
      # The only way out for the VM's nix.
      systemd.services.nix-daemon.environment = {
        http_proxy = "http://${hostIP}:${toString cacheProxyPort}";
        https_proxy = "http://${hostIP}:${toString cacheProxyPort}";
      };

      networking = {
        hostName = name;
        useNetworkd = true;
        firewall.enable = true;
        nameservers = [ ];
      };
      systemd.network.networks."20-eth" = {
        matchConfig.Type = "ether";
        address = [ "${guestIP}/30" ];
        networkConfig = { LinkLocalAddressing = "no"; IPv6AcceptRA = false; };
      };

      users.users.agent = { isNormalUser = true; home = "/work"; createHome = true; };

      # The host's store, valid here too, and the job's nix settings, before
      # the daemon starts. An early unit (no default dependencies): ordered
      # before the daemon's socket, it may not also wait for basic.target,
      # which comes after sockets.target.
      systemd.services.factory-heavy-load-db = {
        wantedBy = [ "sockets.target" ];
        before = [ "nix-daemon.service" "nix-daemon.socket" "sockets.target" "shutdown.target" ];
        conflicts = [ "shutdown.target" ];
        unitConfig = {
          DefaultDependencies = false;
          RequiresMountsFor = "/job/in";
        };
        serviceConfig = {
          Type = "oneshot";
          RemainAfterExit = true;
          ExecStart = "${heavyBin} guest-load-db --nix-store ${config.nix.package}/bin/nix-store --nix-conf /run/factory-heavy/nix.conf";
        };
      };

      # As root: git and pi run as agent; the hand-back to /job/out is root's.
      systemd.services.factory-heavy-stage = {
        wantedBy = [ "multi-user.target" ];
        after = [ "factory-heavy-load-db.service" "nix-daemon.socket" "network-online.target" ];
        wants = [ "network-online.target" ];
        requires = [ "factory-heavy-load-db.service" ];
        unitConfig = {
          RequiresMountsFor = [ "/job/in" "/job/out" ];
          # Whatever happens, the VM powers off and the host's wait ends.
          SuccessAction = "poweroff";
          FailureAction = "poweroff";
        };
        # What pi's bash tool finds on PATH.
        path = with pkgs; [
          config.nix.package git bashInteractive coreutils findutils
          diffutils gnugrep gnused gawk jq ripgrep
        ];
        serviceConfig = {
          Type = "oneshot";
          # The host's unit has the same ceiling; the worker stops the VM
          # at the stage's own limit.
          TimeoutStartSec = "12h";
          ExecStart = lib.escapeShellArgs ([
            heavyBin "guest-run"
            "--git" (lib.getExe pkgs.git)
            "--pi" (lib.getExe pkgs.pi-coding-agent)
            "--user" "agent"
            "--work" "/work"
            "--proxy-url" "http://${hostIP}:${toString keyProxyPort}/v1"
          ] ++ lib.concatMap (e: [ "--env" e ]) identity);
        };
      };

      system.stateVersion = "26.11";
    };
  };
}
