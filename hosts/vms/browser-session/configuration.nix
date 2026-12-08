# Image for ephemeral browser-session VMs on lydia (packages/browser-sessions): the browser VM's desktop and MCP servers, with all traffic sent through a WireGuard tunnel to the session's Linode exit.

{ lib, pkgs, ... }:

let
  # browser-sessions sets the instance key user.wireguard to a complete
  # wg-quick config (this end's key, the exit's key and address) when it
  # launches the VM. The Incus agent serves it on /dev/incus/sock.
  tunnel = pkgs.writeShellApplication {
    name = "session-tunnel";
    runtimeInputs = with pkgs; [ curl coreutils wireguard-tools nftables ];
    text = ''
      for _ in $(seq 120); do
        [ -S /dev/incus/sock ] && break
        sleep 1
      done
      umask 077
      mkdir -p /run/wireguard
      curl -fsS --unix-socket /dev/incus/sock \
        http://custom.socket/1.0/config/user.wireguard > /run/wireguard/wg0.conf
      exec wg-quick up /run/wireguard/wg0.conf
    '';
  };
in
{
  imports = [
    ../../../modules/virtualisation/incus-guest.nix
    ../browser/desktop.nix
    ../browser/mcp.nix
  ];

  networking.hostName = "browser-session";

  # DHCPv4 on Incus's bsbr0 bridge, which only lets WireGuard out. Its DNS is
  # ignored: names resolve through the tunnel, at the exit's location.
  networking.useNetworkd = true;
  systemd.network.networks."99-ethernet-default-dhcp".dhcpV4Config.UseDNS = false;
  networking.nameservers = [ "1.1.1.1" "9.9.9.9" ];
  services.resolved.settings.Resolve.FallbackDNS = [ ];

  systemd.services.session-tunnel = {
    description = "WireGuard tunnel to the session's Linode exit";
    wantedBy = [ "multi-user.target" ];
    after = [ "network-online.target" "incus-agent.service" ];
    wants = [ "network-online.target" ];
    serviceConfig = {
      Type = "oneshot";
      RemainAfterExit = true;
      ExecStart = lib.getExe tunnel;
    };
  };

  # browser-sessions checks a new session is ready by fetching its IP
  # address with curl through the tunnel; wg is for looking by hand.
  environment.systemPackages = [ pkgs.curl pkgs.wireguard-tools ];

  system.stateVersion = "26.11";
}
