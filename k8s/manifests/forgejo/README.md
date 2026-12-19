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

Access (D3 in ait nix-eWI6l): `REQUIRE_SIGNIN_VIEW`, registration off, no
OpenID, no anonymous access to anything. Accounts are the human (Authelia
OIDC), a break-glass admin and machine accounts, all made by an admin (ait
nix-eWI6l.1.4). Machines push with their JWT-SVID through a Generic-JWT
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
8. Accounts and the Authelia login: ait nix-eWI6l.1.4.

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
