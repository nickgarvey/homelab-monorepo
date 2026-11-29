# valkey

The shared Valkey: one `ValkeyCluster` named `valkey`, one shard with a primary
and one replica, run by the valkey-io operator (`vendor/valkey-operator`).
Its first user is the shared Battle.net rate limiter of the WoW auction
collector (ait nix-kgIKT.9 and .10).

The operator's README says it is "not ready for production use" and its
`v1alpha1` API may change. That was accepted for this cluster; read the
operator's release notes before every upgrade (CRDs first, `--server-side`).

| File | What it holds |
|---|---|
| `namespace.yaml` | Namespace `valkey` |
| `valkey-cluster.yaml` | The cluster: persistence (RDB + AOF, 1 Gi on `ceph-rbd`, `Retain`), ACL users |
| `network-policy.yaml` | Ingress to the node pods from each other, the operator and named client namespaces only |
| `../../secrets/k8s/valkey/valkey-users.yaml` | Secret `valkey-users`: one password per ACL user, key = user name |

It runs in cluster mode even with one shard, so clients use the cluster
protocol. The Valkey `default` user is off: every client logs in as its own
ACL user. There is no TLS yet; passwords cross the pod network in the clear,
and the network policy limits who can connect.

Clients connect to `valkey-valkey.valkey.svc:6379`. talos (dev code) is let in
by its address (`2001:470:482f::5`) and connects to the node pods directly: pod
IPs are routable on the LAN, and a cluster client follows `MOVED` redirects to
them, which a `kubectl port-forward` cannot carry. Find a node with
`kubectl -n valkey get pods -o wide`; the client discovers the rest.

## Apply (from `k8s/`)

```sh
kubectl apply --server-side -f vendor/valkey-operator/valkey-operator.yaml
kubectl -n valkey-operator-system rollout status deploy/valkey-operator
kubectl apply -f manifests/valkey/namespace.yaml
bash scripts/push-secrets.sh secrets/k8s/valkey/valkey-users.yaml
kubectl apply -f manifests/cilium/pod-ingress-default-deny.yaml -f manifests/valkey/network-policy.yaml
kubectl apply -f manifests/valkey/valkey-cluster.yaml
kubectl -n valkey get valkeycluster valkey -w   # until Ready
```

Apply the network policy before the cluster: once the namespace is excluded
from the default deny, only `network-policy.yaml` limits who can reach it.
