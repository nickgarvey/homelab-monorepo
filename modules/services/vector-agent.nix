# Vector on every host: metrics pushed to Prometheus, and the journal shipped to VictoriaLogs on hosts with a SPIRE agent.
#
# Any nix file (imported anywhere) can contribute metrics by adding entries
# under homelab.metrics.sources / homelab.metrics.transforms — attrsOf options
# merge by key across every module that sets them, so metric definitions can
# live next to whatever they describe (see modules/microvm/smb.nix,
# hosts/lydia/configuration.nix) instead of all being crammed in here.
#
# A transform is wired to the remote_write sink automatically once it's a
# `log_to_metric` transform (i.e. it actually emits a metric event, as
# opposed to an intermediate `remap` transform that only reshapes fields).
#
# Logs (homelab.logs): the whole journal goes to VictoriaLogs at
# logs.home.garvey.sh (k8s/manifests/victorialogs/README.md, "Sending logs"),
# after ./log-redact.vrl strips known secret patterns. VictoriaLogs takes a
# JWT-SVID for spiffe://home.garvey.sh/host/<host>/vector, audience
# logs.home.garvey.sh. Vector resolves secrets only when it loads its config,
# and this sink holds a backlog for as long as a host is offline, so a token
# baked into its config would be stale by the time the backlog goes out.
# Instead Vector posts to jwt-svid-proxy on 127.0.0.1, which adds a current
# token to each request (the SPIRE entry selects the proxy's unit,
# vector-logs-proxy.service; k8s/manifests/spire/host-entries.yaml) and
# answers 503 while it has none. The sink retries every failure that a later
# attempt could fix, auth included, and keeps up to 1 GiB on disk; past that
# it stops reading the journal, which keeps the rest, and the journal cursor
# advances only once events are in the buffer, so a reboot or an outage loses
# nothing the journal still has.

{ config, lib, pkgs, inputs, ... }:

let
  cfg = config.homelab.metrics;
  logs = config.homelab.logs;
  proxyListen = "127.0.0.1:9431";
  jwt-svid-proxy = pkgs.callPackage ../../packages/jwt-svid-proxy { };
