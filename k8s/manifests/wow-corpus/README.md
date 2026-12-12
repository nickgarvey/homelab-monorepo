# wow-corpus

The WoW Forever knowledge corpus: a dataset in the Ceph RGW bucket
`wow-corpus` that separates what is true in WoW Forever from what is true in
WoW Classic. A Temporal worker (`packages/wow-corpus`) keeps it up to date.
Design and task list: ait epic nix-vuUmz.

| File | What it holds |
|---|---|
| `namespace.yaml` | Namespace `wow-corpus` |
| `service-account.yaml` | ServiceAccount `wow-corpus`: one SPIFFE identity, trusted by Temporal (X.509-SVID) and RGW's STS role `wow-corpus` (JWT-SVID) |
| `spiffe-helper-configmap.yaml` | The sidecar that keeps both SVIDs in `/run/spiffe` |
| `deployment.yaml` | The worker, one replica, `Recreate`: it is the bucket's only writer |
| `network-policy.yaml` | Egress only to DNS, Temporal, RGW, wago.tools, the US forum and Warcraft Tavern |
| `pod-monitor.yaml` | Prometheus scrapes `/metrics` on 9090; the rules are in `manifests/prometheus/rules/wow-corpus.yaml` |

## What a run does

The Schedule `wow-corpus-update` starts the workflow `WowCorpusUpdate` every
six hours, at :17 UTC. The workflow runs on task queue `wow-corpus` in
Temporal namespace `wow-corpus`, one activity per stage.

Every stage skips what the bucket already has, so a retry or an extra run
writes nothing new. A failed stage does not stop the later ones. A patch is
picked up by the next run with no manual step.

1. **detect**: reads `https://wago.tools/api/builds` and records every new
   Forever (`wowf`) and Classic Era (`wow_classic_era`) build in
   `state/builds.json`. Forever's beta builds (1.60.x of `wow_classic_beta`)
   are kept as `wowf_beta`.
2. **snapshot**: saves 16 client tables (items, spells and their effects,
   talents, zones, quests, ...) for every Forever build, plus the newest
   Classic Era build. It uses wago.tools' CSV exports, which robots.txt allows.
   A build whose table lost over 10% of the previous build's rows is refused
   (`_rejected.json`).
3. **index**: compares each Forever build with Classic Era and with the
   previous Forever build, giving each entity a status: new, changed, same,
   classic_only or removed.
   - Minor columns are recorded but do not make an entity changed. These are
     columns that differ in bulk because of how the client lays out its data,
     not because a game rule changed: attribute and flag bits, art, expansion
     ids (`index.Minor`).
4. **forums** and **tavern**: fetch new posts from the US forum's WoW: Forever
   General Discussion, and new Warcraft Tavern Forever articles, politely:
   - Spacing: at least 0.3 s between forum requests and 3 s between
     Warcraft Tavern requests.
   - Caps per run: 3000 forum requests and 400 Warcraft Tavern requests.
   - Pushback: a 403, 429 or 5xx stops that source until the next run.

   The forum's backfill of its roughly 37,000 topics takes about 10 runs at
   the request cap.
5. **tag**: splits each document into sentences, finds the item, spell, zone,
   item set and talent names in each, and labels the sentence:
   - `classic_value`: a number in the sentence matches the Classic Era value
     of a column Forever changed, and not the Forever value. This is a
     heuristic; read the evidence.
   - `classic_only`: it names something that exists only in Classic Era.
   - `stale`: something it names changed in a Forever build after the
     document was written.
   - `forever`: it names something that exists only in Forever.
   - `shared`: everything it names is in both games.

   When a new build lands, only the documents naming something that build
   changed are tagged again.

## The bucket

The bucket `wow-corpus` is in RGW account `k8s`, so the Ceph backup copies it
(`docs/ceph-backup.md`). Nothing is deleted. Only `state/` is overwritten.

| Key | What it is |
|---|---|
| `state/builds.json` | Every build seen, with wago.tools' date and when the worker first saw it |
| `state/status.json` | Each stage's newest outcome (the metrics are read from it at start) |
| `state/docs-<source>.json` | Each document's newest hash, and the source's fetch cursor |
| `state/tag.json` | The docs parts tagged so far, and the index used |
| `client/product=<p>/build=<v>/<Table>.csv.gz`, `_manifest.json` | Client tables as wago.tools exports them; the manifest marks the snapshot complete |
| `entities/build=<forever>/era=<era>/entities.parquet`, `changes.parquet`, `_done.json` | The entity index |
| `docs/source=<s>/part-<stamp>-<hash>.parquet` | Documents (forum posts, articles); a changed one is a new row |
| `claims/build=<forever>/part-<stamp>-<n>.parquet` | Labelled sentences, plus one row per document (`n` = -1) |

