{ config, lib, pkgs, inputs, ... }:
{
  imports = [
    ../../modules/k3s/k3s-common.nix
    ../../modules/core/nixos-common.nix
    ../../modules/services/ha-cert-probe.nix
    ../../modules/services/openbao.nix
    ../../modules/services/pki-dns-cert.nix
    ../../modules/services/spire-agent.nix
    ./hardware-configuration.nix
  ];

  networking.hostName = "fus";

  # Prevent unused secondary NIC from being created
  services.udev.extraRules = ''
    ACTION=="add", SUBSYSTEM=="net", ATTR{address}=="78:55:36:00:4c:c5", ATTR{device/driver/unbind}="0000:02:00.0"
  '';
}