in
{
  imports = [ inputs.sops-nix.nixosModules.sops ];

  options.homelab.metrics = {
    enable = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = "Run the Vector agent. The host needs its age key in the secrets/prometheus-remote-write.yaml rule of .sops.yaml.";
    };
    sources = lib.mkOption {
      type = lib.types.attrsOf lib.types.attrs;
      default = { };
      description = "Vector source definitions, merged into services.vector.settings.sources.";
    };
    transforms = lib.mkOption {
      type = lib.types.attrsOf lib.types.attrs;
      default = { };
      description = "Vector transform definitions, merged into services.vector.settings.transforms.";
    };
    sinkInputs = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      default = [ ];
      description = "Components that already emit metric events (not log_to_metric transforms, which are wired automatically) to send to Prometheus.";
    };
  };

  options.homelab.logs.enable = lib.mkOption {
    type = lib.types.bool;
    default = cfg.enable && config.services.spire.agent.enable;
    defaultText = lib.literalExpression "config.homelab.metrics.enable && config.services.spire.agent.enable";
    description = "Ship the journal to VictoriaLogs. Needs modules/services/spire-agent.nix and a host-<host>-vector-logs entry in k8s/manifests/spire/host-entries.yaml.";
  };

  config = lib.mkMerge [ (lib.mkIf logs.enable {
    assertions = [
      { assertion = cfg.enable; message = "homelab.logs needs homelab.metrics.enable (the Vector agent)."; }
      { assertion = config.services.spire.agent.enable; message = "homelab.logs needs modules/services/spire-agent.nix."; }
    ];

    services.vector.journaldAccess = true;
    services.vector.settings = {
      sources.journal = {
        type = "journald";
        # Every boot, so entries written while offline and then rebooted
        # still go out. Without a saved cursor (the first start) it begins
        # at now rather than sending the whole journal.
        current_boot_only = false;
        since_now = true;
      };
      transforms.journal_redacted = {
        type = "remap";
        inputs = [ "journal" ];
        source = builtins.readFile ./log-redact.vrl;
      };
      # The fields every log sender sets: `source` (journal, netconsole or
      # k8s) and `host`, which are the stream fields; the rest are ordinary
      # fields.
      transforms.journal_fields = {
        type = "remap";
        inputs = [ "journal_redacted" ];
        source = ''
          .source = "journal"
          .host = "${config.networking.hostName}"
          if exists(._SYSTEMD_UNIT) { .unit = del(._SYSTEMD_UNIT) }
          if exists(.PRIORITY) { .priority = del(.PRIORITY) }
          if exists(._BOOT_ID) { .boot_id = del(._BOOT_ID) }
        '';
      };
      sinks.victorialogs = {
        type = "http";
        inputs = [ "journal_fields" ];
        uri = "http://${proxyListen}/insert/jsonline?_msg_field=message&_time_field=timestamp&_stream_fields=source,host";
        method = "post";
        encoding.codec = "json";
        framing.method = "newline_delimited";
        compression = "gzip";
        # 401/403 too: the proxy fetches a new token for the next attempt,
        # and a rejected identity is a misconfiguration to fix, not a reason
        # to throw the logs away.
        retry_strategy = {
          type = "custom";
          status_codes = [ 401 403 408 429 500 502 503 504 ];
        };
        buffer = {
          type = "disk";
          max_size = 1073741824;
          when_full = "block";
        };
        # The journal cursor advances once events are in the disk buffer.
        acknowledgements.enabled = true;
        healthcheck.enabled = false;
      };
    };

    systemd.services.vector-logs-proxy = {
      description = "Adds this host's JWT-SVID to Vector's requests to VictoriaLogs";
      wantedBy = [ "multi-user.target" ];
      before = [ "vector.service" ];
      wants = [ "spire-agent.service" ];
      after = [ "network-online.target" "spire-agent.service" ];
      serviceConfig = {
        ExecStart = lib.escapeShellArgs [
          (lib.getExe jwt-svid-proxy)
          "-listen" proxyListen
          "-upstream" "https://logs.home.garvey.sh"
          "-audience" "logs.home.garvey.sh"
          "-socket" "unix://${config.services.spire.agent.settings.agent.socket_path}"
        ];
        DynamicUser = true;
        Restart = "always";
        RestartSec = 5;
        ProtectSystem = "strict";
        ProtectHome = true;
        PrivateTmp = true;
        PrivateDevices = true;
        NoNewPrivileges = true;
        RestrictAddressFamilies = [ "AF_UNIX" "AF_INET" "AF_INET6" ];
      };
    };
  }) (lib.mkIf cfg.enable {
    # The remote-write password, handed to Vector as a systemd credential and
    # read through its directory secret backend (Vector does not interpolate
    # environment variables by default). Prometheus's Caddy sidecar checks it
    # against a bcrypt hash (k8s/manifests/prometheus/caddy-configmap.yaml).
    sops.secrets.prometheus-remote-write-password = {
      sopsFile = ../../secrets/prometheus-remote-write.yaml;
      key = "password";
      restartUnits = [ "vector.service" ];
    };
    systemd.services.vector.serviceConfig.LoadCredential =
      "prometheus-remote-write:${config.sops.secrets.prometheus-remote-write-password.path}";

    services.vector = {
      enable = true;
      settings = {
        secret.credentials = {
          type = "directory";
          path = "/run/credentials/vector.service";
          remove_trailing_whitespace = true;
        };
        sources = config.homelab.metrics.sources;
        transforms = config.homelab.metrics.transforms;
        sinks.prometheus_remote_write = {
          type = "prometheus_remote_write";
          inputs = cfg.sinkInputs ++ builtins.attrNames (
            lib.filterAttrs (_: t: t.type == "log_to_metric") config.homelab.metrics.transforms
          );
          endpoint = "https://prometheus.home.garvey.sh/api/v1/write";
          auth = {
            strategy = "basic";
            user = "vector";
            password = "SECRET[credentials.prometheus-remote-write]";
          };
        };
      };
    };

    # Disk usage for every block-device-backed mount, as
    # host_filesystem_used_ratio{hostname,device,mountpoint,filesystem}. The
    # /dev/* match keeps out tmpfs, overlays, network filesystems and virtual
    # mounts; kubelet volume mounts are left out because Prometheus already gets
    # those from kubelet_volume_stats_*. btrfs subvolumes of one filesystem show
    # up once per mountpoint with the same ratio; the alert rule dedupes by device.
    homelab.metrics.sources.disk = {
      type = "host_metrics";
      collectors = [ "filesystem" ];
      scrape_interval_secs = 60;
      filesystem = {
        devices.includes = [ "/dev/*" ];
        mountpoints.excludes = [ "/var/lib/kubelet/*" ];
      };
    };

    # The metric events feed the sink directly (there is no log_to_metric step),
    # so this remap is wired to it through sinkInputs. It keeps only the ratio
    # and renames the `host` tag to the `hostname` label the other metrics use.
    homelab.metrics.sinkInputs = [ "disk_usage" ];
    homelab.metrics.transforms.disk_usage = {
      type = "remap";
      inputs = [ "disk" ];
      drop_on_abort = true;
      source = ''
        if .name != "filesystem_used_ratio" { abort }
        .tags.hostname = del(.tags.host)
        del(.tags.collector)
      '';
    };

    homelab.metrics.sources.kernel_version = {
      type = "exec";
      mode = "scheduled";
      scheduled.exec_interval_secs = 300;
      command = [ "uname" "-r" ];
    };

    homelab.metrics.transforms.kernel_fields = {
      type = "remap";
      inputs = [ "kernel_version" ];
      source = ''
        .release = strip_whitespace!(to_string!(.message))
        .value = 1
      '';
    };

    homelab.metrics.transforms.kernel_metric = {
      type = "log_to_metric";
      inputs = [ "kernel_fields" ];
      metrics = [{
        type = "gauge";
        field = "value";
        name = "node_uname_info";
        tags = {
          release = "{{ release }}";
          hostname = config.networking.hostName;
        };
      }];
    };
  }) ];
}
