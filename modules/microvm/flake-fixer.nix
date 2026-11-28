# The flake-bot fixer's MicroVM: pi, booted once per fix attempt, with its own nix and a network that reaches only litellm and the binary caches (ait nix-b77Zn.11).
#
# The worker (modules/services/flake-bot.nix) writes a job to
# /var/lib/flake-bot/fixer/in (the prompt, a git bundle of the commit to fix)
# and starts flake-bot-fixer.service, which boots the VM and waits for it to
# power off. Inside, pi works on a clone of the bundle, and the VM leaves
# `git format-patch` files and pi's output in /var/lib/flake-bot/fixer/out.
# The worker applies the patches in its own clone; it never runs git in, or
# fetches from, anything the VM can write.
#
# What the VM shares with the host:
#   - /nix/store, read-only (virtiofs), under a writable overlay on a disk
#     image that is made afresh for every boot. The host's store database is
#     loaded at boot, so the VM's nix daemon sees what wabbajack has built and
#     builds the rest itself.
#   - fixer/in read-only, fixer/out writable.
#   - one credential: the flake-fixer litellm key.
# Its network is a tap to the host, with no route anywhere: the host forwards
# 10.231.0.1:4000 to litellm and runs an HTTPS proxy on 10.231.0.1:3128 that
# connects only to the binary caches (for the VM's nix). The host's firewall
# drops everything else from the tap and forwards nothing to or from it, so
# fixed-output builds in the VM cannot fetch from anywhere else either.
{ config, lib, pkgs, inputs, ... }:

let
  name = "flake-fixer";
  tap = "vm-flakefix";
  hostIP = "10.231.0.1";
  guestIP = "10.231.0.2";
  state = "/var/lib/flake-bot";
  jobIn = "${state}/fixer/in";
  jobOut = "${state}/fixer/out";
  # litellm's LoadBalancer (k8s/manifests/litellm/service.yaml).
  litellm = "[2001:470:482f:2::4000]:4000";
  proxyPort = 3128;
  litellmPort = 4000;
  # Hosts the VM's nix may reach through the proxy: the substituters below.
  caches = [ "cache.nixos.org" "cache.nixos-cuda.org" "celler.home.garvey.sh" ];
  litellmKey = config.sops.secrets.flake-bot-litellm-key.path;
  # packages/flake-bot's second binary: both halves of a fix attempt.
  fixerBin = lib.getExe' inputs.self.packages.${pkgs.stdenv.hostPlatform.system}.flake-bot "flake-fixer";
  botIdentity = [
    "GIT_AUTHOR_NAME=garvey-homelab-bot[bot]"
    "GIT_AUTHOR_EMAIL=362228766+garvey-homelab-bot[bot]@users.noreply.github.com"
    "GIT_COMMITTER_NAME=garvey-homelab-bot[bot]"
    "GIT_COMMITTER_EMAIL=362228766+garvey-homelab-bot[bot]@users.noreply.github.com"
  ];

  piModels = pkgs.writeText "models.json" (builtins.toJSON {
    providers.litellm = {
      baseUrl = "http://${hostIP}:${toString litellmPort}/v1";
      api = "openai-completions";
      apiKey = "$LITELLM_KEY";
      models = [{
        id = "flake-fixer";
        name = "Claude Sonnet 5.5 (litellm flake-fixer)";
        reasoning = false;
        input = [ "text" ];
        contextWindow = 400000;
        maxTokens = 32000;
        cost = { input = 0; output = 0; cacheRead = 0; cacheWrite = 0; };
      }];
    };
  });
  piSettings = pkgs.writeText "settings.json" (builtins.toJSON {
    defaultProvider = "litellm";
    defaultModel = "flake-fixer";
  });
