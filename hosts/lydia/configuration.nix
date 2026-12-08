{ config, lib, pkgs, inputs, ... }:

{
  imports = [
    ./hardware-configuration.nix
    ../../modules/core/nixos-common.nix
    ../../modules/core/server-base.nix
    ../../modules/containers/frigate.nix
    ../../modules/containers/garage.nix
    ../../modules/microvm/smb.nix
    ../../modules/virtualisation/incus.nix
    ../../modules/virtualisation/incus-vms.nix
    ../../modules/virtualisation/incus-browser-sessions.nix
    ../../modules/virtualisation/incus-metrics.nix
    ../../modules/services/fancontrol.nix
    ../../modules/services/home-assistant.nix
    ../../modules/services/home-assistant-backup.nix
    ../../modules/services/netboot-server.nix
    ../../modules/services/pki-dns-cert.nix
    ../../modules/services/spire-agent.nix
  ];

  # Home Assistant, with the Thread and Z-Wave sticks plugged into lydia. The
  # pod has the `homeassistant` identity from lan-hosts.nix (the old HAOS box's
  # MAC and addresses).
  homelab.homeassistant = {
    enable = true;
    radios.enable = true;
  };

  # Required so the garage container (on vmbr0) can route to its peer's
  # delegated /64 — crosses interfaces, needs IPv6 forwarding.
  homelab.network.ipv6Forward = true;

  networking.hostName = "lydia";

  sops.age.keyFile = "/root/.config/sops/age/keys.txt";

  boot.kernelParams = [
    "intel_iommu=on"
    "iommu=pt"
    "split_lock_detect=off"
    # Let f71882fg claim the Fintek F81866A SIO @ 0x290 despite ACPI's
    # PNP0C02 reservation; required for fan tach/PWM control.
    "acpi_enforce_resources=lax"
  ];

  boot.kernelModules = [ "f71882fg" ];

  networking.nftables.enable = true;

  # Bridge for VMs/containers to get LAN access (IPv6 auto-derived from
  # lan-hosts.nix).
  homelab.network.bridge = {
    name = "vmbr0";
    interface = "enp5s0";
    ipv4 = {
      address = "10.28.12.108/16";
      gateway = "10.28.0.1";
    };
    # lydia's own LAN identity is the static 2001:470:482f::6 (lan-hosts.nix).
    # suppressSlaac stops networkd adding a second, dynamic LAN-/64 address
    # on top of it.
    ipv6.suppressSlaac = true;
    # aboleth (garage container) lives in the delegated 2001:470:482f:200::/64.
    # Carry that /64's gateway on vmbr0 so the container's hostBridgeAddress
    # next-hop resolves and the router's on-link route for the /64
    # (modules/router/lan-ipv6.nix) NDP-resolves to us.
    ipv6.extraAddresses = [ "2001:470:482f:200::1/64" ];
  };
  # SATA mirror (2x 6TB WDC) — slow/bulk storage.
  fileSystems."/slow/backups" = {
    device = "/dev/disk/by-label/slow";
    fsType = "btrfs";
    options = [ "compress=zstd" "subvol=@backups" "nofail" ];
  };

  # Samsung 980 PRO NVMe — fast tier.
  fileSystems."/fast/media" = {
    device = "/dev/disk/by-label/fast";
    fsType = "btrfs";
    options = [ "subvol=@media" "nofail" ];
  };
  fileSystems."/fast/frigate" = {
    device = "/dev/disk/by-label/fast";
    fsType = "btrfs";
    options = [ "compress=zstd" "subvol=@frigate" "nofail" ];
  };
  fileSystems."/fast/incus" = {
    device = "/dev/disk/by-label/fast";
    fsType = "btrfs";
    options = [ "subvol=@incus" "nofail" ];
  };
  # Home Assistant's state: HA config and database, Z-Wave JS, Matter server and
  # OTBR data. One subvolume, so a snapshot captures all of it at one instant.
  fileSystems."/fast/homeassistant" = {
    device = "/dev/disk/by-label/fast";
    fsType = "btrfs";
    options = [ "compress=zstd" "subvol=@homeassistant" "nofail" ];
  };
  fileSystems."/fast/longhorn" = {
    device = "/dev/disk/by-label/fast";
    fsType = "btrfs";
    options = [ "compress=zstd" "subvol=@longhorn" "nofail" ];
  };

  services.btrfs.autoScrub = {
    enable = true;
    fileSystems = [ "/fast/media" "/fast/frigate" ];
  };

  # Pool btrfs roots (subvol=/) mounted for btrbk: snapshots must live on the
  # same filesystem as their source subvolume, and the mounted subvols
  # (/slow/backups etc.) can't hold sibling snapshot dirs.
  fileSystems."/mnt/slow-root" = {
    device = "/dev/disk/by-label/slow";
    fsType = "btrfs";
    options = [ "subvol=/" "nofail" ];
  };
  fileSystems."/mnt/fast-root" = {
    device = "/dev/disk/by-label/fast";
    fsType = "btrfs";
    options = [ "subvol=/" "nofail" ];
  };

  # btrbk snapshots
  services.btrbk.instances.data = {
    onCalendar = "hourly";
    settings = {
      snapshot_preserve_min = "2d";
      snapshot_preserve = "14d";
      volume."/mnt/slow-root" = {
        subvolume."@backups" = { snapshot_dir = ".snapshots"; };
      };
      volume."/mnt/fast-root" = {
        subvolume."@media" = { snapshot_dir = ".snapshots"; };
        # Also received onto the slow mirror, so a local copy survives losing
        # the 980 PRO. The daily off-host copy is modules/services/home-assistant-backup.nix.
        subvolume."@homeassistant" = {
          snapshot_dir = ".snapshots";
          target = "/mnt/slow-root/.received";
          target_preserve_min = "2d";
          target_preserve = "14d 8w";
        };
      };
    };
  };

  # btrbk creates neither snapshot_dir nor the target directory itself.
  systemd.tmpfiles.rules = [
    "d /mnt/slow-root/.snapshots 0700 root root - -"
    "d /mnt/fast-root/.snapshots 0700 root root - -"
    "d /mnt/slow-root/.received 0700 root root - -"
  ];

  homelab.incus = {
    enable = true;
    storageSource = "/fast/incus";
    adminUsers = [ "ngarvey" ];
    acme = {
      domain = "incus.home.garvey.sh";
      tsigKey = "acme-incus";
      sopsFile = ../../secrets/incus-acme.yaml;
    };

    # Desktop + browser that Claude drives (hosts/vms/browser).
    vms.browser = {
      cpus = 4;
      memory = "8GiB";
      diskSize = "40GiB";
      clientCertificates = {
        mcp = ../vms/browser/incus-client.crt;
        # The Incus web UI on the phone (docs/browser-vm.md).
        phone = ../vms/browser/incus-phone.crt;
      };
    };

    # Ephemeral browser VMs that exit through Linode (packages/browser-sessions).
    browserSessions = {
      enable = true;
      clientCertificate = ../vms/browser-session/incus-client.crt;
    };
  };

  microvm-smb = {
    hostBridge = "vmbr0";
    address = "10.28.12.110/16";
    gateway = "10.28.0.1";
    ipv6Address = "2001:470:482f::14/64";
    ipv6Gateway = "2001:470:482f::1";
    mac = "02:00:00:00:01:10";
    shares = [
      { name = "media"; path = "/fast/media"; owner = "media"; }
    ];
  };

  fileSystems."/fast/garage" = {
    device = "/dev/disk/by-label/fast";
    fsType = "btrfs";
    options = [ "compress=zstd" "subvol=@garage" "nofail" ];
  };
  nspawn.garage = {
    hostBridge = "vmbr0";
    localAddress6 = "2001:470:482f:200::2/64";
    hostBridgeAddress = "2001:470:482f:200::1";
    dataPath = "/fast/garage";
    hostname = "aboleth";
    capacity = "1.5T";
    replicationFactor = 2;
    tls.enable = true;
    peers = [ "40f0b39cd07b4d6a915d99b9a7382ba8d375445c6bb995c13da92e8c9f507c5c@[2001:470:482f:202::2]:3901" ];
  };

  nspawn.frigate = {
    hostBridge = "vmbr0";
    localAddress = "10.28.12.109/16";
    # In the delegated /64 next to garage (::2), so tailnet devices reach it
    # through dragonsreach's advertised 2001:470:482f::/48 route.
    localAddress6 = "2001:470:482f:200::3/64";
    hostBridgeAddress = "2001:470:482f:200::1";
    dataPath = "/fast/frigate/data";
    cachePath = "/fast/frigate/cache";
  };
  networking.firewall.allowedTCPPorts = [ 8443 ];

  environment.systemPackages = with pkgs; [
    ethtool
    jq
  ];

  system.stateVersion = "25.05";
}
