{ config, inputs, lib, pkgs, ... }:

{
  imports = [
    ./hardware-configuration.nix
    ../../modules/desktop/common-workstation.nix
    ../../modules/desktop/umbriel.nix
    ../../modules/desktop/openscad.nix
    ../../modules/desktop/openbao-ssh-cert.nix
    ../../modules/desktop/wow/addons.nix
    ../../modules/llms/thinkrail.nix
    ../../modules/services/repo-backup.nix
    ../../modules/services/netconsole.nix
    ../../modules/networking/network-manager.nix
  ];

  networking = {
    hostName = "talos";
    hostId = "a4c946db";
  };

  boot = {
    loader.systemd-boot.enable = true;
    loader.efi.canTouchEfiVariables = true;

    kernelModules = [ "nvidia" "nvidia_drm" "nvidia_uvm" "nvidia_modeset" ];

    # PCIe ASPM leaves the RTX 5090's link in a low-power state the driver
    # trips over; keep the link out of L0s/L1 entirely.
    kernelParams = [ "pcie_aspm=off" ];

    binfmt.emulatedSystems = [ "aarch64-linux" ];
  };

  hardware.nvidia = {
    modesetting.enable = true;
    powerManagement.enable = true;
    powerManagement.finegrained = false;
    open = true;
    nvidiaSettings = true;
    # ninfer calls cudaStreamGetDevice while capturing CUDA graphs, which the
    # 595 (stable) driver rejects; upstream runs a 617 driver.
    package = config.boot.kernelPackages.nvidiaPackages.latest;
  };

  # Exposes the GPU to containers as the CDI device `nvidia.com/gpu=all`
  # (`docker run --device=nvidia.com/gpu=all ...`). `--gpus all` does not work:
  # the NixOS module wires CDI only, it installs no nvidia OCI runtime.
  hardware.nvidia-container-toolkit.enable = true;

  # The RTX 5090 drives the display. xserver itself stays off (Umbriel is a
  # Wayland compositor) — this only selects the DRM driver.
  services.xserver.videoDrivers = [ "nvidia" ];

  # The ninfer container runs here (RTX 5090; packages/ninfer/outputs.nix), so
  # pi is given its provider and can be pointed at it. DeepSeek stays the
  # default model.
  homelab.pi.ninfer.enable = true;

  # ninfer, for litellm in k3s (k8s/manifests/litellm/README.md, "ninfer").
  # It answers only calls with its API key.
  networking.firewall.allowedTCPPorts = [ 8080 ];

  # ThinkRail (modules/llms/thinkrail.nix), the pi IDE served to the browser.
  homelab.thinkrail.enable = true;

  # ~/local-drive on CephFS (modules/services/cephfs-mount.nix).
  homelab.cephfs.enable = true;

  homelab.umbriel.outputs = ''
    [output."ASUSTek COMPUTER INC XG27UQDMS W3LMAV000673"]
    mode = "3840x2160@240"
    scale = 1.5
    position = [0, 0]
    # VRR while a window is fullscreen, or whenever a window rule asks for it.
    vrr = "fullscreen"
  '';

  # talos builds every host's closure, some from source (ceph, vector). With
  # no swap, a build that outgrows RAM thrashes the whole machine into a hang
  # rather than being OOM-killed. MemoryMax confines the OOM kill to the
  # builds and leaves the desktop ~15 GB. With 24 cores per build, ceph and
  # vector compiling side by side peak right at the cap without an OOM kill.
  # max-jobs stays at 32, so many small derivations still run in parallel.
  systemd.services.nix-daemon.serviceConfig.MemoryMax = "75%";
  nix.settings.cores = 24;

  # Build helper (modules/core/nix-builder.nix, nix-oc1lr). It adds capacity
  # but is never required: talos keeps its own build slots and every
  # system-feature, so the helper being down only makes builds slower. The
  # daemon logs in with an OpenBao-signed certificate and trusts the helper by
  # its host certificate (docs/openbao.md). The helper fetches from the caches
  # itself (builders-use-substitutes) instead of receiving inputs from talos.
  nix.distributedBuilds = true;
  nix.settings.builders-use-substitutes = true;
  nix.buildMachines = [
    {
      # 32 threads, 125 GB; binfmt lets it build aarch64. Nix always offers a
      # build to a free helper slot before building locally, so with a single
      # helper talos takes everything past these two jobs.
      hostName = "wabbajack";
      systems = [ "x86_64-linux" "aarch64-linux" ];
      protocol = "ssh-ng";
      sshUser = "nix-ssh";
      # Signed as nix-ssh by OpenBao (modules/desktop/openbao-ssh-cert.nix).
      sshKey = "/var/lib/nix-builder-ssh/id_ed25519";
      maxJobs = 2;
      speedFactor = 4;
      supportedFeatures = [ "big-parallel" "nixos-test" "benchmark" "kvm" ];
    }
  ];
  # An unreachable helper costs ~5s before Nix moves on; one that dies
  # mid-build is noticed in ~30s rather than at TCP's timeout.
  programs.ssh.extraConfig = ''
    Host wabbajack
      ConnectTimeout 5
      ServerAliveInterval 15
      ServerAliveCountMax 2
  '';

  users.users.ngarvey.packages = with pkgs; [
    rsync
    # OpenShell CLI for the k3s gateway (packages/openshell/outputs.nix).
    inputs.self.packages.${pkgs.stdenv.hostPlatform.system}.openshell
    # Discord 1.0.171 loads its modules only when build_info.json sets
    # disableUpdater and localModulesRoot; without them it exits with "Cannot
    # find module 'discord_desktop_core'" (nixpkgs #587050).
    (discord.override {
      unwrappedDiscord = discord.unwrappedDiscord.overrideAttrs (old: {
        nativeBuildInputs = old.nativeBuildInputs ++ [ jq ];
        postInstall = (old.postInstall or "") + ''
          for app in $out/opt/*/; do
            jq --arg root "''${app}modules" '. + { disableUpdater: true, localModulesRoot: $root }' \
              "$app/resources/build_info.json" > build_info.json
            install -m444 build_info.json "$app/resources/build_info.json"
          done
        '';
      });
    })
  ];

  assertions = [{
    # nixpkgs #596428 sets localModulesRoot in the package itself; once our
    # nixpkgs has it, this override is redundant.
    assertion = !(lib.hasInfix "localModulesRoot"
      (builtins.readFile "${inputs.nixpkgs}/pkgs/by-name/di/discord/linux.nix"));
    message = "talos: nixpkgs now fixes Discord's module loading (#596428); drop the discord override in hosts/talos/configuration.nix and use pkgs.discord.";
  }];

  system.stateVersion = "25.11";
}
