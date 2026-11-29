# mcp-wow-ah

Our own copy of the WoW Forever auction house data: a collector that saves
every listing of every US auction house from the Battle.net API, about hourly,
with the details of every listed item and every crafting recipe, into the Ceph
RGW bucket `wow-ah`, kept forever, and an MCP server and an HTTP API that read
it. Design and task list: ait epic nix-kgIKT (recipes and the API: nix-QXYA4).

| File | What it holds |
|---|---|
| `namespace.yaml` | Namespace `mcp-wow-ah` |
| `collector-secrets.yaml` | ServiceAccount `wow-ah-collector` and its OpenBao mount: Battle.net client ID and secret, Valkey password |
| `spiffe-helper-configmap.yaml` | The sidecar that keeps the JWT-SVID RGW trades for the pod role's credentials (every pod here uses it) |
| `collector-deployment.yaml` | The collector (`packages/wow-ah`), one replica, `Recreate` |
| `collector-network-policy.yaml` | Egress to DNS, Battle.net, RGW and Valkey only; ingress from Prometheus and probes |
| `collector-pod-monitor.yaml` | Prometheus scrapes `/metrics`; alerts in `manifests/prometheus/rules/wow-ah.yaml` |
| `../../secrets/openbao/mcp-wow-ah/wow-ah-collector.yaml` | The secrets' values |
| `mcp-service-account.yaml` | ServiceAccount `mcp-wow-ah`, the identity the read-only RGW role `wow-ah-mcp` trusts; the MCP server and the API run as it |
| `mcp-deployment.yaml` | The MCP server (`cmd/wow-ah-mcp`), read-only, no state |
| `mcp-service.yaml` | ClusterIP :8000, reached only by the gateway |
| `mcp-network-policy.yaml` | Ingress from the MCP gateway only; egress to RGW and DNS |
| `api-deployment.yaml` | The auction HTTP API (`cmd/wow-ah-api`), read-only, no state |
| `api-service.yaml` | ClusterIP :8080, `wow-ah-api.mcp-wow-ah.svc.cluster.local` |
| `api-network-policy.yaml` | Ingress from namespace `mcp-wow-forever`, Prometheus and probes only; egress to RGW and DNS |
| `api-pod-monitor.yaml` | Prometheus scrapes the API's `/metrics` (`wowah_api_*`) |

## Deploy the collector (from `k8s/`)

```sh
nix build .#wow-ah-collector-image
skopeo copy docker-archive:result docker://oci.garvey.sh/wow-ah-collector:<tag>   # tag in collector-deployment.yaml
homelab-secrets tofu apply               # OpenBao role mcp-wow-ah.wow-ah-collector
homelab-secrets push secrets/openbao/mcp-wow-ah/wow-ah-collector.yaml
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

Recipes are crawled in full when the static namespace changes, or when no
crawl has finished yet: about 2,490 requests (profession index, professions,
skill tiers, then each recipe), after the item lookups and sharing their
600-requests-a-cycle allowance at `ITEM_RATE`. With no item backlog that is
five cycles, about 25 minutes. `wowah_recipes_pending` falls to 0,
`wowah_recipes` shows the count (about 2,468), `wowah_bnet_requests_total`
gains `api="profession"` and `api="recipe"`, and `status.json` has a `recipes`
section. A restart resumes the crawl from its saved queue.

Dev runs on talos write to a local directory (talos's key is read-only)
but use the real Battle.net and the shared Valkey budget:
`BLOB_DIR=... VALKEY_SOURCE_IP=2001:470:482f::5 VALKEY_ADDRS=... wow-ah-collector`
(see the header of `packages/wow-ah/cmd/wow-ah-collector/main.go`).

## Deploy the MCP server (from `k8s/`)

The server is at `https://mcp.home.garvey.sh/wow-ah/mcp` behind the gateway in
`manifests/mcp` (module `wow-ah`, Authelia client `claude-wow-ah`). Its tools,
read-only and data only: `status`, `search_items`, `item`, `snapshots`,
`listings`, `item_listings` (`packages/wow-ah/internal/mcpserver`). The
namespace is excluded from the cluster-wide default deny; each pod's own
policy is its default deny.

```sh
nix build .#wow-ah-mcp-image
skopeo copy docker-archive:result docker://oci.garvey.sh/wow-ah-mcp:<tag>   # tag in mcp-deployment.yaml
kubectl apply -f manifests/mcp-wow-ah/
kubectl apply -f manifests/cilium/pod-ingress-default-deny.yaml
kubectl apply -f manifests/mcp/caddy-configmap.yaml       # the gateway reloads within a minute
kubectl apply -f manifests/authelia/configmap.yaml
kubectl -n authelia rollout restart deploy/authelia       # it reads its config only at start
bash manifests/mcp/smoke-test.sh
```

