# Runs the flake-bot worker (packages/flake-bot): daily `nix flake update` onto dev and a build of every dev commit, pushed to celler and published for hosts to pull (ait nix-b77Zn).
#
# The worker is a Temporal worker reached through the frontend's LAN
# LoadBalancer. Its identity is the SPIRE agent's SVID for this unit,
# spiffe://home.garvey.sh/host/<host>/flake-bot (selector
# systemd:id:flake-bot.service in k8s/manifests/spire/host-entries.yaml): the
# X.509-SVID for Temporal, the JWT-SVID for RGW. Its two stored credentials,
# the GitHub App key and the celler push token, are systemd credentials.
#
# Builds go through the nix daemon as the flake-bot user, so they take this
# host's builders and its binary caches; its clone, worktrees and build logs
# are in /var/lib/flake-bot.
#
# When an update does not build, the worker starts flake-bot-fixer.service
# (a polkit rule lets it start that unit and no other): pi, with the
# flake-fixer model through litellm, in the fix worktree. The fixer runs as
# the same user, for the clone and the nix cache, but cannot see the worker's
# credentials, can reach nothing on the network but litellm (the nix daemon
# does any fetching), and cannot write outside the fix worktree, the clone's
# objects, the nix cache and its own directory. It commits; the worker
# decides what to build and push.
{ config, lib, pkgs, inputs, ... }:

