# Incus side of packages/browser-sessions: a restricted project whose ephemeral VMs boot the browser-session image on a bridge that lets nothing out but WireGuard, and the service's client certificate.

{ config, lib, pkgs, inputs, ... }:

let
  cfg = config.homelab.incus.browserSessions;
  incus = "${config.virtualisation.incus.package.client}/bin/incus";
  project = "browser-sessions";
  bridge = "bsbr0";
  acl = "browser-sessions-egress";

  image = inputs.self.nixosConfigurations.browser-session.config.system.build;
  imageAlias = "browser-session-" + builtins.substring 11 8 (toString image.repartImage);

  # Default action drop both ways; the one rule lets a VM reach its Linode
  # exit.
  aclYaml = pkgs.writeText "${acl}.yaml" (builtins.toJSON {
    description = "browser-sessions VMs: WireGuard out, nothing else";
    egress = [{
      action = "allow";
      protocol = "udp";
      destination_port = "51820";
      state = "enabled";
    }];
    ingress = [ ];
  });
in
{
  options.homelab.incus.browserSessions = {
    enable = lib.mkEnableOption "the browser-sessions Incus project";

    clientCertificate = lib.mkOption {
      type = lib.types.path;
      description = "PEM certificate of the browser-sessions service, trusted for this project only.";
    };

    maxSessions = lib.mkOption {
      type = lib.types.ints.positive;
      default = 10;
      description = "Most session VMs at once (the project's limits.instances).";
    };

    cpus = lib.mkOption {
      type = lib.types.ints.positive;
      default = 2;
      description = "limits.cpu of each session VM.";
    };

    memory = lib.mkOption {
      type = lib.types.str;
      default = "4GiB";
      description = "limits.memory of each session VM.";
    };
  };

  config = lib.mkIf cfg.enable {
    virtualisation.incus.preseed = {
      networks = [{
        name = bridge;
        type = "bridge";
        description = "browser-sessions VMs (modules/virtualisation/incus-browser-sessions.nix)";
        config = {
          "ipv4.address" = "10.231.0.1/24";
          "ipv4.nat" = "true";
          # The VMs get static addresses from browser-sessions (user.ipv4):
          # dnsmasq could not serve DHCP here, as pixiecore
          # (modules/services/netboot-server.nix) holds the port.
          "ipv4.dhcp" = "false";
          "ipv6.address" = "none";
          "dns.mode" = "none";
        };
      }];

      projects = [{
        name = project;
        description = "Ephemeral browser-session VMs (packages/browser-sessions)";
        config = {
          "features.images" = "true";
          "features.profiles" = "true";
          "features.storage.volumes" = "true";
          "features.networks" = "false";
          # The service's certificate can do anything in the project, so the
          # project itself keeps VMs on the WireGuard-only bridge.
          "restricted" = "true";
          "restricted.networks.access" = bridge;
          "restricted.devices.nic" = "managed";
          "limits.instances" = toString cfg.maxSessions;
          "limits.cpu" = toString (cfg.maxSessions * cfg.cpus);
        };
      }];

      profiles = [{
        name = "default";
        inherit project;
        description = "browser-session VM (modules/virtualisation/incus-browser-sessions.nix)";
        config = {
          "limits.cpu" = toString cfg.cpus;
          "limits.memory" = cfg.memory;
          "security.secureboot" = "false";
        };
        devices = {
          root = {
            type = "disk";
            path = "/";
            pool = "default";
            # Room for downloads, kept when the session ends
            # (packages/browser-sessions); btrfs allocates only what is used.
            size = "20GiB";
          };
          eth0 = {
            type = "nic";
            network = bridge;
          };
        };
      }];
    };

    # NAT on the bridge needs forwarding. Incus would turn it on at runtime;
    # declared here so the host's state matches its configuration.
    boot.kernel.sysctl."net.ipv4.ip_forward" = 1;

    systemd.services.incus-browser-sessions = {
      description = "Set up the browser-sessions Incus project: ACL, certificate, image";
      after = [ "incus.service" "incus-preseed.service" ];
      requires = [ "incus.service" "incus-preseed.service" ];
      wantedBy = [ "multi-user.target" ];
      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = true;
      };
      path = [ pkgs.openssl pkgs.coreutils pkgs.gnugrep ];
      script = ''
        if ! ${incus} network acl show ${acl} >/dev/null 2>&1; then
          ${incus} network acl create ${acl}
        fi
        ${incus} network acl edit ${acl} < ${aclYaml}
        ${incus} network set ${bridge} \
          security.acls=${acl} \
          security.acls.default.egress.action=drop \
          security.acls.default.ingress.action=drop

        fp=$(openssl x509 -in ${cfg.clientCertificate} -noout -fingerprint -sha256 \
          | cut -d= -f2 | tr -d : | tr A-F a-f)
        if ! ${incus} config trust show "$fp" >/dev/null 2>&1; then
          ${incus} config trust add-certificate ${cfg.clientCertificate} \
            --name ${project} --restricted --projects ${project}
        fi

        # The service launches the alias browser-session; it moves to each
        # new image, and images no alias points at are removed.
        if ! ${incus} image info ${imageAlias} --project ${project} >/dev/null 2>&1; then
          ${incus} image import --project ${project} --alias ${imageAlias} \
            ${image.metadata}/tarball/*.tar.xz ${image.repartImage}/*.qcow2
        fi
        current=$(${incus} image info ${imageAlias} --project ${project} \
          | grep '^Fingerprint:' | cut -d' ' -f2)
        ${incus} image alias delete browser-session --project ${project} 2>/dev/null || true
        ${incus} image alias create browser-session "$current" --project ${project}
        for f in $(${incus} image list --project ${project} -f csv -c F); do
          if [ "$f" != "$current" ]; then
            ${incus} image delete "$f" --project ${project} || true
          fi
        done
      '';
    };
  };
}
