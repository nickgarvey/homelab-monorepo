# vendor/

Upstream components, as the YAML that gets applied. Helm is a build-time tool
here: charts are rendered into files in git, and nothing in the cluster knows
about Helm (no releases, no hooks, no k3s HelmChart). Our own resources that sit
on top of a component (issuers, StorageClasses, policies) live in
`manifests/<component>/`.

## What is here

| Component | Source | Version | Apply (from `k8s/`) |
|---|---|---|---|
| cilium | chart, `cilium/chart.env` | 1.19.8 | `kubectl apply -f vendor/cilium/cilium.yaml` |
| cert-manager | chart, `cert-manager/chart.env` | v1.20.1 | `kubectl apply -f vendor/cert-manager/cert-manager.yaml` |
| longhorn | chart, `longhorn/chart.env`, plus `kustomization.yaml` (no support-bundle cluster-admin binding) | 1.11.1 | `kubectl apply -k vendor/longhorn` |
| ceph-csi-rbd | chart, `ceph-csi-rbd/chart.env` | 3.17.1 | `kubectl apply -f vendor/ceph-csi-rbd/ceph-csi-rbd.yaml` |
| openshell | chart, `openshell/chart.env` (OCI), plus `kustomization.yaml`; see `manifests/openshell/README.md` | 0.1.11 chart; our images with the supervisor template-labels patch (`packages/openshell`), pinned in `values.yaml` | `kubectl apply -k vendor/openshell` |
| prometheus-operator | static, `prometheus-operator/source.env`, plus `kustomization.yaml` (own namespace, control-plane pinning) | v0.90.1 | `kubectl apply --server-side -k vendor/prometheus-operator` |
| csi-smb | static, `deploy/<v>/` of kubernetes-csi/csi-driver-smb (rbac, driver, controller, node) | v1.16.0 | `kubectl apply -f vendor/csi-smb/install.yaml` |
| intel-gpu-plugin | static, `deployments/gpu_plugin/base/intel-gpu-plugin.yaml` of intel/intel-device-plugins-for-kubernetes | 0.31.0 | `kubectl apply -f vendor/intel-gpu-plugin/daemonset.yaml` |
| agent-sandbox | static, `agent-sandbox/source.env` (core `sandbox.yaml` of kubernetes-sigs/agent-sandbox, no extensions) | v1.0.3 | `kubectl apply -f vendor/agent-sandbox/sandbox.yaml` |
| cert-manager-approver-policy | chart, `cert-manager-approver-policy/chart.env`; installs into cert-manager's namespace | v0.28.0 | `kubectl apply -f vendor/cert-manager-approver-policy/cert-manager-approver-policy.yaml` |
| cloudnative-pg | chart, `cloudnative-pg/chart.env` | 0.29.1 (operator 1.30.1) | `kubectl apply --server-side -f vendor/cloudnative-pg/cloudnative-pg.yaml` |
| plugin-barman-cloud | static, `plugin-barman-cloud/source.env` (`manifest.yaml` of cloudnative-pg/plugin-barman-cloud) | v0.15.1 | `kubectl apply --server-side -f vendor/plugin-barman-cloud/manifest.yaml` |
| spire-crds | chart, `spire-crds/chart.env`; the CRDs of spire, apply first | 0.6.1 | `kubectl apply -f vendor/spire-crds/spire-crds.yaml` |
| spire | chart, `spire/chart.env`; see `manifests/spire/README.md` | 0.31.0 (SPIRE 1.16.0) | `kubectl apply -f vendor/spire/spire.yaml` |
| secrets-store-csi-driver | chart, `secrets-store-csi-driver/chart.env`; mounts pod secrets from OpenBao (docs/openbao.md, "Pod secrets") | 1.6.2 | `kubectl apply -f vendor/secrets-store-csi-driver/secrets-store-csi-driver.yaml` |
| openbao-csi-provider | chart (`openbao`, CSI provider only), `openbao-csi-provider/chart.env`, plus `kustomization.yaml` (no token-minting ClusterRole); apply after the driver | 0.30.8 (provider 2.0.3) | `kubectl apply -k vendor/openbao-csi-provider` |
| valkey-operator | chart, `valkey-operator/chart.env`; see `manifests/valkey/README.md`. Upstream calls it not ready for production | 0.9.0 (operator v0.9.0) | `kubectl apply --server-side -f vendor/valkey-operator/valkey-operator.yaml` |

Notes on the apply commands:

- **prometheus-operator**, **cloudnative-pg** and **valkey-operator** need `--server-side`: their CRDs
  are too big for the `last-applied-configuration` annotation that client-side
  apply writes.
- **plugin-barman-cloud** goes after cloudnative-pg and cert-manager (it creates
  cert-manager Certificates in `cnpg-system`).
- **openshell** goes through its `kustomization.yaml`, which sets the namespace
  the chart leaves off and adds what the chart has no values for.
- On a bare cluster, apply cilium first (it is the CNI), and each component
  before the `manifests/` resources that use its CRDs.

## Charts

Each chart directory holds `chart.env` (repo, chart, version, release name,
namespace), `values.yaml` (only the values we change, each with the reason)
and the render. Re-render with:

```sh
scripts/render-chart.sh <name>     # or --all
scripts/render-chart.sh --check --all   # fails if a render is stale
```

Never edit a render by hand. Change `values.yaml` and re-render. Helm hooks are
left out (`--no-hooks`) because nothing runs them.

### Upgrading a chart

1. Bump `VERSION` in `chart.env`. Read the chart's release notes for renamed
   or removed values.
2. `scripts/render-chart.sh <name>` and read `git diff`.
3. `kubectl diff -f vendor/<name>/<name>.yaml`, then apply as in the table.
4. `kubectl apply` does not prune. Delete by hand any object the render diff
   removed.

## Static manifests

These are upstream's files, downloaded as-is and never edited.
For prometheus-operator and agent-sandbox, `source.env` records the URL and
version, and `scripts/fetch-vendor.sh` re-downloads the file (`--check` fails
if the committed file differs). prometheus-operator's local changes live in
`kustomization.yaml`, which moves the operator out of `default` into
`prometheus-operator` and pins it to the control-plane nodes.

### Upgrading prometheus-operator

1. Bump `VERSION` in `prometheus-operator/source.env`.
2. `scripts/fetch-vendor.sh prometheus-operator` and read `git diff`.
3. `kubectl diff --server-side -k vendor/prometheus-operator`, then apply as in
   the table.