Access:

| Who | How | May |
|---|---|---|
| The worker | STS role `wow-corpus` (`modules/services/rgw-roles.nix`), ServiceAccount `wow-corpus` | read, list, add objects; never delete |
| talos, for analysis | RGW user `wow-ah-read` (profile `wow-ah`), inline policy `wow-corpus-read-bucket` | read, list |

## Analysis (talos)

```sh
nix run nixpkgs#duckdb -- -init packages/wow-ah/duckdb/wow-corpus.sql
```

The views:
- `wc_entities`, `wc_changes`: the newest index.
- `wc_docs`: the newest revision of each document.
- `wc_claims`: each document's current labels.
- `wc_builds`, `wc_status`.
- `wc_client(product, version, table)`: one client table.

`*_all` views keep every version.

For one-off runs (backfills, debugging), the same stages run from talos:

```sh
nix build .#wow-corpus
AWS_PROFILE=<a profile with write access> ./result/bin/wow-corpus run [stage ...]
BLOB_DIR=/tmp/corpus ./result/bin/wow-corpus run -wago-max 50 -forums-max 20 -tavern-max 5   # a local dry run
```

## Deploy (from `k8s/`)

The first time only:

1. **Role.** Deploy a Ceph node (joor, zah or frul) so `rgw-roles` creates
   role `wow-corpus` (role set version 3).
2. **Bucket and read policy.** Create the bucket and `wow-ah-read`'s read
   policy as for wow-gamedata (`manifests/wow-gamedata/README.md`, "How they
   were made"), with a temporary account-root user `wow-corpus-setup`:

   ```sh
   aws --endpoint-url https://rgw.home.garvey.sh s3 mb s3://wow-corpus
   aws --endpoint-url https://rgw.home.garvey.sh iam put-user-policy --user-name wow-ah-read \
     --policy-name wow-corpus-read-bucket --policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow",
     "Action":["s3:GetObject","s3:GetObjectVersion","s3:ListBucket","s3:ListBucketVersions","s3:GetBucketLocation"],
     "Resource":["arn:aws:s3:::wow-corpus","arn:aws:s3:::wow-corpus/*"]}]}'
   ```

3. **Temporal.**

   ```sh
   kubectl apply -f manifests/temporal/authz-configmap.yaml
   kubectl -n temporal rollout restart deploy/temporal
   kubectl -n temporal port-forward deploy/temporal 7236:7236 &
   temporal operator namespace create --namespace wow-corpus --retention 720h --address 127.0.0.1:7236
   ```

Then, and on every image change:

```sh
nix build .#wow-corpus-image
skopeo copy docker-archive:result docker://oci.garvey.sh/wow-corpus:<tag>   # tag in deployment.yaml
kubectl apply -f manifests/wow-corpus/namespace.yaml
kubectl apply -f manifests/wow-corpus/ -f manifests/prometheus/rules/wow-corpus.yaml
kubectl -n wow-corpus logs -f deploy/wow-corpus -c worker
```

The image's tag is `nix eval --raw .#wow-corpus-image.imageTag`. The worker
creates the Schedule if it is missing, with a first run at once; it leaves an
existing Schedule as it is.

## Checking it

```sh
temporal schedule describe --schedule-id wow-corpus-update --namespace wow-corpus --address 127.0.0.1:7236
temporal schedule trigger --schedule-id wow-corpus-update --namespace wow-corpus --address 127.0.0.1:7236
temporal workflow list --namespace wow-corpus --address 127.0.0.1:7236 --limit 5
```

The alerts:

| Alert | Fires when |
|---|---|
| `WowCorpusStageFailing` | A stage has failed for 12 hours |
| `WowCorpusStale` | No successful tag stage for two days |
| `WowCorpusSourceRefusing` | A source has stopped early for three days; during the forum backfill, the request cap stops every run, which is expected |
| `WowCorpusBehindGame` | The auction collector sees a Forever build the corpus has not seen for a day |

## Known limits

- Warcraft Tavern articles are fetched once; the feed has no modified date
  to notice edits by.
- The forum backfill can miss a topic that moves up past the page it is
  reading; the topic's next reply brings it back.
- Hotfix posts are kept and marked `role = staff`, but their values are not
  parsed into the entity index. A hotfix shows up in the index only when a
  later client build carries it.
- Quest names are not in the client tables, so quests are matched only by
  their ids in the index, not in text.
