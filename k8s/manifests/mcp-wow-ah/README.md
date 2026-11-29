# mcp-wow-ah

Our own copy of the WoW Forever auction house data: a collector that saves
every listing of every US auction house from the Battle.net API, about hourly,
into the Ceph RGW bucket `wow-ah`, kept forever, and an MCP server that reads
it. Design and task list: ait epic nix-kgIKT.

| File | What it holds |
|---|---|
| `namespace.yaml` | Namespace `mcp-wow-ah` |
| `collector-secrets.yaml` | ServiceAccount `wow-ah-collector` and its OpenBao mount: Battle.net client ID and secret, Valkey password |
| `spiffe-helper-configmap.yaml` | The sidecar that keeps the JWT-SVID RGW trades for the collector role's credentials |
| `collector-deployment.yaml` | The collector (`packages/wow-ah`), one replica, `Recreate` |
| `collector-network-policy.yaml` | Egress to DNS, Battle.net, RGW and Valkey only; ingress from Prometheus and probes |
| `collector-pod-monitor.yaml` | Prometheus scrapes `/metrics`; alerts in `manifests/prometheus/rules/wow-ah.yaml` |
| `../../secrets/openbao/mcp-wow-ah/wow-ah-collector.yaml` | The secrets' values |

## Deploy the collector (from `k8s/`)

```sh
nix build .#wow-ah-collector-image
skopeo copy docker-archive:result docker://oci.garvey.sh/wow-ah-collector:<tag>   # tag in collector-deployment.yaml
(cd .. && pki/openbao/tofu.sh apply)   # OpenBao role mcp-wow-ah.wow-ah-collector
nix shell nixpkgs#sops -c bash scripts/push-secrets.sh secrets/openbao/mcp-wow-ah/wow-ah-collector.yaml
kubectl apply -f manifests/mcp-wow-ah/ -f manifests/prometheus/rules/wow-ah.yaml
kubectl -n mcp-wow-ah logs -f deploy/wow-ah-collector
```

The image tag is `nix eval --raw .#wow-ah-collector-image.imageTag`. The
shared Valkey's network policy (`manifests/valkey/network-policy.yaml`)
already lets this namespace in.

What a healthy collector shows: `status.json` in the bucket with `ok: true`
and no `stale` pairs; `wowah_bnet_requests_total` mostly 304s; the item
backlog (`wowah_items_pending`) falling by about 600 per cycle on the first
run (about 7,650 items, an hour). The first cycle also measures the bucket
(`wowah_bucket_bytes`), then once a day.

Dev runs on talos write to a local directory (talos's key is read-only)
but use the real Battle.net and the shared Valkey budget:
`BLOB_DIR=... VALKEY_SOURCE_IP=2001:470:482f::5 VALKEY_ADDRS=... wow-ah-collector`
(see the header of `packages/wow-ah/cmd/wow-ah-collector/main.go`).

## The bucket

`wow-ah` is in the RGW account `k8s` (`RGW77873637642885287`), which owns it,
so the Ceph backup copies it off Ceph with the account's other buckets
(`docs/ceph-backup.md`). It has no lifecycle rule: nothing expires.

Access:

| Who | How | May |
|---|---|---|
| The collector | STS role `wow-ah-collector` (`modules/services/rgw-roles.nix`), ServiceAccount `wow-ah-collector` | read, list, add objects; never delete |
| The MCP server | STS role `wow-ah-mcp`, ServiceAccount `mcp-wow-ah` | read, list |
| talos, for bulk analysis | RGW user `wow-ah-read`, key in `~/.aws/credentials` as profile `wow-ah`, nowhere else | read, list |

`wow-ah-read`'s only permission is the inline IAM policy `wow-ah-read-bucket`
(GetObject, GetObjectVersion, ListBucket, ListBucketVersions,
GetBucketLocation on `wow-ah` and `wow-ah/*`).

```sh
export AWS_PROFILE=wow-ah AWS_DEFAULT_REGION=default AWS_REQUEST_CHECKSUM_CALCULATION=when_required
aws --endpoint-url https://rgw.home.garvey.sh s3 ls s3://wow-ah/
```

### How they were made (2026-11-29, by hand; redo the same way)

`radosgw-admin` cannot create buckets or set inline user policies, so both ran
as a temporary account-root user, removed afterwards. On joor (zah and frul
work too), the user and the read-only user, with no key yet:

```sh
sudo radosgw-admin user create --uid=wow-ah-setup --display-name=wow-ah-setup \
  --account-id=RGW77873637642885287 --account-root --gen-access-key --gen-secret
sudo radosgw-admin user create --uid=wow-ah-read --display-name=wow-ah-read \
  --account-id=RGW77873637642885287
```

Account users' display names are their IAM user names: no spaces. With the
temporary user's key in `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY` (never
printed), from talos:

```sh
aws --endpoint-url https://rgw.home.garvey.sh s3 mb s3://wow-ah
aws --endpoint-url https://rgw.home.garvey.sh iam put-user-policy --user-name wow-ah-read \
  --policy-name wow-ah-read-bucket --policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow",
  "Action":["s3:GetObject","s3:GetObjectVersion","s3:ListBucket","s3:ListBucketVersions","s3:GetBucketLocation"],
  "Resource":["arn:aws:s3:::wow-ah","arn:aws:s3:::wow-ah/*"]}]}'
```

Then `sudo radosgw-admin user rm --uid=wow-ah-setup`.

A new key for `wow-ah-read`, if the old one is lost (write it into
`~/.aws/credentials` without printing it):

```sh
sudo radosgw-admin key create --uid=wow-ah-read --key-type=s3 --gen-access-key --gen-secret
sudo radosgw-admin key rm --uid=wow-ah-read --key-type=s3 --access-key=<old access key>
```

With this key, awscli2 2.x reports a refused write as
`argument of type 'NoneType' is not a container or iterable`; `--debug` shows
the real `403 AccessDenied`.