let
  system = pkgs.stdenv.hostPlatform.system;
  flake-bot = inputs.self.packages.${system}.flake-bot;
  celler = inputs.self.packages.${system}.celler;
  creds = "/run/credentials/flake-bot.service";
  state = "/var/lib/flake-bot";
  cellerConfig = pkgs.writeTextDir "celler/config.toml" ''
    default-server = "homelab"

    [servers.homelab]
    endpoint = "https://celler.home.garvey.sh/"
    token-file = "${creds}/celler-token"
  '';

  # litellm's LoadBalancer (k8s/manifests/litellm/service.yaml): the only
  # address the fixer may reach.
  litellmAddress = "2001:470:482f:2::4000";
  piModels = pkgs.writeText "models.json" (builtins.toJSON {
    providers.litellm = {
      baseUrl = "http://litellm.litellm.k8s.home.garvey.sh:4000/v1";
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
  fixer = pkgs.writeShellApplication {
    name = "flake-bot-fixer";
    runtimeInputs = with pkgs; [
      pi-coding-agent config.nix.package git bashInteractive coreutils findutils
      diffutils gnugrep gnused gawk jq ripgrep
    ];
    text = ''
      LITELLM_KEY=$(cat "$CREDENTIALS_DIRECTORY/litellm-key")
      export LITELLM_KEY
      export PI_CODING_AGENT_DIR="$RUNTIME_DIRECTORY/pi"
      mkdir -p "$PI_CODING_AGENT_DIR"
      cp ${piModels} "$PI_CODING_AGENT_DIR/models.json"
      cp ${piSettings} "$PI_CODING_AGENT_DIR/settings.json"
      cd ${state}/work/fix
      pi --print --no-session --offline --no-extensions --no-skills --no-prompt-templates \
        --no-mcp --no-themes --model litellm/flake-fixer \
        "$(cat ${state}/fixer/task.md)" > ${state}/fixer/output.txt 2>&1
    '';
  };
in
{
  assertions = [{
    assertion = config.services.spire.agent.enable;
    message = "flake-bot.nix needs modules/services/spire-agent.nix.";
  }];

  sops.secrets.flake-bot-github-app-key = {
    sopsFile = ../../secrets/flake-bot.yaml;
    key = "github_app_private_key";
  };
  sops.secrets.flake-bot-celler-token = {
    sopsFile = ../../secrets/celler-push.yaml;
    key = config.networking.hostName;
  };
  sops.secrets.flake-bot-litellm-key = {
    sopsFile = ../../secrets/flake-bot.yaml;
    key = "litellm_flake_fixer_key";
  };

  users.users.flake-bot = {
    isSystemUser = true;
    group = "flake-bot";
    home = "/var/lib/flake-bot";
  };
  users.groups.flake-bot = { };

  systemd.services.flake-bot = {
    description = "flake-bot Temporal worker: flake updates and dev builds";
    # git for nix, should a flake input be fetched through the git CLI.
    path = [ pkgs.git ];
    wantedBy = [ "multi-user.target" ];
    wants = [ "network-online.target" "spire-agent.service" ];
    after = [ "network-online.target" "spire-agent.service" "nix-daemon.socket" ];
    environment = {
      HOME = "/var/lib/flake-bot";
      # nix flake update and nix build write their caches here.
      XDG_CACHE_HOME = "/var/lib/flake-bot/cache";
    };
    serviceConfig = {
      ExecStart = lib.escapeShellArgs [
        (lib.getExe flake-bot)
        "--github-app-key" "${creds}/github-app-key"
        "--celler-config-home" "${cellerConfig}"
        "--spire-socket" "unix://${config.services.spire.agent.settings.agent.socket_path}"
        "--git" (lib.getExe pkgs.git)
        "--nix" (lib.getExe config.nix.package)
        "--celler" (lib.getExe' celler "celler")
        "--aws" (lib.getExe pkgs.awscli2)
        "--system" system
        "--fixer-unit" "flake-bot-fixer.service"
        "--fixer-dir" "${state}/fixer"
        "--systemctl" "${config.systemd.package}/bin/systemctl"
      ];
      User = "flake-bot";
      Group = "flake-bot";
      StateDirectory = "flake-bot";
      StateDirectoryMode = "0750";
      LoadCredential = [
        "github-app-key:${config.sops.secrets.flake-bot-github-app-key.path}"
        "celler-token:${config.sops.secrets.flake-bot-celler-token.path}"
      ];
      Restart = "always";
      RestartSec = 30;
      # Evaluation is the worker's own work; builds run in the daemon.
      Nice = 10;
      NoNewPrivileges = true;
      PrivateTmp = true;
      ProtectHome = true;
    };
  };

  # Started by the worker (`systemctl start` waits for a oneshot), never by
  # boot. Its prompt is fixer/task.md; its output goes to fixer/output.txt.
  systemd.services.flake-bot-fixer = {
    description = "flake-bot fixer: pi on a flake update that does not build";
    environment = {
      HOME = "${state}/fixer";
      XDG_CACHE_HOME = "${state}/cache";
      GIT_AUTHOR_NAME = "garvey-homelab-bot[bot]";
      GIT_AUTHOR_EMAIL = "362228766+garvey-homelab-bot[bot]@users.noreply.github.com";
      GIT_COMMITTER_NAME = "garvey-homelab-bot[bot]";
      GIT_COMMITTER_EMAIL = "362228766+garvey-homelab-bot[bot]@users.noreply.github.com";
      PI_SKIP_VERSION_CHECK = "1";
      PI_TELEMETRY = "0";
    };
    serviceConfig = {
      Type = "oneshot";
      ExecStart = lib.getExe fixer;
      User = "flake-bot";
      Group = "flake-bot";
      LoadCredential = "litellm-key:${config.sops.secrets.flake-bot-litellm-key.path}";
      RuntimeDirectory = "flake-bot-fixer";
      RuntimeDirectoryMode = "0700";
      # A oneshot is limited by its start timeout; the worker waits on it.
      TimeoutStartSec = "40min";
      Nice = 10;
      MemoryMax = "16G";
      # Network: litellm only (and loopback, for the resolver). nix builds and
      # substitutes in the daemon, whose network this does not limit.
      IPAddressDeny = "any";
      IPAddressAllow = [ "127.0.0.0/8" "::1/128" "${litellmAddress}/128" ];
      ProtectSystem = "strict";
      ReadWritePaths = [ "${state}/work/fix" "${state}/repo" "${state}/cache" "${state}/fixer" ];
      # Missing is fine: then the worker is not running, or its credentials
      # are not visible from here at all.
      InaccessiblePaths = [ "-${creds}" ];
      ProtectHome = true;
      PrivateTmp = true;
      NoNewPrivileges = true;
      ProtectKernelTunables = true;
      ProtectKernelModules = true;
      ProtectControlGroups = true;
      RestrictSUIDSGID = true;
      LockPersonality = true;
    };
  };

  # The worker may start the fixer, and nothing else.
  security.polkit.enable = true;
  security.polkit.extraConfig = ''
    polkit.addRule(function(action, subject) {
      if (action.id == "org.freedesktop.systemd1.manage-units" &&
          action.lookup("unit") == "flake-bot-fixer.service" &&
          action.lookup("verb") == "start" &&
          subject.user == "flake-bot") {
        return polkit.Result.YES;
      }
    });
  '';

  # The worker's metrics (the state of its newest runs, read from Temporal),
  # pushed to Prometheus by Vector; the alerts are in
  # k8s/manifests/prometheus/rules/flake-bot.yaml.
  homelab.metrics.sources.flake_bot = {
    type = "prometheus_scrape";
    endpoints = [ "http://127.0.0.1:9478/metrics" ];
    scrape_interval_secs = 60;
  };
  homelab.metrics.transforms.flake_bot_metrics = {
    type = "remap";
    inputs = [ "flake_bot" ];
    source = ''
      .tags.job = "flake-bot"
      .tags.hostname = "${config.networking.hostName}"
    '';
  };
  homelab.metrics.sinkInputs = [ "flake_bot_metrics" ];
}
