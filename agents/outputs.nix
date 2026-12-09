# agents outputs: sandbox images and OpenShell provider profiles for the
# agents run on the OpenShell gateway, the desired state built from
# agents/declaration.nix, agents-apply, which publishes it, the images of
# agents-worker, which runs the chat sessions, and of agent-token, the token
# service for sandbox credentials, and of Habit Helper's PostgREST, and the
# habit and habit-admin CLIs, and pi-box (agents/pi-box/).
# Imported by the root flake.nix.
{ self, nixpkgs, ... }:
let
  system = "x86_64-linux";
  pkgs = nixpkgs.legacyPackages.${system};
  lib = nixpkgs.lib;

  # piNodeProfile <name> <template>: a provider profile whose binaries entry is
  # the exe that opens the connection: the node that pi's wrapper execs,
  # resolved past symlinks (the pi and browser agent types and pi-box all run
  # pkgs.pi-coding-agent). Fails the build if pi stops running under
  # pkgs.nodejs.
  piNodeProfile = name: template: pkgs.runCommand name { } ''
    grep -qF '${pkgs.nodejs}/bin/node' ${pkgs.pi-coding-agent}/bin/.pi-wrapped
    node=$(readlink -f ${pkgs.nodejs}/bin/node)
    substitute ${template} $out --replace-fail @node@ "$node"
  '';
  piLitellmProfile = piNodeProfile "pi-agent-litellm-profile.yaml" ./pi/litellm-profile.yaml;
  piBoxBrowserMcpProfile = piNodeProfile "pi-box-browser-mcp-profile.yaml" ./pi-box/browser-mcp-profile.yaml;

  # The habit CLI, Habit Helper's only way to its data; its build runs the
  # integration test against PostgREST with this schema.
  habitCli = pkgs.callPackage ../packages/agents/habit-cli.nix {
    agents = agentsGo;
    schema = ./habit-helper/schema;
  };

  # The habit-data profile's binaries entry: the habit CLI, resolved past
  # symlinks (the sandbox matches the exe a connection comes from).
  habitDataProfile = pkgs.runCommand "habit-data-profile.yaml" { } ''
    habit=$(readlink -f ${lib.getExe habitCli})
    substitute ${./habit-helper/habit-data-profile.yaml} $out --replace-fail @habit@ "$habit"
  '';

  # The habit-admin CLI, the habit-admin agent's way to the bridge's admin
  # API.
  habitAdminCli = pkgs.callPackage ../packages/agents/habit-admin-cli.nix {
    agents = agentsGo;
  };

  # The habit-admin-api profile's binaries entry: the habit-admin CLI,
  # resolved past symlinks, like habit-data's.
  habitAdminApiProfile = pkgs.runCommand "habit-admin-api-profile.yaml" { } ''
    cli=$(readlink -f ${lib.getExe habitAdminCli})
    substitute ${./habit-admin/admin-api-profile.yaml} $out --replace-fail @habit-admin@ "$cli"
  '';

  # pi-box (agents/pi-box/): interactive pi sessions in OpenShell sandboxes,
  # started by hand from a workstation. pi-box-create is its one step the
  # openshell CLI cannot do (packages/agents/cmd/pi-box-create).
  piBoxCreate = pkgs.callPackage ../packages/agents/pi-box-create.nix { };
  piBoxImage = import ./pi-box/image.nix { inherit pkgs; };
  # Tagged like agents-apply tags the agent types' images: by store hash.
  piBoxImageRef = "oci.garvey.sh/pi-box:${builtins.substring 11 32 piBoxImage.outPath}";
  piBoxPolicy = pkgs.runCommand "pi-box-policy.json" { nativeBuildInputs = [ pkgs.remarshal ]; } ''
    remarshal --if yaml --of json ${./pi-box/policy.yaml} $out
  '';
  piBoxBin = pkgs.writeShellApplication {
    name = "pi-box";
    runtimeInputs = [ self.packages.${system}.openshell piBoxCreate pkgs.skopeo pkgs.git pkgs.gnutar ];
    text = ''
      PI_BOX_IMAGE=${piBoxImageRef}
      PI_BOX_IMAGE_ARCHIVE=${piBoxImage}
      PI_BOX_POLICY=${piBoxPolicy}
    '' + builtins.readFile ./pi-box/pi-box.sh;
  };
  # The command and its bash completion.
  piBox = pkgs.symlinkJoin {
    name = "pi-box";
    paths = [ piBoxBin ];
    postBuild = ''
      install -Dm644 ${./pi-box/completion.bash} $out/share/bash-completion/completions/pi-box
    '';
    meta.mainProgram = "pi-box";
  };

  # What a declaration can refer to.
  images.pi = import ./pi/image.nix { inherit pkgs; };
  images.browser = import ./browser/image.nix { inherit pkgs; };
  images.habitHelper = import ./habit-helper/image.nix { inherit pkgs; habit = habitCli; };
  images.habitAdmin = import ./habit-admin/image.nix { inherit pkgs; habitAdmin = habitAdminCli; };
  profiles.piLitellm = piLitellmProfile;
  profiles.habitData = habitDataProfile;
  profiles.habitAdminApi = habitAdminApiProfile;
  profiles.alpinePackages = ./pi-box/alpine-profile.yaml;
  profiles.browserMcp = piBoxBrowserMcpProfile;

  # evalAgents <module>: the declaration evaluated against agents/schema.nix.
  evalAgents = declaration: lib.evalModules {
    modules = [ ./schema.nix declaration ];
    specialArgs = { inherit images profiles; };
  };
  desiredState = declaration:
    import ./desired-state.nix { inherit pkgs lib; inherit (evalAgents declaration) config; };

  # packages/agents: agents-apply and agents-worker, tested by its build.
  agentsGo = pkgs.callPackage ../packages/agents { };

  # Pushed as oci.garvey.sh/agents-worker:<tag>, the tag being the package's
  # store hash, and run by k8s/manifests/agents/deployment.yaml.
  agentsWorkerImage = pkgs.dockerTools.buildLayeredImage {
    name = "agents-worker";
    tag = builtins.substring 11 32 agentsGo.outPath;
    contents = pkgs.buildEnv {
      name = "image-root";
      # cacert: RGW's certificate is a public one.
      paths = [ agentsGo pkgs.cacert ];
      pathsToLink = [ "/bin" "/etc" ];
    };
    config = {
      Entrypoint = [ "/bin/agents-worker" ];
      # The Deployment's fsGroup and spiffe-helper's runAsUser match it.
      User = "1000:1000";
    };
  };

  # Pushed as oci.garvey.sh/agent-token:<tag>, tagged like agents-worker, and
  # run by k8s/manifests/agents/agent-token-deployment.yaml. cacert: oauth2
  # grants fetch tokens from Authelia, whose certificate is a public one.
  agentTokenImage = pkgs.dockerTools.buildLayeredImage {
    name = "agent-token";
    tag = builtins.substring 11 32 agentsGo.outPath;
    contents = pkgs.buildEnv {
      name = "image-root";
      paths = [ agentsGo pkgs.cacert ];
      pathsToLink = [ "/bin" "/etc" ];
    };
    config = {
      Entrypoint = [ "/bin/agent-token" ];
      User = "1000:1000";
    };
  };

  # `nix run .#agents-apply [-- --dry-run]`: publishes agents/declaration.nix
  # with the CLIs it drives, the openshell one at the gateway's version.
  agentsApply = pkgs.writeShellApplication {
    name = "agents-apply";
    runtimeInputs = [ self.packages.${system}.openshell pkgs.skopeo pkgs.kubectl ];
    text = ''
      exec ${lib.getExe agentsGo} --state ${desiredState ./declaration.nix} "$@"
    '';
  };
