# victorialogs

The homelab's log store: a single-node [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/)
at `https://logs.home.garvey.sh`, keeping 30 days of logs on a 50Gi `ceph-rbd`
volume. Vector sends it every pod's logs (a DaemonSet on k3s), every NixOS
host's journal (`modules/services/vector-agent.nix`) and the netconsole kernel
logs. The logs can hold anything a program printed, so the store is treated as
sensitive: only ngarvey can read it.

## How it is put together

One pod (`deployment.yaml`):

- **victorialogs**, the upstream image, listening on the pod's loopback only
  (`127.0.0.1:9428`). Retention is `-retentionPeriod=30d`;
  `-retention.maxDiskSpaceUsageBytes=40GiB` drops the oldest days early if 30
  days would not fit on the volume.
- **caddy**, the only way in (`caddy-configmap.yaml`). It terminates TLS on 443
  with a Let's Encrypt certificate (`certificate.yaml`) and authenticates every
  request:
  - `/insert/*`, log senders: a JWT-SVID as `Authorization: Bearer`, audience
    `logs.home.garvey.sh`, verified against SPIRE's JWKS at
    `https://spiffe-oidc.home.garvey.sh` (`manifests/spire/README.md`), from an
    identity on the allowed list. Caddy stamps every record with a field
    `spiffe_id`, the sender's identity, which the sender cannot forge, and
    puts every record in the default tenant.
  - everything else (the web UI at `/select/vmui/`, the LogsQL query API): an
    Authelia login with two factors, ngarvey only (the `logs.home.garvey.sh`
    rule in `manifests/authelia/configmap.yaml`).
  - a cluster-only plain-HTTP listener on 9429 serves `/metrics` (scraped by
    `service-monitor.yaml`) and `/health` (the readiness probe), nothing else.

  The image is `packages/mcp-gateway`'s (Caddy with the caddy-jwt plugin), the
  same tag `manifests/mcp` runs.
- **reload**, which reloads Caddy when cert-manager renews the certificate or
  the Caddyfile ConfigMap changes, so neither needs a restart.

The LoadBalancer (`service-https.yaml`, `2001:470:482f:2::5019`, the `logs`
AAAA in `modules/networking/dns.nix`) exposes only 443. LAN only: there is no
A record and no IPv4 gateway route.

Alerts (`manifests/prometheus/rules/victorialogs.yaml`): `VictoriaLogsDown`
when Prometheus cannot scrape it, `VictoriaLogsIngestStopped` when no rows
have been stored for about 30 minutes.

## Sending logs

A sender needs:

1. An identity on the allowed list: the `@stranger` regexp in
   `caddy-configmap.yaml`. Today that is
   `spiffe://home.garvey.sh/host/<host>/vector` (the vector-agent on a NixOS
   host with a SPIRE agent, entry in `manifests/spire/host-entries.yaml`),
   `spiffe://home.garvey.sh/ns/vector/sa/vector` (the Vector DaemonSet) and
   `spiffe://home.garvey.sh/ns/netconsole/sa/netconsole` (the netconsole
   receiver, `manifests/netconsole/`). Add
   others there; the reload container picks the change up within a minute or
   two of `kubectl apply`.
2. A JWT-SVID with audience `logs.home.garvey.sh`, refreshed well inside its
   1h lifetime. Vector resolves secrets only when it loads its config, so on
   NixOS hosts it posts to `packages/jwt-svid-proxy` on 127.0.0.1, which adds
   a current token to each request (`modules/services/vector-agent.nix`); a
   pod keeps the token in a file with a spiffe-helper sidecar.
3. Any VictoriaLogs ingest API under `https://logs.home.garvey.sh/insert/`,
   e.g. Vector's `elasticsearch` sink at `/insert/elasticsearch/`, or
   `/insert/jsonline`. Send a real `Content-Type` (JSON, protobuf): a body
   sent as `application/x-www-form-urlencoded` is read as a form and stores
   nothing.

Caddy answers 401 for a missing, expired or wrong-audience token and 403 for
an identity not on the list.

## Apply (from `k8s/`)

1. DNS and the ACME name: `logs` is in `records` and `certManagerAcme` in
   `modules/networking/dns.nix`. Deploy the router so Knot serves the AAAA and
   lets cert-manager write the challenge (from the repo root):
   ```sh
   nix develop -c deploy --hosts dragonsreach
   ```
2. Namespace and certificate:
   ```sh
   kubectl apply -f manifests/victorialogs/namespace.yaml -f manifests/victorialogs/certificate.yaml
   kubectl -n victorialogs wait --for=condition=Ready certificate/victorialogs-tls --timeout=5m
   ```
3. The Authelia rule (Authelia reads its config only at start):
   ```sh
   kubectl apply -f manifests/authelia/configmap.yaml
   kubectl -n authelia rollout restart deploy/authelia
   ```
4. VictoriaLogs:
   ```sh
   kubectl apply -f manifests/victorialogs/
   kubectl -n victorialogs rollout status deploy/victorialogs
   ```
5. The alert rules, once the first sender is shipping logs; before that
   `VictoriaLogsIngestStopped` fires, since nothing is arriving:
   ```sh
   kubectl apply -f manifests/prometheus/rules/victorialogs.yaml
   ```

## Checking it

```sh
curl -sS -o /dev/null -w '%{ssl_verify_result} %{http_code}\n' https://logs.home.garvey.sh/select/vmui/   # 0 302 (to Authelia)
curl -sS -o /dev/null -w '%{http_code}\n' -X POST https://logs.home.garvey.sh/insert/jsonline            # 401
```

Then open `https://logs.home.garvey.sh/select/vmui/` in a browser and log in.

## Operations

- **Upgrades:** bump the pinned `victoriametrics/victoria-logs` tag in
  `deployment.yaml` after reading the changelog, and apply. The pod is
  `Recreate`: ingest pauses while it restarts, and senders retry.
- **Disk:** `kubelet_volume_stats_*` covers the volume like any other PVC. To
  keep more or less, change `-retentionPeriod`, and grow the PVC before
  raising `-retention.maxDiskSpaceUsageBytes`.
- **Deleting the PVC** destroys every stored log; ask first
  (`k8s/AGENTS.md`).
