# Authoritative DNS for home.garvey.sh (Knot), the zone we serve ourselves.
#
# Blocky owns :53 on the router host (all interfaces), so this can't live on the
# host directly -- it runs in a dedicated nspawn container with its own LAN IPv4,
# mirroring public-dns-proxy. LAN queries arrive via knot-resolver's forward stub
# (modules/router/knot-resolver.nix), which blocky uses as its upstream; public
# queries arrive via the router's WAN :53 DNAT into public-dns-proxy's dnsdist.
#
# Knot is authoritative-only: it answers for this zone and returns a referral for
# the k8s.home.garvey.sh subzone. It never recurses and never forwards.

{ config, lib, pkgs, inputs, ... }:

let
  domain = "home.garvey.sh";
  dns = import ../networking/dns.nix { inherit lib; };
  # Hosts that get a certificate from OpenBao's hosts CA
  # (modules/services/pki-dns-cert.nix).
  pkiDnsHosts = [
    "lydia" "wabbajack" "talos" "dovahkiin" "winterhold" "dragonsreach"
    "fus" "ro" "dah" "joor" "zah" "frul"
  ];

  # TSIG identities allowed to write ACME DNS-01 challenges into the zone. Each
  # entry becomes a key, an ACL scoped to its listed owner names and to TXT
  # records, and an entry in the zone's ACL list. `sopsName` is the
  # sops.secrets attribute this container's host renders the secret into.
  #
  # Hosts that hold the same secret run the ACME client:
  #   acme-homeassistant-lydia -> lego on lydia, for the Home Assistant pod
  #                         (modules/services/home-assistant.nix)
  #   acme-garage        -> lego on lydia and wabbajack, one cert per node for
  #                         the shared name garage.home.garvey.sh
  #                         (modules/containers/garage.nix)
  #   acme-storj         -> lego on dragonsreach, for the S3 gateway container
  #                         running on that same host
  #                         (modules/containers/storj-gateway.nix)
  #   acme-rgw           -> lego on joor, zah and frul, one cert per node for
  #                         the shared name rgw.home.garvey.sh (Ceph RGW,
  #                         modules/services/ceph.nix). They are IPv6-only and
  #                         reach Knot through NAT64.
  #   acme-frigate       -> lego on lydia, for the Frigate UI served by the
  #                         container's nginx (modules/containers/frigate.nix).
  #   acme-incus         -> Incus's own ACME (lego) on lydia, for the Incus API
  #                         and web UI (modules/virtualisation/incus.nix).
  #   acme-glkvm         -> glkvm-cert on the GL.iNet KVM itself, which is not a
  #                         NixOS host (packages/glkvm-cert).
  #   acme-openbao       -> lego on fus, ro and dah, one listener cert per node
  #                         covering openbao and that node's openbao-<node>
  #                         (modules/services/openbao.nix). IPv6-only, via NAT64.
  #   acme-cert-manager  -> cert-manager in k3s, for the Let's Encrypt names in
  #                         certManagerAcme (modules/networking/dns.nix); the
  #                         same secret is k8s/secrets/k8s/cert-manager/rfc2136-tsig.yaml.
  #                         Pods reach Knot through NAT64.
  #   acme-pki-dns-<host> -> lego on each host in pkiDnsHosts, for its own
  #                         <host>.home.garvey.sh from OpenBao's hosts CA
  #                         (modules/services/pki-dns-cert.nix).
  acmeKeys = [
    {
      name = "acme-homeassistant-lydia";
      owners = [ "_acme-challenge.homeassistant.${domain}." ];
      sopsName = "homeassistant-acme-tsig";
      sopsFile = ../../secrets/homeassistant-acme.yaml;
      sopsKey = "acme_tsig_secret";
    }
    {
      name = "acme-garage";
      owners = [ "_acme-challenge.garage.${domain}." ];
      sopsName = "garage-acme-tsig";
      sopsFile = ../../secrets/garage-acme.yaml;
      sopsKey = "acme_tsig_secret";
    }
    {
      name = "acme-storj";
      owners = [ "_acme-challenge.storj-gateway.${domain}." ];
      sopsName = "storj-acme-tsig";
      sopsFile = ../../secrets/dragonsreach.yaml;
      sopsKey = "storj-acme-tsig";
    }
    {
      name = "acme-rgw";
      owners = [ "_acme-challenge.rgw.${domain}." ];
      sopsName = "rgw-acme-tsig";
      sopsFile = ../../secrets/rgw-acme.yaml;
      sopsKey = "acme_tsig_secret";
    }
    {
      name = "acme-skyforge";
      owners = [ "_acme-challenge.skyforge.${domain}." ];
      sopsName = "skyforge-acme-tsig";
      sopsFile = ../../secrets/skyforge-acme.yaml;
      sopsKey = "acme_tsig_secret";
    }
    {
      name = "acme-frigate";
      owners = [ "_acme-challenge.frigate.${domain}." ];
      sopsName = "frigate-acme-tsig";
      sopsFile = ../../secrets/frigate-acme.yaml;
      sopsKey = "acme_tsig_secret";
    }
    {
      name = "acme-incus";
      owners = [ "_acme-challenge.incus.${domain}." ];
      sopsName = "incus-acme-tsig";
      sopsFile = ../../secrets/incus-acme.yaml;
      sopsKey = "acme_tsig_secret";
    }
    {
      name = "acme-glkvm";
      owners = [ "_acme-challenge.glkvm.${domain}." ];
      sopsName = "glkvm-acme-tsig";
      sopsFile = ../../secrets/glkvm-acme.yaml;
      sopsKey = "acme_tsig_secret";
    }
    {
      name = "acme-openbao";
      owners = map (n: "_acme-challenge.${n}.${domain}.")
        [ "openbao" "openbao-fus" "openbao-ro" "openbao-dah" ];
      sopsName = "openbao-acme-tsig";
      sopsFile = ../../secrets/openbao-acme.yaml;
      sopsKey = "acme_tsig_secret";
    }
    {
      name = "acme-cert-manager";
      owners =
        map (n: "_acme-challenge.${n}.${domain}.") dns.certManagerAcme.home
        ++ map (n: "${n}.challenge.${domain}.") dns.certManagerAcme.garveySh;
      sopsName = "cert-manager-acme-tsig";
      sopsFile = ../../secrets/cert-manager-acme.yaml;
      sopsKey = "acme_tsig_secret";
    }
  ]
  # Hosts with modules/services/pki-dns-cert.nix: one key per host, for its own
  # <host>.home.garvey.sh from OpenBao's hosts CA.
  ++ map (h: {
    name = "acme-pki-dns-${h}";
    owners = [ "_acme-challenge.${h}.${domain}." ];
    sopsName = "pki-dns-${h}-acme-tsig";
    sopsFile = ../../secrets/pki-dns-${h}.yaml;
    sopsKey = "acme_tsig_secret";
  }) pkiDnsHosts;

  # Zone serial must increase on every content change. The flake's lastModified
  # is monotonic across commits; max() with nixpkgs guards against a dirty tree
  # reporting 0.
  serial = lib.max inputs.self.lastModified inputs.nixpkgs.lastModified;

  zoneText = import ../networking/zone.nix { inherit lib domain serial; };
  zoneFile = pkgs.writeText "${domain}.zone" zoneText;
