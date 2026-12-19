# forgejo

[Forgejo](https://forgejo.org), the git forge, at `https://git.home.garvey.sh`
and `ssh://git@git.home.garvey.sh` (ait nix-eWI6l.1). One instance, LAN only:
the LoadBalancer `2001:470:482f:2::5020` (the `git` AAAA in
`modules/networking/dns.nix`) has no A record and no route from the WAN.
Forgejo terminates TLS on 443 and runs its own SSH server on 22.

| State | Where |
|---|---|
| Git repositories, SSH host keys, OAuth2 signing key, search indexes | `forgejo-data`, a `ceph-rbd` volume at `/var/lib/forgejo` (`pvc.yaml`) |
| Users, issues, pull requests, settings, sessions | database `forgejo` on the shared postgres (`manifests/postgres`), client-certificate login |
| Attachments, LFS objects, repository archives, avatars | RGW bucket `forgejo`, through STS with the pod's JWT-SVID (role `forgejo` in `modules/services/rgw-roles.nix`) |
| `SECRET_KEY`, `INTERNAL_TOKEN`, JWT secrets | OpenBao, `kv/k8s/forgejo/forgejo/secrets` (`secret-provider-class.yaml`) |

The image is nixpkgs `forgejo` (the current release, not `forgejo-lts`) with
`patches/forgejo-minio-sts-endpoint.patch`, which lets the S3 storage send
AssumeRoleWithWebIdentity to RGW (`packages/forgejo/outputs.nix`).

Access (D3 in ait nix-eWI6l): `REQUIRE_SIGNIN_VIEW`, no sign-up form, no
OpenID, no anonymous access to anything. Accounts are the human (made at the
first Authelia login) and machine accounts ("Accounts" below). Machines push with their JWT-SVID through a Generic-JWT
Authorized Integration; Forgejo fetches keys only from
`spiffe-oidc.home.garvey.sh` (`[authorized_integration] ALLOWED_DOMAINS`).
Forgejo Actions and the package registry are off.

## Setup (from `k8s/`, once)

1. RGW role: deploy a Ceph node (joor, zah or frul) with the `forgejo` entry in
   `modules/services/rgw-roles.nix`, then check it:
   ```sh
   ssh joor sudo radosgw-admin role get --account-id=RGW77873637642885287 --role-name=forgejo
   ```
2. DNS: deploy the router (dragonsreach) so the zone has `git` and the
   ACME TSIG key may write `_acme-challenge.git.home.garvey.sh`.
3. Postgres role and database (`manifests/postgres/README.md`, "Adding an app"):
   ```sh
   kubectl apply -f manifests/cert-manager/cluster-policies.yaml
   kubectl apply -f manifests/postgres/cluster.yaml -f manifests/postgres/databases.yaml
   kubectl -n postgres get database forgejo      # APPLIED=true
   kubectl -n postgres exec postgres-1 -c postgres -- psql -U postgres -c \
     'REVOKE CONNECT ON DATABASE forgejo FROM PUBLIC; GRANT CONNECT ON DATABASE forgejo TO forgejo;'
   ```
4. Secrets. Make the four values with Forgejo's own generator and keep them in
   `secrets/openbao/forgejo/forgejo.yaml`:
   ```yaml
   namespace: forgejo
   serviceAccount: forgejo
   secrets:
     secrets:                # -> kv/k8s/forgejo/forgejo/secrets
       secret-key: ...       # forgejo generate secret SECRET_KEY
       internal-token: ...   # forgejo generate secret INTERNAL_TOKEN
       jwt-secret: ...       # forgejo generate secret JWT_SECRET
       lfs-jwt-secret: ...   # forgejo generate secret LFS_JWT_SECRET
     identity:               # -> kv/k8s/forgejo/forgejo/identity, not mounted
       oidc-client-secret: ...    # "Accounts" below
   ```
   (`nix run ..#forgejo -- generate secret <NAME>`; `sops edit` creates the
   file.) Then `homelab-secrets tofu apply` (new role `forgejo.forgejo`) and
   `homelab-secrets push secrets/openbao/forgejo/forgejo.yaml`.
   `secret-key` encrypts secrets in the database (2FA, mirror credentials):
   keep it for the life of the database.
5. Image, from a workstation:
   ```sh
   nix build ..#forgejo-image
   skopeo copy docker-archive:result docker://oci.garvey.sh/forgejo:$(nix eval --raw ..#forgejo-image.imageTag)
   ```
6. Namespace, certificates and volume:
   ```sh
   kubectl apply -f manifests/forgejo/namespace.yaml
   kubectl apply -f manifests/forgejo/certificate.yaml -f manifests/forgejo/postgres-client-certificate.yaml
   kubectl -n forgejo wait --for=condition=Ready certificate/forgejo-tls certificate/forgejo-postgres-client --timeout=5m
   ```
7. Everything else. At its first start Forgejo creates its tables, the bucket
   `forgejo` and its SSH host keys:
   ```sh
   kubectl apply -f manifests/forgejo/
   kubectl -n forgejo rollout status deploy/forgejo
   kubectl -n forgejo logs deploy/forgejo -c forgejo
   ssh joor sudo radosgw-admin bucket stats --bucket forgejo | grep owner   # RGW77873637642885287
   curl -sI https://git.home.garvey.sh/ | head -1     # 303 to /user/login
   ssh-keyscan git.home.garvey.sh                   # Forgejo's RSA host key
   ```
8. Accounts and the Authelia login: "Accounts" below.

## Accounts

There are three kinds, and no one can make their own: the sign-up form is off
(`DISABLE_REGISTRATION`), and the only way an account appears by itself is
ngarvey's first Authelia login.

### ngarvey, through Authelia

The auth source `authelia` is Authelia's OIDC client `forgejo`
(`manifests/authelia/configmap.yaml`), with the callback
`https://git.home.garvey.sh/user/oauth2/authelia/callback`. The first login
creates the account, named after `preferred_username`, with the email from
Authelia (`[oauth2_client]` in `configmap.yaml`). Two checks keep everyone
else out: Authelia's `forgejo` authorization policy admits only
`user:ngarvey` (two factors), and the source refuses any login whose
`preferred_username` is not `ngarvey`. Membership of the Authelia group
`admins` makes the account a Forgejo administrator, checked at each login.

The client secret is `identity.oidc-client-secret` in
`secrets/openbao/forgejo/forgejo.yaml`; Authelia's config holds its pbkdf2
digest. To make or rotate it, from `k8s/`:

```sh
authelia() { nix run nixpkgs#authelia -- "$@"; }
secret=$(authelia crypto rand --length 72 --charset rfc3986 | sed 's/^Random Value: //')
sops set secrets/openbao/forgejo/forgejo.yaml '["secrets"]["identity"]["oidc-client-secret"]' "\"$secret\""
authelia crypto hash generate pbkdf2 --variant sha512 --password "$secret"   # -> client_secret
unset secret
```

Put the digest in the `forgejo` client's `client_secret`, then
`homelab-secrets push secrets/openbao/forgejo/forgejo.yaml`, apply
`manifests/authelia/configmap.yaml` and restart Authelia
(`kubectl -n authelia rollout restart deploy/authelia`). Then add or update
the source and restart Forgejo, which builds the provider only once:

```sh
manifests/forgejo/oidc-source.sh
kubectl -n forgejo rollout restart deploy/forgejo
```

`oidc-source.sh` is idempotent: it adds the source, or updates it to match
the script. Forgejo keeps its own copy of the secret in the database,
encrypted with `SECRET_KEY`.

### When Authelia is down

There is no standing local admin: cluster access is the way back in. From
`k8s/`, make a temporary administrator, sign in with the username and password
form (not the Authelia button), and delete it when done:

```sh
kubectl -n forgejo exec deploy/forgejo -c forgejo -- forgejo admin user create \
  --username recovery --email recovery@noreply.git.home.garvey.sh --admin --random-password
kubectl -n forgejo exec deploy/forgejo -c forgejo -- forgejo admin user delete --username recovery
```

`--random-password` prints the password once. Git over SSH does not depend on
Authelia. The image has no shell, so oidc-source.sh passes the client secret as
an argument of `kubectl exec`, visible to the pod's own processes for the life
of the command.

### Machine accounts

A workload (the factory machinery, ait nix-eWI6l) pushes as its own account
with its JWT-SVID and no stored token (tested in ait nix-eWI6l.1.1). From
`k8s/`:

```sh
manifests/forgejo/machine-account.sh <username> <spiffe-id> <owner/repo>
# e.g. manifests/forgejo/machine-account.sh factory \
#   spiffe://home.garvey.sh/host/wabbajack/factory ngarvey/homelab-monorepo
```

It creates the user with a random password that is thrown away (no password
login), and an Authorized Integration `spiffe` on it: issuer
`https://spiffe-oidc.home.garvey.sh`, claim `sub` equal to the SPIFFE ID,
scopes `write:repository` and `write:issue`, and only that repository. It
prints the integration's audience, `u:<user-id>:<uuid>`: the workload fetches
its JWT-SVID with that one audience (a token with two is refused) and uses it
as the password of git over HTTPS (any username) or as `Authorization: Bearer`.
Run again, it changes nothing and prints the same audience; if the existing
integration differs (another SPIFFE ID, repository or scope), it stops and
says so.

The repository must exist first, and the account needs write access to it:
add it as a collaborator with Write in the repository's Settings >
Collaborators (and to the branch rules' push list if it pushes to a protected
branch).

The CLI can neither list nor delete integrations, so the script reads the
database, and an integration is removed there:

```sh
kubectl -n postgres exec -i "$(kubectl -n postgres get cluster postgres -o jsonpath='{.status.currentPrimary}')" \
  -c postgres -- psql -U postgres -d forgejo -v ON_ERROR_STOP=1 -v user=<username> <<'SQL'
BEGIN;
DELETE FROM authorized_integ_resource_repo WHERE integ_id IN
  (SELECT ai.id FROM authorized_integration ai JOIN "user" u ON u.id = ai.user_id
   WHERE u.lower_name = lower(:'user') AND ai.name = 'spiffe');
DELETE FROM authorized_integration ai USING "user" u
  WHERE u.id = ai.user_id AND u.lower_name = lower(:'user') AND ai.name = 'spiffe';
COMMIT;
SQL
kubectl -n forgejo rollout restart deploy/forgejo
```

## Operations

- **Certificate renewal:** Forgejo reads `forgejo-tls` only at start. After each
  cert-manager renewal (about every 60 days):
  `kubectl -n forgejo rollout restart deploy/forgejo`. The postgres client
  certificate renews daily without a restart (`postgres-client-certificate.yaml`).
- **Config changes:** `app.ini` is `configmap.yaml`, read-only and read at
  start: apply, then restart as above.
- **Admin commands** run in the pod, which finds `app.ini` and the database on
  its own:
  ```sh
  kubectl -n forgejo exec deploy/forgejo -c forgejo -- forgejo admin user list
  kubectl -n forgejo exec deploy/forgejo -c forgejo -- forgejo doctor check
  ```
- **Restarts** take Forgejo down for a few seconds: one replica, `Recreate`,
  because the volume is ReadWriteOnce.
- **Backups:** below.

## Backups

Each store is backed up by a path that already covers every app; nothing here
opts in.

| State | Backed up by | When, how long |
|---|---|---|
| `forgejo-data` | the ceph-backup worker (`manifests/ceph-backup`), which snapshots every RBD image in Ceph: Kopia snapshot tagged `namespace:forgejo` `pvc:forgejo-data` | daily from 10:00 UTC, 14 daily snapshots, on Garage and copied to Storj |
| bucket `forgejo` | the same worker, which reads every bucket of the `k8s` RGW account except `celler`: Kopia snapshot tagged `bucket:forgejo`, taken after the volume's in the same run | as above |
| database `forgejo` | the shared postgres's backups (`manifests/postgres/README.md`, "Backups"): a base backup of the whole cluster and continuous WAL, so any point in time | base backup daily at 03:00 UTC, 14 days |
| `SECRET_KEY` and the other secrets | `secrets/openbao/forgejo/forgejo.yaml` in git | — |

`docs/ceph-backup.md` covers the worker's snapshots and its alerts: an item
not backed up for a day, or never, fires `CephBackupNotCovered` or its
siblings. To see when each was last backed up:

```sh
homelab_ceph_backup_last_success_timestamp_seconds{kind="rbd",name="forgejo/forgejo-data"}
homelab_ceph_backup_last_success_timestamp_seconds{kind="rgw",name="forgejo"}
```

Each copy is crash-consistent on its own, and the three are taken at
different times. A restore lines them up on the volume's snapshot: the
database is recovered to a minute before it, so every repository the database
knows is on the volume, and the bucket snapshot of the same run is newer
still, so every object the database refers to is in it. The bucket copy holds
object names and contents only (`docs/ceph-backup.md`), which is all Forgejo
reads back. `secret-key` decrypts what Forgejo encrypted in the database (2FA,
OAuth2 client secrets, mirror credentials): a restore keeps the one in
OpenBao.

## Restore drill

Brings up a second Forgejo in the namespace `forgejo-restore-test` on copies
of all three stores, checks it, and deletes it. Nothing live is written to;
the live postgres and Forgejo are only read. The manifests are in
`restore-drill/`, which `kubectl apply -f manifests/forgejo/` does not apply.
Commands run from `k8s/` unless they say "on a storage node" (joor, zah or
frul). About half an hour.

1. Pick the snapshots. On a storage node, the newest volume and bucket
   snapshots with their start times:
   ```sh
   sudo ceph-restore-kopia snapshot list --all --json | jq -r '.[]
     | select((.tags["tag:namespace"] == "forgejo" and .tags["tag:pvc"] == "forgejo-data")
              or .tags["tag:bucket"] == "forgejo")
     | "\(.startTime) \(.id) \(.tags["tag:pvc"] // .tags["tag:bucket"])"' | sort | tail -4
   ```
   Take a `forgejo-data` snapshot (`DATA_SNAP`) and the `forgejo` bucket
   snapshot right after it (`BUCKET_SNAP`, the same run). The database
   target is a minute before the volume snapshot started:
   ```sh
   TARGET=$(date -u -d "<DATA_SNAP startTime> - 1 minute" '+%Y-%m-%d %H:%M:%S+00')
   ```
   It must be inside the postgres recovery window:
   `kubectl -n postgres get objectstore postgres-backups -o jsonpath='{.status.serverRecoveryWindow}'`.
   Note the live numbers to compare with later (read-only):
   ```sh
   kubectl -n postgres exec postgres-1 -c postgres -- psql -U postgres -d forgejo -Atc \
     'select (select count(*) from repository), (select count(*) from "user"), (select count(*) from issue), (select count(*) from attachment), (select count(*) from lfs_meta_object)'
   ```
2. Namespace and empty volumes, then fill the volumes. `ceph-restore` takes
   any snapshot ID, so the bucket snapshot goes onto a volume too:
   ```sh
   kubectl apply -f manifests/forgejo/restore-drill/namespace.yaml -f manifests/forgejo/restore-drill/pvcs.yaml
   ```
   On a storage node:
   ```sh
   sudo ceph-restore forgejo-restore-test forgejo-data <DATA_SNAP>
   sudo ceph-restore forgejo-restore-test forgejo-bucket <BUCKET_SNAP>
   ```
   (Size `forgejo-bucket` in `pvcs.yaml` to at least
   `sudo radosgw-admin bucket stats --bucket forgejo`'s size first.)
3. The database: the whole shared postgres, recovered to `TARGET` into the
   scratch cluster `forgejo-db` (as in `manifests/postgres/README.md`,
   "Restore"). Copy in the backup bucket's key, then apply:
   ```sh
   kubectl -n postgres get secret postgres-backups-s3 -o json \
     | jq '{apiVersion,kind,type,data,metadata:{name:.metadata.name,namespace:"forgejo-restore-test"}}' \
     | kubectl apply -f -
   kubectl apply -f manifests/forgejo/restore-drill/objectstore.yaml
   sed "s/TARGET_TIME/$TARGET/" manifests/forgejo/restore-drill/cluster.yaml | kubectl apply -f -
   kubectl -n forgejo-restore-test wait --for=condition=Ready cluster/forgejo-db --timeout=30m
   kubectl -n forgejo-restore-test logs forgejo-db-1 -c postgres | grep -i 'recovery stopping'
   ```
   The last line shows the transaction recovery stopped before, at `TARGET`.
4. A password for the restored `forgejo` role (it logs in with a certificate
   on the live cluster) and fresh Forgejo secrets, in the Secret
   `forgejo-drill-secrets`:
   ```sh
   D=$(mktemp -d)
   for s in SECRET_KEY INTERNAL_TOKEN JWT_SECRET LFS_JWT_SECRET; do
     f=$(echo "$s" | tr A-Z_ a-z-)
     nix run ..#forgejo -- generate secret "$s" > "$D/$f"
   done
   openssl rand -hex 24 | tr -d '\n' > "$D/db-password"
   kubectl -n forgejo-restore-test exec -i forgejo-db-1 -c postgres -- \
     psql -U postgres -v ON_ERROR_STOP=1 -v pw="$(cat "$D/db-password")" <<'SQL'
   ALTER ROLE forgejo PASSWORD :'pw';
   SQL
   kubectl -n forgejo-restore-test create secret generic forgejo-drill-secrets --from-file="$D"
   rm -r "$D"
   ```
5. Forgejo on the copies. Its `app.ini` (`restore-drill/configmap.yaml`)
   turns off mirrors and sends webhooks only to loopback, so the copy acts on
   nothing outside the namespace:
   ```sh
   kubectl apply -f manifests/forgejo/restore-drill/configmap.yaml -f manifests/forgejo/restore-drill/deployment.yaml
   kubectl -n forgejo-restore-test rollout status deploy/forgejo
   kubectl -n forgejo-restore-test exec deploy/forgejo -- forgejo admin user create --admin \
     --username drill-admin --email drill-admin@localhost.invalid --random-password --must-change-password=false
   kubectl -n forgejo-restore-test port-forward deploy/forgejo 3000:3000 &
   ```
6. Check it:
   - `kubectl -n forgejo-restore-test exec deploy/forgejo -- forgejo doctor check --run check-db-version,check-db-consistency,storages,synchronize-repo-heads`
     passes. `storages` prints how many attachments, LFS objects and avatars
     are in the restored bucket; they and the counts of
     ```sh
     kubectl -n forgejo-restore-test exec forgejo-db-1 -c postgres -- psql -U postgres -d forgejo -Atc \
       'select (select count(*) from repository), (select count(*) from "user"), (select count(*) from issue), (select count(*) from attachment), (select count(*) from lfs_meta_object)'
     ```
     match the live numbers from step 1, less what changed since the snapshot.
   - At http://localhost:3000, signed in as `drill-admin` with the printed
     password: Site administration lists every repository and user; an issue
     with an attachment shows it, and avatars load.
   - Every repository clones and is whole, with the refs live had at the
     snapshot (`git ls-remote` against `ssh://git@git.home.garvey.sh/<owner>/<repo>.git`
     for live):
     ```sh
     git clone --mirror http://drill-admin:<password>@localhost:3000/<owner>/<repo>.git /tmp/drill-<repo>.git
     git -C /tmp/drill-<repo>.git fsck --full
     git -C /tmp/drill-<repo>.git lfs fetch --all     # repositories with LFS
     ```
   Expected: 2FA and the Authelia login do not work here (the drill's
   `SECRET_KEY` is not the live one, and the login source points at
   git.home.garvey.sh).
7. Clean up, and note the drill below:
   ```sh
   kill %1
   kubectl delete namespace forgejo-restore-test    # the copies' volumes go with it
   rm -rf /tmp/drill-*.git
   ```

Drills done: none yet.

## Restore

The drill's steps 1 to 3 make the copies; these put them back into the live
Forgejo. Restore only the stores that were lost or damaged, but keep them
lined up as in "Backups": a database recovered past the volume's snapshot
can refer to repositories and commits the volume does not have.

1. Stop Forgejo: `kubectl -n forgejo scale deploy/forgejo --replicas=0`.
2. Drill step 1 for `DATA_SNAP`, `BUCKET_SNAP` and `TARGET`. For the database
   alone, `TARGET` can instead be any time in the recovery window, such as
   just before a bad change.
3. Volume, on a storage node: `sudo ceph-restore forgejo forgejo-data <DATA_SNAP>`
   (`docs/ceph-backup.md`, section 2).
4. Database: drill steps 2 (namespace only) and 3 for the scratch cluster,
   then replace the live database's contents with its `forgejo` database:
   ```sh
   kubectl -n forgejo-restore-test exec forgejo-db-1 -c postgres -- pg_dump -U postgres -Fc forgejo > forgejo.dump
   kubectl -n postgres exec -i postgres-1 -c postgres -- psql -U postgres -d forgejo -v ON_ERROR_STOP=1 <<'SQL'
   DROP SCHEMA public CASCADE;
   CREATE SCHEMA public AUTHORIZATION pg_database_owner;
   SQL
   kubectl -n postgres exec -i postgres-1 -c postgres -- pg_restore -U postgres -d forgejo --no-owner --role=forgejo --exit-on-error < forgejo.dump
   ```
   (The live cluster holds other apps' databases too, so a whole-cluster
   recovery is not the way back for one app.)
5. Bucket, if its objects were lost: `docs/ceph-backup.md`, section 3, with
   bucket `forgejo` and `BUCKET_SNAP`, using `rclone copy`. Objects newer than
   the database are left as orphans, which `forgejo doctor check --run
   storages` reports.
6. Start Forgejo (`kubectl -n forgejo scale deploy/forgejo --replicas=1`),
   run the doctor checks of drill step 6 in it, sign in and clone a
   repository. Then `kubectl delete namespace forgejo-restore-test` and
   `rm forgejo.dump`.

## Metrics

Not scraped yet. Forgejo serves `/metrics` outside its sign-in check, so with
metrics on and no token anyone on the LAN could read the counts there (users,
repositories, issues), which D3 rules out. A token is possible but costs a
stored secret twice: Forgejo takes it only inline in `app.ini` (`[metrics]
TOKEN`, no `_URI` form), so `app.ini` would have to be rendered at start from
the ConfigMap plus OpenBao, and Prometheus would need the same token for a
`ScrapeConfig` with `authorization`. Until that is worth it, health is visible
as the pod's readiness (`/api/healthz`, which checks the database) in
kube-state-metrics.
