{ config, lib, pkgs, inputs, ... }:
# Framework Desktop (AMD Ryzen AI MAX+ 395) running headless as a server.
{
  imports = [
    ./hardware-configuration.nix
    ../../modules/core/nixos-common.nix
    ../../modules/core/server-base.nix
    ../../modules/core/nix-builder.nix
    ../../modules/services/pki-dns-cert.nix
    ../../modules/services/spire-agent.nix
    ../../modules/services/flake-bot.nix
    ../../modules/services/factory-heavy.nix
    ../../modules/containers/garage.nix
    ../../modules/microvm/flake-fixer.nix
    ../../modules/microvm/factory-heavy.nix
    ./corpus-search.nix
  ];

  networking.hostName = "wabbajack";

  # Build helper for talos (modules/core/nix-builder.nix), its only one.
  # Ceph at -j32 peaked at 64 GB here, so 2 jobs x 16 cores fit under 96G with
  # room for garage. llama.cpp (below) takes ~40 GB too: 96G is a cap, and a
  # build that nears it at the same time can run the host out of memory.
  homelab.nixBuilder.memoryMax = "96G";
  homelab.nixBuilder.cores = 16;
  # Required so the garage container (on vmbr0) can route to its peer's
  # delegated /64 — crosses interfaces, needs IPv6 forwarding.
  homelab.network.ipv6Forward = true;

  # Bridge for the garage nspawn container to get LAN access (IPv6 auto-derived
  # from lan-hosts.nix). Mirrors lydia's setup.
  homelab.network.bridge = {
    name = "vmbr0";
    interface = "enp191s0";
    ipv4 = {
      address = "10.28.1.10/16";
      gateway = "10.28.0.1";
    };
    # wabbajack's own LAN identity is the static 2001:470:482f::10
    # (lan-hosts.nix). suppressSlaac stops networkd adding a second, dynamic
    # LAN-/64 address on top of it.
    ipv6.suppressSlaac = true;
    # The garage container lives in the delegated 2001:470:482f:202::/64.
    # Carry that /64's gateway on vmbr0 so the container's hostBridgeAddress
    # next-hop resolves and the router's on-link route for the /64
    # (modules/router/lan-ipv6.nix) NDP-resolves to us.
    ipv6.extraAddresses = [ "2001:470:482f:202::1/64" ];
  };

  fileSystems."/fast/garage" = {
    device = "/dev/disk/by-label/fast";
    fsType = "btrfs";
    options = [ "compress=zstd" "subvol=@garage" "nofail" ];
  };

  # --- Garage S3 (nspawn container, IPv6-only) ---
  # Second node of the two-node RF=2 cluster; lydia runs the other (aboleth).
  nspawn.garage = {
    hostBridge = "vmbr0";
    localAddress6 = "2001:470:482f:202::2/64";
    hostBridgeAddress = "2001:470:482f:202::1";
    dataPath = "/fast/garage";
    hostname = "wabbajack";
    capacity = "1.5T";
    replicationFactor = 2;
    tls.enable = true;
    peers = [ "1f19395c7b916da44c6acff1a831ddbf7fc294a020b071704f04b6d17a0277dc@[2001:470:482f:200::2]:3901" ];
  };

  # btop built with ROCm SMI so it shows the iGPU; the plain btop in
  # nixos-common has no AMD GPU support. hiPrio wins the bin/btop collision.
  environment.systemPackages = [ (lib.hiPrio pkgs.btop-rocm) ];

  # The amdgpu GTT limit defaults to about half of RAM (~62 GB). Raise it to
  # ~124 GiB so llama.cpp (below) can hold its weights and KV cache on the
  # iGPU with room to grow to a larger model.
  boot.kernelParams = [
    "amdgpu.gttsize=126976"
    "ttm.pages_limit=32505856"
    "ttm.page_pool_size=32505856"
  ];

  # Qwen4-35B-A3B (35B MoE, 3B active) on the iGPU through Vulkan, served to
  # litellm as qwen4-35b-a3b-wabbajack (k8s/manifests/litellm/configmap.yaml).
  # llama-server pulls the GGUF and its mmproj (image input) from Hugging Face
  # into /var/cache/llama-cpp on first start. Mainline Vulkan (RADV) matched
  # or beat ROCm builds on Strix Halo for this model; decoding is bound by
  # memory bandwidth.
  services.llama-cpp = {
    enable = true;
    # nixpkgs has v1.1.0, which predates Qwen4 support (ggml-org/llama.cpp#33626).
    package = pkgs.llama-cpp-vulkan.overrideAttrs {
      version = "1.1.1";
      src = pkgs.fetchFromGitHub {
        owner = "ggml-org";
        repo = "llama.cpp";
        tag = "v1.1.1";
        hash = "sha256-TbaztJwADE4M3BsdAQ/tz44UuzHWDRU6uWZWInzjgLw=";
      };
      npmDepsHash = "sha256-ogXf1Ay3TnCLbkMcXVHdZhxL3PzJdlMT+RyXpcy/Qrw=";
    };
    openFirewall = true;
    settings = {
      host = "::";
      port = 8080;
      hf-repo = "unsloth/Qwen4-35B-A3B-GGUF:UD-Q4_K_XL";
      alias = "qwen4-35b-a3b-wabbajack";
      ctx-size = 262144;
      n-gpu-layers = 999;
      flash-attn = "on";
      # The per-layer token embedding ("engram") table is a lookup, not a
      # matmul: keep it in mmapped CPU memory instead of GTT.
      override-tensor = "per_layer_token_embd=CPU";
      load-mode = "mmap";
      lazy-mode = "on";
      # Self-speculation with the model's own MTP head: ~44 -> ~64 tok/s on
      # Strix Halo with 2 draft tokens.
      spec-type = "draft-mtp";
      spec-draft-n-max = 2;
      parallel = 1;
      jinja = true;
      metrics = true;
      # Qwen's recommended thinking-mode sampling (model card).
      temp = 1.0;
      top-p = 0.95;
      top-k = 20;
      min-p = 0.0;
    };
  };
  systemd.services.llama-cpp = {
    # The first start downloads the model.
    wants = [ "network-online.target" ];
    after = [ "network-online.target" ];
    # Mesa writes its shader cache under $XDG_CACHE_HOME; $HOME is unwritable.
    environment.XDG_CACHE_HOME = "/var/cache/llama-cpp";
    # DynamicUser needs the render group to open /dev/dri/renderD128.
    serviceConfig.SupplementaryGroups = [ "render" "video" ];
  };

  assertions = [{
    # 2027-03-01 UTC. Past it, check nixpkgs' llama-cpp: drop the override
    # above once it is v1.1.1 or newer, or move this date out deliberately.
    assertion = lib.max inputs.self.lastModified inputs.nixpkgs.lastModified < 1803859200;
    message = "wabbajack: the llama.cpp v1.1.1 override is past its 2027-03-01 review date; remove it if nixpkgs has caught up, or extend the deadline.";
  }];

  boot.binfmt.emulatedSystems = [ "aarch64-linux" ];

  systemd.targets.sleep.enable = false;
  systemd.targets.suspend.enable = false;
  systemd.targets.hibernate.enable = false;
  systemd.targets.hybrid-sleep.enable = false;

  # Pinned so /home ownership stays stable across reinstalls.
  users.users.ngarvey.uid = 1000;

  system.stateVersion = "25.11";
}