in
{
  imports = [ ./common.nix ];

  # TSIG keys for the ACME clients (RFC2136 / dns-rfc2136) to write their own
  # challenge records. Rendered on the host and bind-mounted in: knot.conf
  # itself lives in the world-readable Nix store, so the secrets go through
  # services.knot.keyFiles instead (that option exists precisely for this). The
  # matching ACLs below are what make the keys safe to hand out -- see the
  # comment there.
  sops.secrets = lib.listToAttrs (map (k: {
    name = k.sopsName;
    value = { inherit (k) sopsFile; key = k.sopsKey; };
  }) acmeKeys);

  # Built by explicit concatenation rather than a nested indented string: knot's
  # YAML subset wants the sequence indented under `key:`, and nix's indentation
  # stripping does not apply to an interpolated multi-line value.
  sops.templates."knot-acme-tsig.conf".content =
    "key:\n" + lib.concatMapStrings (k:
      "  - id: ${k.name}\n"
      + "    algorithm: hmac-sha256\n"
      + "    secret: ${config.sops.placeholder.${k.sopsName}}\n"
    ) acmeKeys;

  nspawn.network.knot-auth = {
    attachment = "bridge";
    hostBridge = "br-lan";
    localAddress = "10.28.0.6/16";
    ipv4Gateway = "10.28.0.1";
    ipv4Nameservers = [ "10.28.0.1" ];
    # No ipv4DefaultRoute and no IPv6: Knot only ever answers queries from the
    # LAN (blocky), from dnsdist, and from the ACME clients' RFC2136 updates. It
    # never initiates traffic, so it needs neither a default route nor
    # reachability outside br-lan.
  };

  containers.knot-auth = {
    bindMounts."/run/knot-acme-tsig.conf" = {
      hostPath = config.sops.templates."knot-acme-tsig.conf".path;
      isReadOnly = true;
    };

    # The zone file lives in the Nix store, which nspawn bind-mounts read-only
    # into the container -- so a config change is a store path change.
    config = { config, pkgs, ... }: {
      # The bind-mounted sops template is 0400 root:root on the host and must stay
      # that way: host and container uids are separate namespaces, so chowning it
      # to the container's knot uid would hand the TSIG keys to whichever host
      # account happens to hold that id. Instead root re-installs it as knot inside
      # the container, where the name resolves correctly. The `+` prefix runs this
      # as root even though knot.service drops to the knot user.
      systemd.services.knot.serviceConfig.ExecStartPre = [
        "+${pkgs.coreutils}/bin/install -o knot -g knot -m 0400 /run/knot-acme-tsig.conf /run/knot/acme-tsig.conf"
      ];

      services.knot = {
        enable = true;
        # The TSIG secrets, included from a private copy of the bind-mounted sops
        # template rather than inlined into knot.conf (a world-readable store path).
        keyFiles = [ "/run/knot/acme-tsig.conf" ];
        settings = {
          server.listen = [ "0.0.0.0@53" "::@53" ];

          # Lets each ACME client write its own DNS-01 challenge, and nothing
          # else. A key is scoped to its own challenge names and to TXT records,
          # so a compromise of the host holding it cannot repoint any real record
          # in this zone -- it can only write TXT at those challenge names. That
          # scoping is what makes it acceptable to accept DDNS into the real
          # zone at all. It is also why one key can be shared by every garage node: the ACL is
          # scoped to the name they all write, not to a host.
          acl = lib.listToAttrs (map (k: {
            inherit (k) name;
            value = {
              key = k.name;
              action = [ "update" ];
              update-owner = "name";
              update-owner-match = "equal";
              update-owner-name = k.owners;
              update-type = [ "TXT" ];
            };
          }) acmeKeys);

          template.default = {
            # Input-only zone file: it lives in the Nix store and must never be
            # rewritten. -1 disables flushing the journal back to it.
            zonefile-sync = -1;
            # "difference" + journal-content "changes" so the dynamic ACME TXT
            # records survive a reload. Under "whole" a config change would
            # reload the store file verbatim and silently wipe an in-flight
            # challenge, failing the renewal.
            zonefile-load = "difference";
            journal-content = "changes";
          };

          # Absolute path, so Knot's `storage` stays at its default /var/lib/knot
          # (StateDirectory, writable) for the journal and any future kasp-db.
          # Pointing `storage` at the store instead would make those unwritable.
          zone.${domain} = {
            file = toString zoneFile;
            acl = map (k: k.name) acmeKeys;
          };

          log.syslog.any = "info";
        };
      };

      system.stateVersion = "25.05";
    };
  };
}