Then add the connector on claude.ai with the URL above; sign-in goes through
Authelia.

## The auction API

`cmd/wow-ah-api` serves the MCP tools' queries as read-only JSON on :8080, for
the WoW Forever MCP front end in namespace `mcp-wow-forever` (ait nix-QXYA4).
It has no authentication of its own: its network policy admits only that
namespace and Prometheus. The queries, with their defaults, caps and result
types, are `packages/wow-ah/internal/query`, which the MCP tools call too, so
an endpoint returns the same JSON as its tool for the same arguments (the key
order differs: the MCP SDK sorts the keys).

| Endpoint | Tool | Query parameters |
|---|---|---|
| `GET /status` | `status` | none |
| `GET /search/items` | `search_items` | `query` (required), `limit` (default 20, max 100) |
| `GET /items/{id}` | `item` | none |
| `GET /houses/{house}/snapshots` | `snapshots` | `kind` (`auctions` or `commodities`; default both), `from`, `to` (RFC 3339; default `to` now and `from` 24 hours before it; at most 62 days) |
| `GET /houses/{house}/listings` | `listings` | `kind`, `item_id`, `at` (RFC 3339; default the latest snapshot), `limit` (per kind, default 100, max 1000) |
| `GET /items/{id}/listings` | `item_listings` | `houses` (repeated or comma-separated; default every house), `from`, `to` (at most 14 days), `max_rows` (default 2000, max 10000) |

The parameters have the tool arguments' names; the path's `{id}` and
`{house}` are `item_id` and `house`. Errors are `{"error": "..."}`: 400 for a
bad value or an unknown parameter, 404 for an item with no stored details, a
house the collector does not poll (not in `/status`), or no snapshot in the
week looked at, 500 for the bucket's errors. An item with no listings in the
range is not an error for `/items/{id}/listings`: some listed items have no
stored details, so an empty `snapshots` is the answer. `/healthz` and
`/metrics` are on the same port.

Environment: `BUCKET` (default `wow-ah`) with the AWS SDK's S3 and STS
variables, or `BLOB_DIR` for a local copy of the bucket; `LISTEN` (default
`[::]:8080`); `CACHE_MB` (decoded snapshot cache, default 384) and the Go
runtime's `GOMEMLIMIT`, set as for the MCP server.

Deploy (from `k8s/`):

```sh
nix build .#wow-ah-api-image
skopeo copy docker-archive:result docker://oci.garvey.sh/wow-ah-api:<tag>   # tag in api-deployment.yaml
kubectl apply -f manifests/mcp-wow-ah/api-deployment.yaml -f manifests/mcp-wow-ah/api-service.yaml \
  -f manifests/mcp-wow-ah/api-network-policy.yaml -f manifests/mcp-wow-ah/api-pod-monitor.yaml
kubectl -n mcp-wow-ah rollout status deploy/wow-ah-api
```

The image tag is `nix eval --raw .#wow-ah-api-image.imageTag`. It runs as
ServiceAccount `mcp-wow-ah` with the MCP server's read-only role `wow-ah-mcp`,
so it needs no new RGW role. `kubectl port-forward` reaches a pod without
going through its network policy, so the API and the MCP server can be
compared side by side:

```sh
kubectl -n mcp-wow-ah port-forward deploy/wow-ah-api 18080:8080 &
kubectl -n mcp-wow-ah port-forward deploy/mcp-wow-ah 18000:8000 &
curl -s 'localhost:18080/houses/116/listings?item_id=3712' | jq -S . > api.json
curl -s localhost:18000/mcp -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"listings","arguments":{"house":116,"item_id":3712}}}' |
  jq -r '.result.content[0].text' | jq -S . > mcp.json
diff api.json mcp.json && echo same
```

Run locally against a copy of the bucket (see "Bulk analysis" for `aws s3 sync`):
`BLOB_DIR=~/wow-ah LISTEN=127.0.0.1:8080 nix run .#wow-ah-api`.

## The bucket

`wow-ah` is in the RGW account `k8s` (`RGW77873637642885287`), which owns it,
so the Ceph backup copies it off Ceph with the account's other buckets
(`docs/ceph-backup.md`). It has no lifecycle rule: nothing expires.

Access:

