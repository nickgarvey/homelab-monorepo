# vector

Ships every pod's logs to VictoriaLogs (`manifests/victorialogs/`): a Vector
DaemonSet tails each container's log file under `/var/log/pods` on its node,
strips known secret patterns, and sends the lines to
`https://logs.home.garvey.sh/insert/jsonline` as
`spiffe://home.garvey.sh/ns/vector/sa/vector`. Logs of every namespace go,
equipment-business (that repo's deploy/k8s) included; the store is readable
by ngarvey only.

## How it is put together

- `daemonset.yaml`: Vector (upstream image `timberio/vector`, pinned) on
  every node, control-plane nodes included, with a spiffe-helper native
  sidecar. Vector runs as root with no capabilities: the log files are
  root's, mode 0640. File checkpoints and the disk buffer are on the node in
  `/var/lib/vector-k8s` (not `/var/lib/vector`, which the host's own
  vector-agent uses).
- `configmap.yaml`: Vector's config.
  - `vector.yaml`: the `kubernetes_logs` source; the `http` sink to
    `/insert/jsonline` (gzip, `application/x-ndjson`, bearer token, 2GiB
    disk buffer that blocks when full); Vector's own metrics on 9598.
  - `transforms.yaml`: `shape` builds the record, then `redact` strips
    secrets from every field. `redact`'s source is an exact copy of
    `modules/services/log-redact.vrl`, the hosts' list; to change a
    pattern, edit that file and copy it here.
- `spiffe-helper-configmap.yaml`: keeps the JWT-SVID (audience
  `logs.home.garvey.sh`) in `/run/vector-token/jwt_svid.token`, renewed at
  half its 1h lifetime. Vector resolves secrets only when it loads its
  config, so that directory is also one of its config paths and
  `--watch-config` reloads Vector on every renewal.
- `rbac.yaml`: read-only access to pods, namespaces and nodes, for the pod
  metadata.
- `pod-monitor.yaml`: Prometheus scrapes `vector_*` from every pod.

No SPIRE entry is needed: the chart's default ClusterSPIFFEID gives the
ServiceAccount `vector` in namespace `vector` its ID, which
`manifests/victorialogs/caddy-configmap.yaml` already allows.

### Records

Every log sender uses the same fields. `source` and `host` are the stream
fields; the others are ordinary fields.

| Field | Value |
|---|---|
| `_msg` | the log line |
| `_time` | when the container runtime wrote it |
| `source` | `k8s` |
| `host` | the node |
| `namespace`, `pod`, `container` | where it came from |
| `stream` | `stdout` or `stderr` |
| `app` | the pod's `app.kubernetes.io/name` or `app` label, if it has one |
| `spiffe_id` | the sender, stamped by VictoriaLogs' Caddy |

Query by pod with e.g. `source:k8s namespace:zot pod:zot-*`.

### Tests

The flake check `vector-k8s-config` (`k8s/outputs.nix`) fails when the
`redact` source differs from `modules/services/log-redact.vrl`, and runs the
unit tests in `tests/transforms.yaml` against the transforms with nixpkgs'
Vector (keep its version and the image tag the same):

```sh
nix build .#checks.x86_64-linux.vector-k8s-config
```

## Apply (from `k8s/`)

VictoriaLogs must be running (`manifests/victorialogs/README.md`).

```sh
kubectl apply -f manifests/vector/namespace.yaml
kubectl apply -f manifests/vector/
kubectl -n vector rollout status ds/vector
```

Then, once logs arrive (below), the VictoriaLogs alerts, which fire while
nothing arrives:

```sh
kubectl apply -f manifests/prometheus/rules/victorialogs.yaml
```

## Checking it

```sh
kubectl -n vector get pods -o wide                       # one per node, 2/2 Running
kubectl -n vector logs ds/vector -c vector | grep -E 'ERROR|401|403'   # nothing
```

In the UI (`https://logs.home.garvey.sh/select/vmui/`): `source:k8s | stats
by (host) count()` lists all six nodes, and `source:k8s namespace:openshell`
shows the OpenShell supervisor pods' lines.

## Known gaps

- **OpenShell sandboxes.** A sandbox's supervisor pod logs to stderr, so its
  lines are collected. The sandbox (agent) containers write nothing to
  stdout or stderr: their supervisor logs to files in an emptyDir mounted at
  `/var/log` in the pod (`openshell.<date>.log`, OCSF JSONL), which
  `kubernetes_logs` does not read.
- **Lines are dropped when the buffer is full for long.** When VictoriaLogs
  is unreachable, the disk buffer fills and Vector stops reading the files;
  kubelet rotates them at 10Mi, so a long outage loses the oldest lines of
  busy pods.
- **Token renewals during an outage.** A reload waits for the requests in
  flight to finish, so while VictoriaLogs is down the reload for a new token
  waits too (tested: no lines lost, and the backlog goes out with the new
  token). After an outage longer than the token's 1h lifetime, the batch in
  flight carries an expired token; Caddy answers 401, which Vector does not
  retry, so that one batch is lost.
- Redaction is a list of known patterns, not a guarantee.

## Operations

- **Upgrades:** bump the image tag in `daemonset.yaml` to the version of
  nixpkgs' `vector` (so the check tests what runs), read the changelog, run
  the check, apply.
- **Config changes:** `kubectl apply -f manifests/vector/configmap.yaml`;
  the kubelet updates the mounted files within a minute or two and
  `--watch-config` reloads Vector. A config Vector rejects leaves the old one
  running (look for `ERROR` in its log).