in
{
  sops.secrets.flake-bot-litellm-key = {
    sopsFile = ../../secrets/flake-bot.yaml;
    key = "litellm_flake_fixer_key";
    # qemu, which runs as microvm, hands it to the guest.
    owner = "microvm";
  };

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

  # litellm for pi: one TCP forward, to the LoadBalancer and nowhere else.
  systemd.sockets.flake-fixer-litellm = {
    wantedBy = [ "sockets.target" ];
    socketConfig = {
      ListenStream = "${hostIP}:${toString litellmPort}";
      FreeBind = true;
      Accept = true;
    };
  };
  systemd.services."flake-fixer-litellm@" = {
    serviceConfig = {
      ExecStart = "${lib.getExe pkgs.socat} STDIO TCP6:${litellm}";
      StandardInput = "socket";
      DynamicUser = true;
    };
  };

  # The binary caches for the VM's nix: CONNECT to port 443 of those hosts
  # only, for the VM only. It listens on every address because the tap's
  # exists only while the VM runs; the firewall opens the port on the tap
  # alone, and Allow admits the guest's address alone.
  services.tinyproxy = {
    enable = true;
    settings = {
      Listen = "0.0.0.0";
      Port = proxyPort;
      Allow = guestIP;
      ConnectPort = 443;
      Filter = toString (pkgs.writeText "flake-fixer-proxy-allow"
        (lib.concatMapStrings (h: "^${lib.escapeRegex h}$\n") caches));
      FilterType = "ere";
      FilterURLs = false;
      FilterDefaultDeny = true;
      DisableViaHeader = true;
    };
  };

  # From the tap: the two forwarders, nothing else; and no forwarding at all
  # (wabbajack forwards IPv6 for garage, and FORWARD accepts by default).
  networking.firewall.interfaces.${tap}.allowedTCPPorts = [ proxyPort litellmPort ];
  networking.firewall.extraCommands = ''
    for ipt in iptables ip6tables; do
      $ipt -D FORWARD -i ${tap} -j DROP 2>/dev/null || true
      $ipt -D FORWARD -o ${tap} -j DROP 2>/dev/null || true
      $ipt -I FORWARD -i ${tap} -j DROP
      $ipt -I FORWARD -o ${tap} -j DROP
    done
    iptables -D INPUT -i ${tap} -p tcp -m multiport ! --dports ${toString proxyPort},${toString litellmPort} -j DROP 2>/dev/null || true
    iptables -D INPUT -i ${tap} ! -p tcp -j DROP 2>/dev/null || true
    iptables -I INPUT -i ${tap} -p tcp -m multiport ! --dports ${toString proxyPort},${toString litellmPort} -j DROP
    iptables -I INPUT -i ${tap} ! -p tcp -j DROP
    ip6tables -D INPUT -i ${tap} -j DROP 2>/dev/null || true
    ip6tables -I INPUT -i ${tap} -j DROP
  '';
  networking.firewall.extraStopCommands = ''
    for ipt in iptables ip6tables; do
      $ipt -D FORWARD -i ${tap} -j DROP 2>/dev/null || true
      $ipt -D FORWARD -o ${tap} -j DROP 2>/dev/null || true
    done
    iptables -D INPUT -i ${tap} -p tcp -m multiport ! --dports ${toString proxyPort},${toString litellmPort} -j DROP 2>/dev/null || true
    iptables -D INPUT -i ${tap} ! -p tcp -j DROP 2>/dev/null || true
    ip6tables -D INPUT -i ${tap} -j DROP 2>/dev/null || true
  '';

  # One fix attempt: a fresh overlay disk, the host's store database for the
  # guest, a boot, and the wait for the VM to power off. The worker starts this
  # (polkit, modules/services/flake-bot.nix); `systemctl start` returns when it
  # has finished. It stops the VM if the attempt runs out of time.
  systemd.services.flake-bot-fixer = {
    description = "flake-bot fixer: one boot of the ${name} MicroVM";
    serviceConfig = {
      Type = "oneshot";
      # The guest's own limit plus time to boot and power off.
      TimeoutStartSec = "10h 15min";
      ExecStart = lib.escapeShellArgs [
        fixerBin "host"
        "--systemctl" "${config.systemd.package}/bin/systemctl"
        "--nix-store" "${config.nix.package}/bin/nix-store"
        "--vm" name
        "--overlay" "/var/lib/microvms/${name}/nix-rw-store.img"
        "--in" jobIn
        "--out" jobOut
        "--in-owner" "flake-bot"
        # Packed into in/ for the guest's nix: copied, never shared.
        "--nix-cache" "${state}/cache/nix"
      ];
      # Also when the start timeout kills the wait.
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
        interfaces = [{ type = "tap"; id = tap; mac = "02:00:00:f1:a4:01"; }];
        shares = [
          { source = "/nix/store"; mountPoint = "/nix/.ro-store"; tag = "ro-store"; proto = "virtiofs"; }
          { source = jobIn; mountPoint = "/job/in"; tag = "fixer-in"; proto = "virtiofs"; readOnly = true; }
          { source = jobOut; mountPoint = "/job/out"; tag = "fixer-out"; proto = "virtiofs"; }
        ];
        writableStoreOverlay = "/nix/.rw-store";
        volumes = [{
          image = "nix-rw-store.img";
          mountPoint = "/nix/.rw-store";
          size = 100 * 1024;
          autoCreate = true;
          fsType = "ext4";
        }];
        credentialFiles.litellm-key = litellmKey;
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
      # The only way out for the VM's nix.
      systemd.services.nix-daemon.environment = {
        http_proxy = "http://${hostIP}:${toString proxyPort}";
        https_proxy = "http://${hostIP}:${toString proxyPort}";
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

      users.users.fixer = { isNormalUser = true; home = "/work"; createHome = true; };

      # The host's store, valid here too, before the daemon starts.
      # An early unit (no default dependencies): ordered before the daemon's
      # socket, it may not also wait for basic.target, which comes after
      # sockets.target.
      systemd.services.flake-fixer-load-db = {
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
          ExecStart = "${fixerBin} guest-load-db --nix-store ${config.nix.package}/bin/nix-store";
        };
      };

      # As root: git and pi run as fixer; the hand-back to /job/out is root's.
      systemd.services.flake-fixer = {
        wantedBy = [ "multi-user.target" ];
        after = [ "flake-fixer-load-db.service" "nix-daemon.socket" "network-online.target" ];
        wants = [ "network-online.target" ];
        requires = [ "flake-fixer-load-db.service" ];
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
          ImportCredential = "litellm-key";
          # As long as a build of everything may take (the worker's build
          # step allows 10 hours): pi may rebuild that much to check a fix.
          TimeoutStartSec = "10h";
          ExecStart = lib.escapeShellArgs ([
            fixerBin "guest-run"
            "--git" (lib.getExe pkgs.git)
            "--pi" (lib.getExe pkgs.pi-coding-agent)
            "--user" "fixer"
            "--work" "/work"
            "--pi-models" "${piModels}"
            "--pi-settings" "${piSettings}"
            "--key" "%d/litellm-key"
          ] ++ lib.concatMap (e: [ "--env" e ]) botIdentity);
        };
      };

      system.stateVersion = "26.11";
    };
  };
}
