# agents outputs: sandbox images and OpenShell provider profiles for the
# agents run on the OpenShell gateway, the desired state built from
# agents/declaration.nix, agents-apply, which publishes it, the images of
# agents-worker, which runs the chat sessions, and of agent-token, the token
# service for sandbox credentials, and of Habit Helper's PostgREST, and the
# habit and habit-admin CLIs, and pi-box (agents/pi-box/), and the factory's
# light worker image and litellm profile (agents/factory-light/).
# Imported by the root flake.nix.
{ self, nixpkgs, ... }:
let
  system = "x86_64-linux";
  pkgs = nixpkgs.legacyPackages.${system};
  lib = nixpkgs.lib;

  # The pi in every image that runs it (the agent types' and pi-box's), and
  # the profiles that let it out name its node, so all of them follow this one
  # binding.
  pi = pkgs.pi-coding-agent;

  # piNode: the path of the node pi runs under, as the sandbox sees it (the
  # exe that opens a connection): the node pi's wrapper execs, resolved past
  # symlinks. Read from pi's own wrapper, so it is whatever node pi was built
  # with. Fails the build if the wrapper stops exec'ing a node.
  piNode = pkgs.runCommand "pi-node" { } ''
    node=$(sed -n 's|^exec "\(/nix/store/[^"]*/bin/node\)" .*|\1|p' ${pi}/bin/.pi-wrapped)
    if [ -z "$node" ]; then
      echo "pi-node: ${pi}/bin/.pi-wrapped execs no node" >&2
      exit 1
    fi
    readlink -f "$node" | tr -d '\n' > $out
  '';

  # piNodeProfile <name> <template>: a provider profile whose binaries entry is
  # piNode.
  piNodeProfile = name: template: pkgs.runCommand name { } ''
    substitute ${template} $out --replace-fail @node@ "$(cat ${piNode})"
  '';

  # imageRunsPi <name> <image>: checks that the image's pi, the only
  # pi-coding-agent in it, is `pi`, the one the profiles name the node of, so
  # the image and the profiles agents-apply publishes with it cannot disagree.
  imageRunsPi = name: image: pkgs.runCommand "${name}-runs-pi" { } ''
    mkdir image
    tar -xf ${image} -C image
    found=$(for layer in image/*/layer.tar image/*.tar; do
      [ -f "$layer" ] && tar -tPf "$layer"
    done | sed -n 's|^[./]*\(nix/store/[^/]*-pi-coding-agent-[^/]*\)/.*|/\1|p' | sort -u)
    if [ "$found" != "${pi}" ]; then
      echo "${name}: its pi is not agents/outputs.nix's ${pi}; it has: ''${found:-none}" >&2
      exit 1
    fi
    touch $out
  '';
  litellmProfile = piNodeProfile "litellm-profile.yaml" ./litellm-profile.yaml;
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
  piBoxImage = import ./pi-box/image.nix { inherit pkgs pi; };
  # Tagged like agents-apply tags the agent types' images: by store hash.
  piBoxImageRef = "oci.garvey.sh/pi-box:${builtins.substring 11 32 piBoxImage.outPath}";
  piBoxPolicy = pkgs.runCommand "pi-box-policy.json" { nativeBuildInputs = [ pkgs.remarshal ]; } ''
    remarshal --if yaml --of json ${./pi-box/policy.yaml} $out
  '';
  piBoxBin = pkgs.writeShellApplication {
    name = "pi-box";
    runtimeInputs = [ self.packages.${system}.openshell piBoxCreate pkgs.skopeo pkgs.git pkgs.gnutar pkgs.jq ];
    text = ''
      PI_BOX_IMAGE=${piBoxImageRef}
      PI_BOX_IMAGE_ARCHIVE=${piBoxImage}
      PI_BOX_POLICY=${piBoxPolicy}
      PI_BOX_MODELS=${./pi-box/models.json}
      PI_BOX_SETTINGS=${./pi-box/settings.json}
      PI_BOX_NODE=$(cat ${piNode})
    '' + builtins.readFile ./pi-box/pi-box.sh;
  };
  piBoxImageRunsPi = imageRunsPi "pi-box-image" piBoxImage;
  # The command and its bash completion. It is built only if its image runs
  # the pi the profiles name the node of (piBoxImageRunsPi).
  piBox = pkgs.symlinkJoin {
    name = "pi-box";
    paths = [ piBoxBin ];
    postBuild = ''
      : ${piBoxImageRunsPi}
      install -Dm644 ${./pi-box/completion.bash} $out/share/bash-completion/completions/pi-box
    '';
    meta.mainProgram = "pi-box";
  };

  # The factory's light workers (agents/factory-light/): one image for all of
  # them, and their own litellm profile, built from the same pi package. Its
  # binaries are the node pi's wrapper execs, as written there and resolved
  # past symlinks, so the profile names the node this image's pi runs.
  factoryLightPi = pi;
  factoryLightImage = import ./factory-light/image.nix { inherit pkgs; pi = factoryLightPi; };
  factoryLitellmProfile = pkgs.runCommand "factory-litellm-profile.yaml" { } ''
    node=$(grep -o '/nix/store/[^"/ ]*/bin/node' ${factoryLightPi}/bin/.pi-wrapped | head -n 1)
    [ -x "$node" ] || { echo "no node found in pi's wrapper" >&2; exit 1; }
    resolved=$(readlink -f "$node")
    binaries="  - $node"
    [ "$resolved" = "$node" ] || binaries="$binaries"$'\n'"  - $resolved"
    sed -e 's/^id: litellm$/id: factory-litellm/' \
        -e 's/^display_name: litellm$/display_name: litellm (factory)/' \
        -e "/^  - @node@$/{r /dev/stdin
    d}" ${./litellm-profile.yaml} <<< "$binaries" > $out
    grep -q '^id: factory-litellm$' $out
    ! grep -q @node@ $out
  '';

  # What a declaration can refer to.
  images.browser = import ./browser/image.nix { inherit pkgs pi; };
  images.habitHelper = import ./habit-helper/image.nix { inherit pkgs pi; habit = habitCli; };
  images.habitAdmin = import ./habit-admin/image.nix { inherit pkgs pi; habitAdmin = habitAdminCli; };
  images.factoryLight = factoryLightImage;
  profiles.litellm = litellmProfile;
  profiles.habitData = habitDataProfile;
  profiles.habitAdminApi = habitAdminApiProfile;
  profiles.alpinePackages = ./pi-box/alpine-profile.yaml;
  profiles.browserMcp = piBoxBrowserMcpProfile;
  profiles.factoryLitellm = factoryLitellmProfile;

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
    browser-agent-image = images.browser;
    habit-helper-image = images.habitHelper;
    litellm-profile = litellmProfile;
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
    factory-light-image = factoryLightImage;
    factory-litellm-profile = factoryLitellmProfile;
    # Pushed as oci.garvey.sh/habit-helper-postgrest:<tag> and run by
    # k8s/manifests/habit-helper/deployment.yaml.
    habit-helper-postgrest-image = import ./habit-helper/postgrest-image.nix { inherit pkgs; };
  };

  checks.${system} = {
    agents-declaration-test = import ./declaration-test.nix { inherit pkgs lib images desiredState; };
    agents-go-tests = agentsGo;
    habit-cli-tests = habitCli;
    habit-admin-cli-tests = habitAdminCli;
    # Every image with pi runs the pi the profiles name the node of.
    pi-box-image-runs-pi = piBoxImageRunsPi;
    browser-agent-image-runs-pi = imageRunsPi "browser-agent-image" images.browser;
    habit-helper-image-runs-pi = imageRunsPi "habit-helper-image" images.habitHelper;
    habit-admin-image-runs-pi = imageRunsPi "habit-admin-image" images.habitAdmin;
    factory-light-image-runs-pi = imageRunsPi "factory-light-image" images.factoryLight;
  };
}
