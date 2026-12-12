# NInfer inference engine (Qwen4-35B-A3B and other Qwen checkpoints, RTX 5090 / sm_120a). Imported by packages/outputs.nix.
{ nixpkgs, system }:
let
  # Upstream compiles for sm_120a and nothing else, so there is no point
  # pretending this builds anywhere but an x86_64 host with an RTX 5090.
  supportedSystems = [ "x86_64-linux" ];

  # legacyPackages carries no config, and the CUDA redistributables are
  # unfree — import nixpkgs directly so the build stays pure (no --impure,
  # no NIXPKGS_ALLOW_UNFREE).
  pkgsFor = system: import nixpkgs {
    inherit system;
    config.allowUnfree = true;
  };

  ninferFor = system:
    let
      pkgs = pkgsFor system;
      # 13.4 is upstream's development toolkit and stays at or under the
      # driver's advertised CUDA version (13.5 on talos). The default
      # cudaPackages (12.9) is too old.
      cuda = pkgs.cudaPackages_13_4;
    in
    cuda.backendStdenv.mkDerivation {
      pname = "ninfer";
      version = "0-unstable-2026-12-07";

      src = pkgs.fetchFromGitHub {
        owner = "Neroued";
        repo = "ninfer";
        rev = "dc60e8e94c3562386389b3ded024223e7000ffd1";
        hash = "sha256-mVhOHklZs6gLrV1dQ9NEjXoZQZax8KRLqK8VJM3kg1s=";
      };

      nativeBuildInputs = [
        pkgs.cmake
        pkgs.ninja
        pkgs.pkg-config
        cuda.cuda_nvcc
        # Puts /run/opengl-driver/lib on the runpath so the binaries find
        # the host's real libcuda.so.
        pkgs.autoAddDriverRunpath
      ];

      buildInputs = [
        cuda.cuda_cudart
        cuda.cuda_nvtx
        cuda.cuda_cccl
        cuda.cuda_profiler_api
        pkgs.ffmpeg
        pkgs.curl
        pkgs.libjpeg
        pkgs.hwloc
        pkgs.liburing
      ];

      cmakeFlags = [
        "-DNINFER_BUILD_APPS=ON"
        "-DBUILD_TESTING=OFF"
      ];

      # setupCudaHook appends its own -DCMAKE_CUDA_ARCHITECTURES after our
      # cmakeFlags and CMake honours the last -D on the command line, so
      # upstream's "only 120a is supported" guard fires unless the injected
      # value is rewritten rather than merely overridden.
      preConfigure = ''
        cmakeFlags="''${cmakeFlags//-DCMAKE_CUDA_ARCHITECTURES=[^ ]*/}"
        appendToVar cmakeFlags "-DCMAKE_CUDA_ARCHITECTURES=120a"
      '';

      # Upstream ships no install() rules; the build tree is the product.
      # The apps link the engine's shared libraries from lib/ through an
      # $ORIGIN/../lib runpath.
      installPhase = ''
        runHook preInstall
        install -Dm755 apps/ninfer       $out/bin/ninfer
        install -Dm755 apps/ninfer-serve $out/bin/ninfer-serve
        install -Dm755 apps/ninfer-perplexity $out/bin/ninfer-perplexity
        mkdir -p $out/lib
        cp -P lib/*.so* $out/lib/
        runHook postInstall
      '';

      meta = {
        description = "CUDA inference engine for selected Qwen checkpoints on RTX 5090";
        homepage = "https://github.com/Neroued/ninfer";
        license = nixpkgs.lib.licenses.asl20;
        platforms = supportedSystems;
      };
    };

  # The model artifact (34 GiB for Qwen4-35B-A3B) is host-specific, so it
  # stays out of the image. /models is bind-mounted and holds the artifact
  # and ninfer.toml, the serve config that picks the model and its settings
  # (upstream's examples/configs/ are the starting point). The config must
  # set server.host = "0.0.0.0" and port 8080. The CUDA driver is likewise
  # a host concern: the nvidia-container-toolkit CDI device injects the
  # driver libraries at the /run/opengl-driver/lib path the binaries
  # already carry on their runpath.
  #
  #   docker run -d --name ninfer --restart unless-stopped \
  #     --device nvidia.com/gpu=all -v /srv/models:/models:ro \
  #     -p 127.0.0.1:8080:8080 -p '[2001:470:482f::5]:8080:8080' \
  #     oci.garvey.sh/ninfer:<tag>
  #
  # On talos that runs Qwen4-35B-A3B for local pi and, on its LAN address,
  # for litellm (k8s/manifests/litellm/README.md, "ninfer"). Workstation
  # docker publishes on loopback unless given an address
  # (modules/desktop/common-workstation.nix), hence both -p. The image
  # tag (oci.garvey.sh/ninfer:<tag>) is applied by hand after `docker load`.
  #
  # The 5090 also drives talos's display, and ninfer takes all free VRAM but
  # memory_headroom at startup and never returns it. With 1GiB the desktop
  # ran out of window buffers within a minute, so talos's ninfer.toml keeps
  # 3GiB. What is left after the 20.2 GiB of weights and ~1.2 GiB of
  # runtime then bounds the rest: talos runs upstream's
  # rtx5090-qwen4-35b-a3b example with max_context = 262144 and
  # vision.memory_budget = "256MiB" (which reads a 1920x1080 image, ~2k
  # prompt tokens). One 262k context needs ~2.9 GiB of device KV, so 3GiB
  # is the most headroom it allows (4GiB fits only 131072, whatever the KV
  # dtype or concurrency). A config that does not fit fails at startup with
  # "routed_swiglu CPU: unsupported profile": the planner falls back to
  # CPU expert offload, which Qwen4 lacks. Stop ninfer before gaming; WoW
  # alone peaks at ~6.3 GiB.
  #
  # The engine reads only v3 artifacts; upstream's
  # tools/upgrade_ninfer_v2_to_v3.py converts an older download.
  dockerImageFor = system:
    let
      pkgs = pkgsFor system;
      ninfer = ninferFor system;
      imageRoot = pkgs.buildEnv {
        name = "image-root";
        paths = [
          ninfer
          pkgs.cacert
          pkgs.busybox
        ];
        pathsToLink = [ "/bin" "/etc" "/share" ];
      };
    in
    # Pushed as oci.garvey.sh/ninfer:<tag>, the tag being the package version
    # plus the image root's store hash, so a rebuild with new contents gets a
    # new tag.
    pkgs.dockerTools.buildLayeredImage {
      name = "ninfer";
      tag = "${ninfer.version}-${builtins.substring 11 7 imageRoot.outPath}";

      contents = imageRoot;

      fakeRootCommands = ''
        mkdir -p /models /tmp
        chmod 1777 /tmp
      '';
      enableFakechroot = true;

      config = {
        Cmd = [
          "/bin/ninfer-serve"
          "--config"
          "/models/ninfer.toml"
        ];
        ExposedPorts = { "8080/tcp" = { }; };
        Volumes = { "/models" = { }; };
        Env = [
          "SSL_CERT_FILE=${pkgs.cacert}/etc/ssl/certs/ca-bundle.crt"
        ];
      };
    };
in
{
  ninfer = ninferFor system;
  image = dockerImageFor system;
}
