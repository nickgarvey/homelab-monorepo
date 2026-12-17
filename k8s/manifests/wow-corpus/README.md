| `corpus-pg-client-certificate.yaml` | The worker's client certificate for corpus-pg (role `wow_corpus`) |
| `secret-provider-class.yaml` | The worker's litellm key from OpenBao (`secrets/openbao/wow-corpus/wow-corpus.yaml`), for embeddings |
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
| `corpus-pg-cluster.yaml` | The corpus's own Postgres with pgvector, `corpus-pg` (see "corpus-pg" below) |
| `corpus-pg-certificates.yaml`, `corpus-pg-client-ca.yaml` | Its server and replica certificates from the cluster CA, and the root its clients are checked against |
| `corpus-pg-pod-monitor.yaml` | Prometheus scrapes its metrics |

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
4. **forums** and **tavern**: fetch new posts from three categories of the US
   forum, and new Warcraft Tavern Forever articles. Each category is a source
   of its own, so what came from it stays recognisable:

   | Source | Category | Trust |
   |---|---|---|
   | `forums-us` | General Discussion (347) | Players' opinions and reports; Blizzard's announcements (role `staff`) |
   | `forums-us-ptr` | WoW Forever Patch 1.60.2 PTR (355) | Changes that are not live; the hotfix stage leaves them out |
   | `forums-us-bugs` | WoW Forever Bug Report (352) | Blizzard's dated hotfix notes (topic 2403040); otherwise players' unconfirmed bug reports |

   The WoW Forever MCP puts a `caveat` on passages of the last two, and its
   `search_corpus` returns players' bug reports only when asked for
   `forums-us-bugs`; passages there with a Blizzard post are always searched.
   The first
   post of topic 2403040 repeats all its later posts, so it is not kept. A new
   test realm gets a new category: change `USPTR` in `internal/forums`.

   The fetching is polite:
   - Spacing: at least 0.3 s between forum requests and 3 s between
     Warcraft Tavern requests.
   - Caps per run: 3000 forum requests and 400 Warcraft Tavern requests.
   - Pushback: a 403, 429 or 5xx stops that source until the next run.

   At the request cap, the backfill of General Discussion's roughly 37,000
   topics takes about 10 runs, and Bug Report's 5,300 about 2.
5. **hotfix**: reads each post by Blizzard staff on the forum, the test
   realm's excepted (again when its text is edited, not when its topic is
   renamed), with a language model through litellm (`wow-corpus-hotfix`, Claude
   Sonnet 5.5; the wow-corpus key has a $5 per 30 days budget) and lists every
   change it announces: one row per entity changed, with heading, the post's
   line, old and new values when given, and the date it goes live. Most staff
   posts announce nothing. These are the server-side hotfixes no client build
   carries (ait nix-vuUmz.12).
6. **tag**: splits each document into sentences, finds the item, spell, zone,
   item set and talent names in each, and labels the sentence:
   - `classic_value`: a number in the sentence matches the Classic Era value
     of a column Forever changed, and not the Forever value. This is a
     heuristic; read the evidence.
   - `classic_only`: it names something that exists only in Classic Era.
   - `stale`: something it names changed in a Forever build, or in a
     hotfix (stage 5), after the document was written.
   - `forever`: it names something that exists only in Forever.
   - `shared`: everything it names is in both games.

   When a new build lands, or new hotfix rows, only the documents naming
   something they changed are tagged again.
7. **search**: keeps the search index in corpus-pg (see "corpus-pg") current:
   - every docs part not loaded yet goes into table `docs` (each document's
     newest revision), marking the topics whose posts changed;
   - each marked topic is cut into chunks again; unchanged chunks keep their
     rows and vectors (a chunk's id hashes its text), and chunks the topic no
     longer has are deleted;
   - chunks without a vector are embedded through litellm
     (`qwen3-embedding-4b`, on wabbajack), newest first, at most 20,000 chunks
     or 40 minutes a run; the rest wait for the next run (the stage then
     reports `stopped`).
   - every hotfix part not loaded yet replaces its posts' rows in table
     `hotfixes`, which the WoW Forever MCP's `hotfixes` tool reads.

## The bucket

The bucket `wow-corpus` is in RGW account `k8s`, so the Ceph backup copies it
(`docs/ceph-backup.md`). Nothing is deleted. Only `state/` is overwritten.

| Key | What it is |
|---|---|
| `state/builds.json` | Every build seen, with wago.tools' date and when the worker first saw it |
| `state/status.json` | Each stage's newest outcome (the metrics are read from it at start) |
| `state/docs-<source>.json` | Each document's newest hash, and the source's fetch cursor |
| `state/tag.json` | The docs parts tagged so far, the hotfix parts taken into account, the index used, and the labelling version (`tag.rules`: a newer one tags everything again) |
| `state/hotfix.json` | The revision of each staff post read so far |
| `client/product=<p>/build=<v>/<Table>.csv.gz`, `_manifest.json` | Client tables as wago.tools exports them; the manifest marks the snapshot complete |
| `entities/build=<forever>/era=<era>/entities.parquet`, `changes.parquet`, `_done.json` | The entity index |
| `docs/source=<s>/part-<stamp>-<hash>.parquet` | Documents (forum posts, articles); a changed one is a new row |
| `claims/build=<forever>/part-<stamp>-<n>.parquet` | Labelled sentences, plus one row per document (`n` = -1) |
| `hotfixes/part-<stamp>-<hash>.parquet` | The changes Blizzard's posts announce, one row per entity; a post read again has newer `extracted_at` rows |

Access:

| Who | How | May |
|---|---|---|
| The worker | STS role `wow-corpus` (`modules/services/rgw-roles.nix`), ServiceAccount `wow-corpus` | read, list, add objects; never delete |
| talos, for analysis | RGW user `wow-ah-read` (profile `wow-ah`), inline policy `wow-corpus-read-bucket` | read, list |

## corpus-pg

The corpus's search index: a CloudNativePG cluster of its own (not the
shared `manifests/postgres/`, which Temporal and litellm depend on), so
vector index builds never compete with them. Design and measurements: ait
nix-vuUmz.13 (the embedding bake-off) and .15.

