# pi, a terminal coding agent, wired end to end for the ngarvey user: the
# package, its settings.json, its hosted-LLM credentials and the model list for
# the self-hosted inference servers: the `wabbajack` provider on every
# workstation (wabbajack runs no inference server at present, so it has no
# backend), plus the local ninfer server on a host that runs one.
#
# Also installs pi-box, which runs pi in an OpenShell sandbox instead.
#
# Wired in via modules/desktop/common-workstation.nix, so every workstation gets
# it. The only per-host knob is homelab.pi.ninfer.enable. The home-manager NixOS
# module this depends on arrives from modules/home/ngarvey.nix, imported
# alongside this one there.
#
# Four things about pi.nix (the upstream flake) that shape what this module can
# do, all from its coding-agent/options.nix:
#   - It installs pi by wrapping the binary in a shell script that carries the
#     settings, models and environment. Config and package therefore cannot be
#     split, which is why pi comes from home-manager rather than
#     environment.systemPackages like every other workstation program.
#   - `settings` is jq-merged into the existing settings.json on every launch
#     rather than symlinked, so pi's own writes to that file (lastChangelogVersion,
#     an in-app theme switch) survive. The keys set below are put back each launch.
#   - `mcp` is jq-merged into ~/.pi/agent/mcp.json the same way: the MCP
#     servers pi reaches (the browser-sessions gateway module, signed in with
#     pi's own OAuth).
#   - `models` is installed only when ~/.pi/agent/models.json does not exist; it
#     never overwrites one. After editing pi-models.json, delete that file
#     to pick the change up.
#
# The hosted-provider API keys in secrets/llm-api-keys.yaml are the only
# credentials managed here: DeepSeek, Fireworks and OpenAI, all of which pi has
# a built-in provider and model catalog for, so the key in the environment is
# all they need, and a Bedrock API key for the amazon-bedrock provider. Its one
# model, Amazon Ergo, is not in pi's catalog and is listed in pi-models.json.
# So is DeepSeek V4.1 Flash 1214 on Fireworks, newer than pi's catalog; drop
# its entry once the catalog has it.
# The Bedrock key is a long-term key with an expiry; renew it at
# https://us-east-1.console.aws.amazon.com/bedrock-runtime/api-keys?region=us-east-1
# and replace bedrock-api-key in the sops file. pi's other providers live in
# ~/.pi/agent/auth.json, which pi owns and nix does not touch.

{ config, lib, pkgs, inputs, ... }:

let
  cfg = config.homelab.pi;

  # pi-models.json lists every self-hosted provider; ninfer is dropped
  # on hosts that do not run it.
  models = lib.importJSON ./pi-models.json;
  hostModels = models // {
    providers = lib.filterAttrs (name: _: name != "ninfer" || cfg.ninfer.enable) models.providers;
  };

  # pi from the pi.nix flake, its sources patched. pi.nix's package takes
  # `patch`, a script its build runs in the pi source tree (pi.nix's own
  # patch.nix); ours runs that one, then applies our patches.
  pi = inputs.pi-nix.packages.${pkgs.stdenv.hostPlatform.system}.coding-agent.override (prev: {
    patch = pkgs.writeShellApplication {
      name = "pi-patch";
      runtimeInputs = [ pkgs.patch ];
      text = ''
        ${lib.getExe' prev.patch "pi-patch"}
        # Fireworks rejects the tools-only system message pi sends Kimi models
        # when tool_search loads a tool mid-session.
        patch -p1 --forward < ${../../patches/pi-kimi-tool-message-content.patch}
        # Show whole model names in the list that completes `/model <text>`.
        patch -p1 --forward < ${../../patches/pi-model-completion-names.patch}
      '';
    };
  });
in
{
  options.homelab.pi = {
    enable = lib.mkEnableOption "the pi coding agent for the ngarvey user";

    ninfer.enable = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = ''
        Whether this host runs the local ninfer inference server that the
        `ninfer` provider in pi-models.json points at
        (http://127.0.0.1:8080/v1). When true the provider is included in the
        installed models.json, so it can be picked from pi's model list; when
        false it is left out rather than offering a model that can never
        answer. Either way the default model stays DeepSeek Flash.
      '';
    };
  };

  config = lib.mkIf cfg.enable {
    # pi reads its env file as the ngarvey user, so the secrets must be owned by
    # it.
    sops.secrets.deepseek-api-key = {
      sopsFile = ../../secrets/llm-api-keys.yaml;
      owner = "ngarvey";
    };

    sops.secrets.fireworks-api-key = {
      sopsFile = ../../secrets/llm-api-keys.yaml;
      owner = "ngarvey";
    };

    sops.secrets.openai-api-key = {
      sopsFile = ../../secrets/llm-api-keys.yaml;
      owner = "ngarvey";
    };

    sops.secrets.bedrock-api-key = {
      sopsFile = ../../secrets/llm-api-keys.yaml;
      owner = "ngarvey";
    };

    # The key the local ninfer server checks (k8s/manifests/litellm/README.md,
    # "ninfer"), read by the ninfer provider in pi-models.json.
    sops.secrets.ninfer-api-key = lib.mkIf cfg.ninfer.enable {
      sopsFile = ../../secrets/llm-api-keys.yaml;
      owner = "ngarvey";
    };

    # pi-box: pi in an OpenShell sandbox on k3s, for models trusted with none
    # of this machine's keys (agents/README.md, "pi-box").
    environment.systemPackages = [ inputs.self.packages.${pkgs.stdenv.hostPlatform.system}.pi-box ];

    home-manager.sharedModules = [ inputs.pi-nix.homeModules.default ];

    home-manager.users.ngarvey.programs.pi.coding-agent = {
      enable = true;
      package = pi;

      environment.DEEPSEEK_API_KEY.file = config.sops.secrets.deepseek-api-key.path;
      environment.FIREWORKS_API_KEY.file = config.sops.secrets.fireworks-api-key.path;
      environment.OPENAI_API_KEY.file = config.sops.secrets.openai-api-key.path;
      environment.AWS_BEARER_TOKEN_BEDROCK.file = config.sops.secrets.bedrock-api-key.path;
      environment.AWS_REGION.value = "us-east-1";
      environment.NINFER_API_KEY = lib.mkIf cfg.ninfer.enable {
        file = config.sops.secrets.ninfer-api-key.path;
      };

      models = pkgs.writeText "pi-models.json" (builtins.toJSON hostModels);

      settings = {
        theme = "dark";
        defaultThinkingLevel = "medium";
        defaultProvider = "deepseek";
        defaultModel = "deepseek-v4-flash";
      };

      # Merged into ~/.pi/agent/mcp.json on each launch, like settings.
      # browser: the browser-sessions module of the MCP gateway
      # (k8s/manifests/mcp-browser). Deferred, so its 46 tools enter the
      # context only when tool_search loads them. Sign in once with
      # `pi mcp login browser` (Authelia client pi-browser); pi keeps and
      # refreshes the token in ~/.pi/agent/mcp-auth.json.
      mcp.mcpServers.browser = {
        url = "https://mcp.home.garvey.sh/browser/mcp";
        description = "Disposable Chromium browsers whose traffic exits the internet from a Linode in a region you pick: start_session, Playwright and computer-use tools, end_session.";
        exposure = "deferred";
        # start_session waits up to 50 s for a session to be ready.
        timeout = 120;
        oauth = {
          clientId = "pi-browser";
          scope = "openid offline_access";
        };
      };
    };
  };
}