| Who | How | May |
|---|---|---|
| The collector | STS role `wow-ah-collector` (`modules/services/rgw-roles.nix`), ServiceAccount `wow-ah-collector` | read, list, add objects; never delete |
| The MCP server and the auction API | STS role `wow-ah-mcp`, ServiceAccount `mcp-wow-ah` | read, list |
| The game data service, for `recipes/` | STS role `wow-gamedata-wow-ah`, ServiceAccount `wow-gamedata` in namespace `wow-gamedata` (`manifests/wow-gamedata/README.md`) | read, list |
| talos, for bulk analysis | RGW user `wow-ah-read`, key in `~/.aws/credentials` as profile `wow-ah`, nowhere else | read, list |

`wow-ah-read`'s permissions are two inline IAM policies, both allowing
GetObject, GetObjectVersion, ListBucket, ListBucketVersions and
GetBucketLocation: `wow-ah-read-bucket` on `wow-ah` and `wow-ah/*`, and
`wow-gamedata-read-bucket` on `wow-gamedata` and `wow-gamedata/*`, so DuckDB
reads both buckets with one profile.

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

## Bulk analysis from talos (DuckDB)

`packages/wow-ah/duckdb/wow-ah.sql` sets up DuckDB to read the bucket with the
read-only key (profile `wow-ah`) and defines views over it:

| View | What it is |
|---|---|
| `listings` | Every listing of every snapshot: `snapshot_time`, `kind`, `auction_id`, `item_id`, `quantity`, `unit_price`, `buyout`, `bid`, `time_left`, ..., plus `house` and `date` from the path |
| `latest` | `listings`, only each house's newest snapshot of each kind |
| `items` | The current details of each item: `name`, `quality`, `sell_price` (what a vendor pays), `item_class`, ... |
| `item_versions` | Every version of every item's details |
| `recipes` | The current version of each crafting recipe: `recipe_id`, `name`, `profession`, `skill_tier`, `category`, `crafted_item_id` (null for enchants), `crafted_quantity`, `reagents` (a list of `{item_id, quantity}`) |
| `recipe_reagents` | One row per current recipe and reagent: `recipe_id`, `recipe`, `profession`, `crafted_item_id`, `crafted_quantity`, `item_id`, `quantity` |
| `recipe_versions` | Every version of every recipe |
| `houses` | Each house's name and the Last-Modified of its newest snapshots, from `status.json` |

```sh
nix run nixpkgs#duckdb -- -init packages/wow-ah/duckdb/wow-ah.sql
```

```sql
-- Booty Bay (116) against the Alliance house (110), right now
SELECT i.name, l.house, min(l.unit_price) AS lowest, sum(l.quantity) AS units
FROM latest l JOIN items i USING (item_id)
WHERE l.house IN (110, 116) AND i.name = 'Moonberry Juice'
GROUP BY ALL ORDER BY house;

-- One item's lowest price and supply, snapshot by snapshot
SELECT house, snapshot_time, min(unit_price) AS lowest, sum(quantity) AS units
FROM listings
WHERE house IN (110, 116) AND item_id = (SELECT item_id FROM items WHERE name = 'Tigerseye')
GROUP BY ALL ORDER BY house, snapshot_time;

-- Which recipes use Turtle Meat (3712), and what they make
SELECT r.recipe, r.profession, r.quantity, r.crafted_item_id, i.name AS makes
FROM recipe_reagents r LEFT JOIN items i ON i.item_id = r.crafted_item_id
WHERE r.item_id = 3712 ORDER BY r.profession, r.recipe;
```

Prices are copper (1g = 100s = 10000c), times UTC. Every query lists the
files it globs, so as the bucket grows, filter on `house` and `date` (the
path partitions); DuckDB then reads only those files. The first run downloads
DuckDB's `httpfs` and `aws` extensions.

A local copy, for faster or offline work (the bucket grows ~670 MB a day):

```sh
AWS_PROFILE=wow-ah AWS_DEFAULT_REGION=default AWS_REQUEST_CHECKSUM_CALCULATION=when_required \
  aws --endpoint-url https://rgw.home.garvey.sh s3 sync s3://wow-ah ~/wow-ah
WOWAH_ROOT=~/wow-ah duckdb -init packages/wow-ah/duckdb/wow-ah.sql
```

Analysis reads the bucket only. Never call Battle.net from scripts: they
would share the collector's rate limit without counting against it.

How the auction house itself works (fees, which listing sells first, market
behaviour) and the analysis recipes that build on these views are in
`docs/wow-forever-auction-house.md`.
