# The WoW corpus search models (ait nix-vuUmz.14): Qwen3-Embedding-4B on
# :8081 and Qwen3-Reranker-0.6B fine-tuned on the corpus (Q8_0) on :8082,
# as two more llama-server instances beside services.llama-cpp, on the iGPU
# through Vulkan. The embedder was chosen by the bake-off in nix-vuUmz.13, the
# reranker in nix-vuUmz.18; litellm fronts them
# (k8s/manifests/litellm/configmap.yaml).
{ config, lib, pkgs, ... }:
let
  llama = config.services.llama-cpp.package;

  hf = repo: rev: file: hash: pkgs.fetchurl {
    url = "https://huggingface.co/${repo}/resolve/${rev}/${file}";
    name = lib.replaceStrings [ "/" ] [ "-" ] file;
    inherit hash;
  };

  # Qwen's own GGUF, used as published.
  embedder = hf "Qwen/Qwen3-Embedding-4B-GGUF" "f4602530db1d980e16da9d7d3a70294cf5c190be"
    "Qwen3-Embedding-4B-f16.gguf" "sha256-6LToXI/MJgedJ0GM+NahbfGgmJDLoJZjJKlygPkeeCw=";

  # The reranker: Qwen3-Reranker-0.6B fine-tuned on this corpus to score like
  # Qwen3-Reranker-4B (ait nix-vuUmz.18, packages/wow-corpus/reranker-distill),
  # converted with its scoring head and quantised to Q8_0. It is the one blob
  # of the OCI artifact oci.garvey.sh/models/qwen3-reranker-0.6b-wow:v1e2-q8_0,
  # which zot serves without credentials.
  reranker = pkgs.fetchurl {
    url = "https://oci.garvey.sh/v2/models/qwen3-reranker-0.6b-wow/blobs/sha256:b6d46f6d79d69b83763e574e14ff94221e22b94062d6ab08317bbd8ca8a1d99f";
    name = "qwen3-reranker-0.6b-wow-v1e2-q8_0.gguf";
    hash = "sha256-ttRvbXnWm4N2PldOFP+UIh4iuUBi1qsIMXu9jKih2Z8=";
  };

  # One llama-server instance, hardened like services.llama-cpp.
  instance = { description, port, args }: {
    inherit description;
    wantedBy = [ "multi-user.target" ];
    after = [ "network.target" ];
    environment.XDG_CACHE_HOME = "/var/cache/%N";
    serviceConfig = {
      ExecStart = lib.escapeShellArgs ([ "${llama}/bin/llama-server" "--host" "::" "--port" (toString port)
        "--n-gpu-layers" "999" "--metrics" ] ++ args);
      DynamicUser = true;
      CacheDirectory = "%N";
      SupplementaryGroups = [ "render" "video" ];
      Restart = "on-failure";
      RestartSec = 10;
      PrivateTmp = true;
      ProtectSystem = "strict";
      ProtectHome = true;
      NoNewPrivileges = true;
    };
  };
in
{
  systemd.services.corpus-embedder = instance {
    description = "Qwen3-Embedding-4B for the WoW corpus search";
    port = 8081;
    args = [ "-m" "${embedder}" "--alias" "qwen3-embedding-4b" "--embedding" "--pooling" "last"
      "-c" "32768" "-np" "8" "-b" "4096" "-ub" "4096" ];
  };
  systemd.services.corpus-reranker = instance {
    description = "Qwen3-Reranker-0.6B fine-tuned on the WoW corpus (Q8_0)";
    port = 8082;
    args = [ "-m" "${reranker}" "--alias" "qwen3-reranker-0.6b-wow" "--reranking"
      "-c" "32768" "-np" "8" "-b" "4096" "-ub" "4096" ];
  };
  networking.firewall.allowedTCPPorts = [ 8081 8082 ];
}