in
{
  packages.${system} = {
    pi-agent-image = images.pi;
    browser-agent-image = images.browser;
    habit-helper-image = images.habitHelper;
    pi-agent-litellm-profile = piLitellmProfile;
    agents-desired-state = desiredState ./declaration.nix;
    agents-apply = agentsApply;
    agents-worker-image = agentsWorkerImage;
    agent-token-image = agentTokenImage;
    habit-data-profile = habitDataProfile;
    habit-cli = habitCli;
    habit-admin-image = images.habitAdmin;
    habit-admin-api-profile = habitAdminApiProfile;
    habit-admin-cli = habitAdminCli;
    pi-box = piBox;
    pi-box-image = piBoxImage;
    pi-box-create = piBoxCreate;
    # Pushed as oci.garvey.sh/habit-helper-postgrest:<tag> and run by
    # k8s/manifests/habit-helper/deployment.yaml.
    habit-helper-postgrest-image = import ./habit-helper/postgrest-image.nix { inherit pkgs; };
  };

  checks.${system} = {
    agents-declaration-test = import ./declaration-test.nix { inherit pkgs lib images desiredState; };
    agents-go-tests = agentsGo;
    habit-cli-tests = habitCli;
    habit-admin-cli-tests = habitAdminCli;
  };
}