- Database `corpus` at `corpus-pg-rw.wow-corpus.svc:5432`, with the `vector`
  extension. It holds table `chunks`: the corpus cut into ~400-token passages
  (`packages/wow-corpus/internal/chunk`), each with its Qwen3-Embedding-4B
  vector (`halfvec(2560)`) and an HNSW index (`halfvec_cosine_ops`).
- Roles, client-certificate login only (the subject DN is mapped as for the
  shared postgres):

  | Role | Who | Certificate policy |
  |---|---|---|
  | `wow_corpus` | the worker; owns `corpus`, runs the schema migrations | `cluster-wow-corpus` (namespace wow-corpus) |
  | `wow_corpus_read` | the WoW Forever MCP; SELECT, granted by the migrations | `cluster-wow-corpus-read` (namespace mcp-wow-forever) |

- No network policy of its own: every login needs a client certificate from
  the cluster CA, and the cluster-wide pod ingress default deny keeps it off
  the LAN.
- Backups: only the Ceph backup's daily snapshot of its volume (ceph-rbd,
  10:00 UTC, kept 14 days, copied to Storj), and the bucket it is built from.
  Everything in it is derived, so losing up to a day costs nothing: the next
  search stage adds whatever the bucket has that the database lacks (ait
  nix-vuUmz.19). See "Restoring corpus-pg".
- Searches embed the question with the prefix
  `Instruct: Given a question about World of Warcraft: Forever, retrieve forum posts and articles that answer it\nQuery:`
  (documents get none), set `hnsw.ef_search = 100` (with that, 99 of the
  exact top 100 came back over five test questions), take the top 50 and
  rerank them (litellm `qwen3-embedding-4b`, `qwen3-reranker-0.6b-wow`).
- A parallel HNSW build keeps its graph in `/dev/shm`, which the Cluster
  sizes to 3 Gi (`ephemeralVolumesSizeLimit.shm`) for `maintenance_work_mem`
  2 GB.

Apply (from `k8s/`), after the policies in `manifests/cert-manager/cluster-policies.yaml`:

```sh
kubectl apply -f manifests/wow-corpus/corpus-pg-client-ca.yaml -f manifests/wow-corpus/corpus-pg-certificates.yaml
kubectl apply -f manifests/wow-corpus/corpus-pg-cluster.yaml
kubectl -n wow-corpus get cluster corpus-pg      # wait for "Cluster in healthy state"
kubectl apply -f manifests/wow-corpus/corpus-pg-pod-monitor.yaml
```

### Restoring corpus-pg

From the Ceph backup (minutes; the state of the last 10:00 UTC snapshot):

```sh
kubectl -n wow-corpus annotate cluster corpus-pg cnpg.io/hibernation=on   # stops the pod, keeps the PVC
ssh joor sudo ceph-restore wow-corpus corpus-pg-1 [snapshot-id]          # docs/ceph-backup.md, "One volume back to a snapshot"
kubectl -n wow-corpus annotate cluster corpus-pg cnpg.io/hibernation-
```

Postgres starts as after a power cut and replays its WAL. If the PVC is gone,
re-apply the Cluster first (CNPG creates `corpus-pg-1` empty), hibernate it,
then restore as above.

Or rebuild it: on an empty database, the search stage creates the tables and
chunks every doc again; the embeddings are the slow part, at most
20,000 chunks or 40 minutes a run through litellm on wabbajack (`-embed-max`,
`-embed-time` for a run by hand, about 11 hours for the whole corpus there).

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
- Hotfixes are entities and lines of text, matched to the index by whole
  name; they are not values in the entity index, which changes only when a
  client build carries the change. A change the post words without a name the
  index has (a class-wide change, "all Elixirs") marks no claim stale.
- Only staff posts on the US forum are read for hotfixes, not Warcraft Tavern
  summaries of them.
- Quest names are not in the client tables, so quests are matched only by
  their ids in the index, not in text.
