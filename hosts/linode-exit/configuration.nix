# Linode image for a browser session's exit (packages/browser-sessions): a WireGuard endpoint that NATs one peer to the internet, keyed at boot from the Linode's metadata user-data.

{ lib, modulesPath, pkgs, ... }:

let
  wgPort = 51820;

  # The user-data browser-sessions passes at creation, two lines:
  #   PRIVATE_KEY=<this exit's WireGuard key>
  #   PEER_PUBLIC_KEY=<the session VM's WireGuard key>
  # Read from the Linode Metadata service, which needs a token first. The
  # tunnel addresses are fixed: each exit has exactly one peer.
  configure = pkgs.writeShellApplication {
    name = "exit-configure";
    runtimeInputs = with pkgs; [ curl coreutils gnugrep gnused iproute2 wireguard-tools ];
    text = ''
      md=http://169.254.169.254/v1
      for _ in $(seq 60); do
        token=$(curl -fsS -X PUT -H 'Metadata-Token-Expiry-Seconds: 300' "$md/token") && break
        sleep 2
      done
      userdata=$(curl -fsS -H "Metadata-Token: $token" "$md/user-data" | base64 -d)
      field() { printf '%s\n' "$userdata" | sed -n "s/^$1=\([A-Za-z0-9+/=]*\)$/\1/p"; }
      priv=$(field PRIVATE_KEY)
      peer=$(field PEER_PUBLIC_KEY)
      if [ -z "$priv" ] || [ -z "$peer" ]; then
        echo "user-data lacks PRIVATE_KEY or PEER_PUBLIC_KEY" >&2
        exit 1
      fi

      ip link del wg0 2>/dev/null || true
      ip link add wg0 type wireguard
      umask 077
      printf '%s\n' "$priv" > /run/wg0.key
      wg set wg0 listen-port ${toString wgPort} private-key /run/wg0.key \
        peer "$peer" allowed-ips 10.77.0.2/32
      rm /run/wg0.key
      ip address add 10.77.0.1/30 dev wg0
      ip link set wg0 mtu 1420 up
    '';
  };
in
{
  imports = [ "${modulesPath}/virtualisation/linode-image.nix" ];

  nixpkgs.hostPlatform = "x86_64-linux";
  networking.hostName = "linode-exit";

  # Nothing to log in to: the exit lives for one session and is deleted with
  # it. LISH (the Linode web console) still shows the boot log.
  services.openssh.enable = lib.mkForce false;
  users.users.root.hashedPassword = "!";
  documentation.enable = false;
  swapDevices = lib.mkForce [ ];

  systemd.services.exit-configure = {
    description = "WireGuard exit from Linode metadata";
    wantedBy = [ "multi-user.target" ];
    after = [ "network-online.target" ];
    wants = [ "network-online.target" ];
    serviceConfig = {
      Type = "oneshot";
      RemainAfterExit = true;
      ExecStart = lib.getExe configure;
    };
  };

  boot.kernel.sysctl."net.ipv4.ip_forward" = 1;

  networking.nftables.enable = true;
  networking.firewall = {
    enable = true;
    allowedUDPPorts = [ wgPort ];
    # The peer's traffic is forwarded, never delivered here: it only needs
    # the tunnel itself, which WireGuard authenticates.
    filterForward = true;
    extraForwardRules = ''
      iifname "wg0" oifname "eth0" accept
    '';
  };
  networking.nat = {
    enable = true;
    internalInterfaces = [ "wg0" ];
    externalInterface = "eth0";
  };

  system.stateVersion = "26.11";
}
