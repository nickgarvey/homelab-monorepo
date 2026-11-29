# ceph-backup

The Ceph backup worker (`packages/ceph-backup-worker`, whose README describes
the workflow, the metrics and the flags): a DaemonSet on the storage nodes
joor, zah and frul, polling task queue `ceph-backup` in Temporal namespace
`ceph-backup` (365 days of retention). Each item runs on whichever pod takes
it; if a node goes down mid-activity, Temporal retries the activity on
another. Recovery does not use any of this: `docs/ceph-backup.md`.

The Schedule `ceph-backup` runs the backup daily at 10:00 UTC, then the Storj
copy. It is unpaused on the cluster. The worker creates it only when it is
missing, and then paused, so after a fresh deploy (or after pausing it on
purpose) nothing is backed up until it is unpaused.

## Checking that backups run

From the Temporal break-glass path ("Ports" in `manifests/temporal/README.md`),
read-only:

```sh
temporal schedule describe --schedule-id ceph-backup --namespace ceph-backup --address 127.0.0.1:7236   # Paused, recent runs
temporal workflow list --namespace ceph-backup --address 127.0.0.1:7236 --limit 10
```

Prometheus has `homelab_ceph_backup_last_success_timestamp_seconds` per item
(`packages/ceph-backup-worker/internal/metrics/metrics.go`).

To run a backup now, or to unpause the Schedule on a fresh deploy:

```sh
temporal schedule trigger --schedule-id ceph-backup --namespace ceph-backup --address 127.0.0.1:7236
temporal schedule toggle --unpause --reason "<why>" --schedule-id ceph-backup --namespace ceph-backup --address 127.0.0.1:7236
```

## Why the pods are privileged

Mapping RBD images and mounting CephFS and rclone (FUSE) is kernel work, done
the way ceph-csi's node plugin does it (`daemonset.yaml`):

- `privileged`, with the host's `/dev` (for the `/dev/rbdN` devices mapped
  after the pod starts), `/sys` and `/run/udev` (read-only; `rbd device map`
  waits for udev).
- `hostNetwork`: the kernel clients connect from the network namespace that
  maps or mounts. So Cilium policies do not apply to these pods, and the
  metrics port 9090 and spiffe-helper's health port 8081 are bound on the
  node.
- Mounts stay in the pod's mount namespace. RBD mappings belong to the node:
  the worker unmaps leftover `kopia-backup-*` ones at start.
- No `/lib/modules`: NixOS has none to mount. `rbd` is loaded at boot
  (`modules/k3s/k3s-common.nix`), and the kernel loads `ceph` itself on the
  first CephFS mount.

Kopia's caches are a hostPath, `/var/cache/ceph-backup-worker`, so a restarted
pod does not fetch the indexes again. Its repository configs, which hold the
storage keys, are on a memory-backed emptyDir.

## Credentials

Each piece reaches only what backing up needs:

| What | Credential |
|---|---|
| Temporal | X.509-SVID `spiffe://home.garvey.sh/ns/ceph-backup/sa/ceph-backup-worker`, `write` in namespace `ceph-backup` (`manifests/temporal/authz-configmap.yaml`) |
| RBD, CephFS, pool and filesystem maps, RGW OIDC objects | cephx `client.ceph-backup` (`docs/ceph-bootstrap/07-ceph-backup-worker.sh` sets its caps), `secrets.ceph` |
| RGW bucket contents | STS role `ceph-backup` (`modules/services/rgw-roles.nix`): read and list on every bucket of the `k8s` account, for the JWT-SVID (audience `rgw.home.garvey.sh`) |
| RGW metadata | admin-ops user `ceph-backup-admin-ops`, read caps only, `secrets.rgw-admin` |
| Kopia repository | Garage key `ceph-backup-worker-key` (bucket `ceph-backup`) and the repository password, `secrets.kopia` |
| Off-site copy | Storj hosted S3 gateway keys for bucket `ceph-backup`, `secrets.storj` |

The `secrets.*` are in `secrets/openbao/ceph-backup/ceph-backup-worker.yaml`,
served from OpenBao and mounted through `secret-provider-class.yaml`, one
directory each (docs/openbao.md, "Pod secrets"); the keyring is at
`/etc/ceph-backup/ceph-keyring/keyring`, beside `ceph.conf` from the ConfigMap.
A pod mounts them at start, so it starts only while OpenBao answers. The Kubernetes
token is mounted only for the Lease `ceph-backup-metrics` (`rbac.yaml`), which
picks the pod that computes the backup metrics.

Checked 2026-10-12 from the zah pod: STS gives the role, which lists `celler`
and is refused CreateBucket and PutObject (403).

## Apply (from `k8s/`)

The cephx key and admin-ops user (`docs/ceph-bootstrap/07-ceph-backup-worker.sh`)
and the RGW role (deploy a Ceph node) first, and the worker's OpenBao role
(`pki/openbao/tofu.sh apply`). Then Temporal:

```sh
kubectl apply -f manifests/temporal/authz-configmap.yaml
kubectl -n temporal rollout restart deploy/temporal
kubectl -n temporal port-forward deploy/temporal 7236:7236 &
temporal operator namespace create --namespace ceph-backup --retention 8760h --address 127.0.0.1:7236
```

and this directory:

```sh
kubectl apply -f manifests/ceph-backup/namespace.yaml
kubectl apply -f manifests/ceph-backup/service-account.yaml
kubectl apply -f manifests/ceph-backup/rbac.yaml
bash scripts/push-secrets.sh secrets/openbao/ceph-backup/ceph-backup-worker.yaml
kubectl apply -f manifests/ceph-backup/secret-provider-class.yaml
kubectl apply -f manifests/ceph-backup/ceph-configmap.yaml
kubectl apply -f manifests/ceph-backup/spiffe-helper-configmap.yaml
kubectl apply -f manifests/ceph-backup/daemonset.yaml
kubectl apply -f manifests/ceph-backup/pod-monitor.yaml
```

The image's tag is the store hash of its contents, so changing the worker,
kopia or ceph changes the tag in `daemonset.yaml`:

```sh
nix build .#ceph-backup-worker-image
skopeo copy docker-archive:result docker://oci.garvey.sh/ceph-backup-worker:$(nix eval --raw .#ceph-backup-worker-image.imageTag)
```
