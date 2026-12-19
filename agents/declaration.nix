# Agent types published to the k8s OpenShell gateway by agents-apply; the
# options are in agents/schema.nix. Sandboxes of these types are made by the
# agents worker, one per conversation, in the workspace below.
{ images, profiles, ... }:
{
  gateway = "k8s";
  workspace = "agents";

  profiles.litellm = profiles.litellm;
  providers.litellm.profile = "litellm";

  # Habit Helper's data through PostgREST; only habit-helper sandboxes get
  # a token for it (k8s/manifests/habit-helper).
  profiles.habit-data = profiles.habitData;
  providers.habit-data.profile = "habit-data";

  # The Matrix bridge's admin API, Habit Helper's admin commands; only
  # habit-admin sandboxes get a token for it (k8s/manifests/agents).
  profiles.habit-admin-api = profiles.habitAdminApi;
  providers.habit-admin-api.profile = "habit-admin-api";

  # Alpine's package mirror, for apk in pi-box sandboxes (agents/pi-box/).
  # No agent type uses it: pi-box attaches it to the sandboxes it makes.
  profiles.alpine-packages = profiles.alpinePackages;
  providers.alpine-packages.profile = "alpine-packages";

  # The browser-sessions MCP, for pi-box sandboxes that ask for it (`pi-box
  # new --browser`) and for the browser type; its token comes from agent-token
  # (grants pi-browser-mcp and browser-browser-mcp).
  profiles.browser-mcp = profiles.browserMcp;
  providers.browser-mcp.profile = "browser-mcp";

  # Browse tasks (epic nix-4mZOl): one sandbox per task, made and deleted by
  # the BrowseTask workflow (packages/agents/internal/browse), never by a
  # chat. pi drives the browser-sessions MCP and answers once.
  types.browser = {
    image = images.browser;
    policy = ./browser/policy.yaml;
    providers = [ "litellm" "browser-mcp" ];
  };

  # The software factory's light workers (factory/, ait nix-eWI6l.3.3): one
  # type per role, all on the same image and policy, so each role's sandboxes
  # get that role's litellm key from agent-token (/agent/factory-<role>/).
  # Their sandboxes are made, stopped and deleted by the factory's light
  # runner (packages/factory/lightrunner), never by a chat. factory-litellm
  # is litellm's profile with the node of this image's pi.
  profiles.factory-litellm = profiles.factoryLitellm;
  providers.factory-litellm.profile = "factory-litellm";
  types.factory-foreman = {
    image = images.factoryLight;
    policy = ./factory-light/policy.yaml;
    providers = [ "factory-litellm" "alpine-packages" ];
  };
  types.factory-cold-reader = {
    image = images.factoryLight;
    policy = ./factory-light/policy.yaml;
    providers = [ "factory-litellm" "alpine-packages" ];
  };
  types.factory-judge = {
    image = images.factoryLight;
    policy = ./factory-light/policy.yaml;
    providers = [ "factory-litellm" "alpine-packages" ];
  };

  # Habit Helper (epic nix-psvkl): tracks the user's habits and supports them,
  # through the habit CLI. Wake-ups back off from daily while the user is
  # silent: 1d, 1d, 1d, 3d, then 7d.
  types.habit-helper = {
    image = images.habitHelper;
    policy = ./habit-helper/policy.yaml;
    providers = [ "litellm" "habit-data" ];
    session.defaultWakeup = "24h";
    session.timezone = "America/Los_Angeles";
  };

  # Habit Admin (nix-LAjpH.6): the user's plain-words console for Habit
  # Helper's habits and wake-ups, through the habit-admin CLI. No wake-ups:
  # it only answers.
  types.habit-admin = {
    image = images.habitAdmin;
    policy = ./habit-admin/policy.yaml;
    providers = [ "litellm" "habit-admin-api" ];
  };
}
