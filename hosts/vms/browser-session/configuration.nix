# Image for ephemeral browser-session VMs on lydia (packages/browser-sessions): the browser VM's desktop and MCP servers, with all traffic sent through a WireGuard tunnel to the session's Linode exit.

{ lib, pkgs, ... }:

let
  # browser-sessions sets two instance keys when it launches the VM, served
  # by the Incus agent on /dev/incus/sock:
  # - user.ipv4: this VM's address on lydia's bsbr0 (10.231.0.0/24). The
  #   bridge has no DHCP: lydia's pixiecore holds the DHCP port.
  # - user.wireguard: a complete wg-quick config (this end's key, the exit's
  #   key and address).
  tunnel = pkgs.writeShellApplication {
    name = "session-tunnel";
    runtimeInputs = with pkgs; [ curl coreutils gawk iproute2 wireguard-tools nftables ];
    text = ''
      for _ in $(seq 120); do
        [ -S /dev/incus/sock ] && break
        sleep 1
      done
      key() { curl -fsS --unix-socket /dev/incus/sock "http://custom.socket/1.0/config/user.$1"; }

      addr=$(key ipv4)
      dev=$(ip -o link show | awk -F': ' '$2 != "lo" { print $2; exit }')
      ip link set "$dev" up
      ip address replace "$addr/24" dev "$dev"
      ip route replace default via 10.231.0.1 dev "$dev"

      umask 077
      mkdir -p /run/wireguard
      key wireguard > /run/wireguard/wg0.conf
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

  # The NIC is set up by session-tunnel, not networkd. Names resolve through
  # the tunnel, at the exit's location.
  networking.useNetworkd = true;
  networking.useDHCP = false;
  networking.nameservers = [ "1.1.1.1" "9.9.9.9" ];
  services.resolved.settings.Resolve.FallbackDNS = [ ];

  systemd.services.session-tunnel = {
    description = "Address on bsbr0 and WireGuard tunnel to the session's Linode exit";
    wantedBy = [ "multi-user.target" ];
    after = [ "incus-agent.service" ];
    serviceConfig = {
      Type = "oneshot";
      RemainAfterExit = true;
      ExecStart = lib.getExe tunnel;
    };
  };

  # Managed Chromium policies (/etc/chromium/policies/managed/extra.json). By
  # default Chromium keeps only the first download a page starts without a
  # user gesture and blocks the rest ("this site wants to download multiple
  # files"), so an agent collecting a page's images had to reload the page
  # for each one. Sessions are disposable and their downloads are what they
  # are for, so allow them all, straight to ~/Downloads.
  programs.chromium = {
    enable = true;
    extraOpts = {
      DefaultAutomaticDownloadsSetting = 1;
      PromptForDownloadLocation = false;
    };
  };

  # browser-sessions checks a new session is ready by fetching its IP
  # address with curl through the tunnel; wg is for looking by hand.
  environment.systemPackages = [ pkgs.curl pkgs.wireguard-tools ];

  system.stateVersion = "26.11";
}
