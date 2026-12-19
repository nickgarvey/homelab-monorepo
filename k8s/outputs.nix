# k8s outputs: checks on the Kubernetes manifests that Nix can run (Vector's config for the log DaemonSet). Imported by the root flake.nix.
{ nixpkgs, ... }:
let
  pkgs = nixpkgs.legacyPackages.x86_64-linux;
  configmap = ./manifests/vector/configmap.yaml;
  tests = ./manifests/vector/tests/transforms.yaml;
  redact = ../modules/services/log-redact.vrl;
in
{
  # manifests/vector/configmap.yaml: its redact transform is an exact copy of
  # modules/services/log-redact.vrl (the hosts' vector-agent uses the
  # original), and its transforms pass tests/transforms.yaml. pkgs.vector is
  # the version the DaemonSet's image pins.
  checks.x86_64-linux.vector-k8s-config = pkgs.runCommand "vector-k8s-config" {
    nativeBuildInputs = [ pkgs.yq-go pkgs.vector ];
  } ''
    yq -r '.data."transforms.yaml"' ${configmap} > transforms.yaml
    ${if builtins.pathExists redact then ''
      if [ "$(yq -r '.transforms.redact.source' transforms.yaml)" != "$(cat ${redact})" ]; then
        echo "k8s/manifests/vector/configmap.yaml: the redact transform's source differs from modules/services/log-redact.vrl; copy that file into it" >&2
        diff <(yq -r '.transforms.redact.source' transforms.yaml) ${redact} >&2 || true
        exit 1
      fi
    '' else ''
      echo "modules/services/log-redact.vrl is missing" >&2
      exit 1
    ''}
    vector test transforms.yaml ${tests}
    touch $out
  '';
}
