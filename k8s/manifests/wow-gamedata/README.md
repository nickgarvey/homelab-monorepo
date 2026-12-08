# wow-gamedata

The WoW Forever game data service: it downloads forever-db releases into the
Ceph RGW bucket `wow-gamedata`, keeps every version, and serves the current
one, as read-only JSON (`packages/wow-gamedata`). Its one client is the WoW
Forever MCP (`manifests/mcp-wow-forever/README.md`). What the data covers and
how to query it: `docs/wow-forever-auction-house.md`, "Game data". DuckDB
views: `packages/wow-ah/duckdb/wow-gamedata.sql`. Design and task list: ait
epic nix-QXYA4.

| File | What it holds |
|---|---|
| `namespace.yaml` | Namespace `wow-gamedata` |
| `service-account.yaml` | ServiceAccount `wow-gamedata`, the identity both RGW roles trust |
| `spiffe-helper-configmap.yaml` | The sidecar that keeps the JWT-SVID RGW trades for the roles' credentials |
| `deployment.yaml` | The service (`packages/wow-gamedata`), one replica, `Recreate` |
| `service.yaml` | ClusterIP :8080 |
| `network-policy.yaml` | Ingress from `mcp-wow-forever` and Prometheus; egress to DNS, GitHub and RGW |
| `pod-monitor.yaml` | Prometheus scrapes `/metrics`; alerts in `manifests/prometheus/rules/wow-gamedata.yaml` |

## Deploy (from `k8s/`)

```sh
nix build .#wow-gamedata-image
skopeo copy docker-archive:result docker://oci.garvey.sh/wow-gamedata:<tag>   # tag in deployment.yaml
kubectl apply -f manifests/wow-gamedata/ -f manifests/prometheus/rules/wow-gamedata.yaml   -f manifests/cilium/pod-ingress-default-deny.yaml
kubectl -n wow-gamedata logs -f deploy/wow-gamedata
```

The image tag is `nix eval --raw .#wow-gamedata-image.imageTag`. The pod has
no shell; to see the API without the front end,
`kubectl -n wow-gamedata port-forward deploy/wow-gamedata 8080` (kubelet
traffic is allowed on 8080) and `curl localhost:8080/status`.

The service checks forever-db every 15 minutes (`CHECK_INTERVAL`), downloads a
new release, gates it (no table below 90% of the current version's entries,
meta.build not older), writes its Parquet tables and then flips
`current.json`; the API reloads within `RELOAD_INTERVAL` (1 min). A refused
release is in `status.json` (`rejected`) and raises
`WowGamedataReleaseRejected`. The gate has no exceptions: every refusal is
looked at and either approved or left to stand (below).

## Approving a refused release

forever-db reshapes its tables often, and a deliberate cut trips the gate as
surely as a broken build does. The service keeps serving the current version,
and refuses each later release the same way, until someone approves one.

1. See what was refused. The refusal names the version, the version it was
   compared with (`against`), the gate's reason and every table whose entry
   count changed (`new`: not in `against`; `gone`: missing):

   ```sh
   kubectl -n wow-gamedata exec deploy/wow-gamedata -c wow-gamedata -- /bin/wow-gamedata -rejected
   ```

2. Find out why each table the reason names changed, in forever-db's commits
   since `against` (commit subjects usually say when a table was cut on
   purpose):

   ```sh
   gh api 'repos/foreverfraddons/forever-db/commits?since=<against>&per_page=100' \
     --jq '.[] | "\(.sha[0:8]) \(.commit.committer.date) \(.commit.message|split("\n")[0])"'
   ```

   To compare entries, the release is in `raw/<version>/forever.json.gz` (read
   access: "The bucket", below) and on the release page.

3. If the change is deliberate, approve that version. Only the refused
   version is accepted (409 otherwise); the service decodes it, writes its
   tables and flips `current.json`, and the alert clears within ~5 minutes:

   ```sh
   kubectl -n wow-gamedata exec deploy/wow-gamedata -c wow-gamedata -- /bin/wow-gamedata -approve <version>
   ```

   `status.json` keeps the last approval (`approved`: version, the overridden
   reason, when). Later releases are gated against the approved one.

If the change looks broken, leave it: the alert stays until forever-db
publishes a release that passes or is approved.

The two commands call an admin listener on `127.0.0.1:8082` in the pod
(`ADMIN_LISTEN`). It is loopback only, so being allowed to `kubectl exec`
into the pod is what authorizes an approval.

## The bucket

`wow-gamedata` is in the RGW account `k8s` (`RGW77873637642885287`), which
owns it, so the Ceph backup copies it off Ceph with the account's other
buckets (`docs/ceph-backup.md`). It has no lifecycle rule: nothing expires.

| Key | What it is |
|---|---|
| `raw/<published_at>/forever.json.gz`, `report.json` | Each forever-db release as downloaded, never overwritten |
| `tables/<table>/version=<published_at>/data.parquet` | Each release decoded into Parquet tables |
| `current.json` | The version being served |
| `status.json` | The last check, last download and last error |

Access:

| Who | How | May |
|---|---|---|
| The service | STS role `wow-gamedata` (`modules/services/rgw-roles.nix`), ServiceAccount `wow-gamedata` | read, list, add objects (PutObject, which also overwrites `current.json` and `status.json`); never delete |
| The service, on `wow-ah` | STS role `wow-gamedata-wow-ah`, same ServiceAccount | read, list `wow-ah` (`recipes/`) |
| talos, for bulk analysis | RGW user `wow-ah-read` (profile `wow-ah`, `manifests/mcp-wow-ah/README.md`), inline policy `wow-gamedata-read-bucket` | read, list |

The ServiceAccount's one JWT-SVID is trusted by both roles; the pod trades it
for each role's credentials separately, with that role's ARN
(`arn:aws:iam::RGW77873637642885287:role/nix-managed/<role>`).

```sh
export AWS_PROFILE=wow-ah AWS_DEFAULT_REGION=default AWS_REQUEST_CHECKSUM_CALCULATION=when_required
aws --endpoint-url https://rgw.home.garvey.sh s3 ls s3://wow-gamedata/
```

### How they were made (by hand; redo the same way)

As for `wow-ah` (`manifests/mcp-wow-ah/README.md`, "How they were made"):
`radosgw-admin` cannot create buckets or set inline user policies, so both
run as a temporary account-root user, removed afterwards. On joor (zah and
frul work too):

```sh
sudo radosgw-admin user create --uid=wow-gamedata-setup --display-name=wow-gamedata-setup \
  --account-id=RGW77873637642885287 --account-root --gen-access-key --gen-secret
```

With that user's key in `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY` (never
printed), from talos:

```sh
export AWS_DEFAULT_REGION=default AWS_REQUEST_CHECKSUM_CALCULATION=when_required
aws --endpoint-url https://rgw.home.garvey.sh s3 mb s3://wow-gamedata
aws --endpoint-url https://rgw.home.garvey.sh iam put-user-policy --user-name wow-ah-read \
  --policy-name wow-gamedata-read-bucket --policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow",
  "Action":["s3:GetObject","s3:GetObjectVersion","s3:ListBucket","s3:ListBucketVersions","s3:GetBucketLocation"],
  "Resource":["arn:aws:s3:::wow-gamedata","arn:aws:s3:::wow-gamedata/*"]}]}'
```

Then `sudo radosgw-admin user rm --uid=wow-gamedata-setup`.
