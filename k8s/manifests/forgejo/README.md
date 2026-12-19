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
- **Backups:** postgres is in its daily backups (`manifests/postgres/README.md`);
  the bucket and the volume are ait nix-eWI6l.1.5.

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
