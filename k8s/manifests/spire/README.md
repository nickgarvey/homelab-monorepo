# spire

SPIRE issues workload identities in the SPIFFE trust domain
`spiffe://home.garvey.sh`: X.509-SVIDs and JWT-SVIDs, delivered to pods through
the Workload API (the agent socket, mounted by the `csi.spiffe.io` CSI driver).
It is rendered from the `spire` chart into `vendor/spire/spire.yaml`, with its
CRDs in `vendor/spire-crds/`; the values and the reason for each are in
`vendor/spire/values.yaml`.

## One CA, two registries

SPIRE's CA is not a second root. Its server requests a 24-hour intermediate CA
from OpenBao's `pki-cluster` mount, the key behind the `cluster-ca` ClusterIssuer
(UpstreamAuthority `vault`, `docs/openbao.md`, "Cluster CA"), so every SVID
chains to the same root as the certificates cert-manager issues, and the root's
name constraint (URIs under `home.garvey.sh`) still applies. It logs in with its
own ServiceAccount token (audience `openbao`), and OpenBao's `spire-server`
policy allows only the exact request SPIRE makes. OpenBao is verified against
Let's Encrypt's roots in `openbao-ca.yaml`.

Identities are granted in one of two places (see `manifests/cert-manager/README.md`):

- **SPIRE** (this directory): every pod outside `kube-system`, `kube-public`,
  `local-path-storage` and `spire` gets
  `spiffe://home.garvey.sh/ns/<namespace>/sa/<service account>` (the chart's
  default ClusterSPIFFEID). The excluded namespaces are the controller-manager's
  `ignoreNamespaces` and that ClusterSPIFFEID's `namespaceSelector`, both in
  `vendor/spire/spire.yaml`. The agent attests the pod's real ServiceAccount
  through the kubelet. Pods that share a ServiceAccount (often `default`) share
  the identity, so a workload that something grants access to needs its own.
  The default is a fallback: a pod that another ClusterSPIFFEID matches gets
  only that one's identity. The one other is `openshell-sandboxes`
  (`vendor/spire/values.yaml`): each OpenShell sandbox's supervisor pod gets
  `spiffe://home.garvey.sh/agent/<type>/<sandbox-id>`, which it uses for
  provider token grants (`manifests/openshell/README.md`).
- **cert-manager + approver-policy**: identities whose consumer reads a
  Kubernetes Secret (CloudNativePG's server and replication certificates,
  Temporal's postgres client certificate). SPIRE does not write Secrets.

An identity grants nothing by itself; what each one may do is decided by the
service that trusts it.

A service that trusts the root accepts SVIDs as well as the certificates
approver-policy gates. An SVID's subject carries `O=SPIRE,C=US` and, as its CN,
the entry's first DNS name, so a service that maps a certificate to an account
by CN alone would let a SPIRE entry with that DNS name in. Postgres matches the
whole subject DN instead (`manifests/postgres/cluster.yaml`), which an SVID
never equals. Before giving a ClusterSPIFFEID or ClusterStaticEntry DNS names,
check every service that trusts `cluster-ca` for a CN-only match.

## Layout

Everything is in the namespace `spire`. The server (one replica, with the
controller-manager beside it) runs on the control-plane nodes fus/ro/dah and
keeps its sqlite datastore on a Longhorn volume, so it keeps working with the
Ceph nodes down. The agent and CSI driver are DaemonSets on every node. While
the server is unavailable, agents keep serving the SVIDs they hold until they
expire (the chart's TTLs: X.509 4h, JWT 1h).

SPIRE's CA is RSA-2048 and also signs JWT-SVIDs; Ceph RGW validates JWKS keys
without an x5c chain only for RSA, so keep it RSA.

## OIDC discovery: `https://spiffe-oidc.home.garvey.sh`

The `iss` of every JWT-SVID. The OIDC discovery provider (a Deployment on
fus/ro/dah) serves `/.well-known/openid-configuration` and the JWKS there, so
services outside the cluster can validate JWT-SVIDs; Ceph RGW's STS is the first.
It terminates TLS itself on the LoadBalancer `2001:470:482f:2::5007:443`, with a
Let's Encrypt certificate (`certificate.yaml`, DNS-01 through Knot; the AAAA and
the `certManagerAcme` entry are in `modules/networking/dns.nix`). It re-reads the
certificate files every minute, so renewals need no restart.

RGW trusts this host through ordinary certificate validation: it fetches the
discovery document and JWKS over HTTPS with the system CAs (`rgw_verify_ssl`,
on by default). The provider is registered in RGW with a thumbprint, the SHA-1
of the last certificate of the served chain (today the `ISRG Root YR`
cross-sign, `ab9d0263244dd0326eb67015705a667e79cfe998`), but RGW does not check
it: thumbprint pinning only runs with `rgw_enable_jwks_url_verification`, which
stays off (`modules/services/ceph.nix`; its connection is IPv4-only), and keys
without an x5c chain, which is all SPIRE publishes, never use thumbprints. A
change in the chain Let's Encrypt hands out therefore changes nothing.

## NixOS hosts: `spire.home.garvey.sh:443`

The server API also has a LoadBalancer, `2001:470:482f:2::5016:443` (AAAA in
`modules/networking/dns.nix`), so agents on NixOS hosts can reach it. They
verify the server by its SVID, `spiffe://home.garvey.sh/spire/server`, against
`pki/root.crt`; the name carries no certificate of its own. Without an agent or
admin SVID a caller may only attest or read the trust bundle.

Hosts attest with x509pop, using their `<host>.home.garvey.sh` certificate from
OpenBao's hosts CA (`modules/services/pki-dns-cert.nix`). The server trusts
`pki/dns-ca.crt` alone (copied into `vendor/spire/values.yaml`; the
`pki-root-copies` flake check keeps the copy equal), not the root, which also
signs every cluster certificate and SVID. The agent ID comes from the certificate's CN:
`spiffe://home.garvey.sh/spire/agent/x509pop/<host>.home.garvey.sh`. It stays
the same across the weekly renewals (x509pop lets an agent re-attest), so
registration entries parented to it survive them.

Whoever can write a name's `_acme-challenge` in Knot can get a hosts-CA
certificate for that name and attest as `x509pop/<name>`. That includes
cert-manager for the `certManagerAcme` names. An agent ID grants nothing by
itself: only entries parented to a host's exact ID give its workloads
identities, and the k3s nodes' entries are parented to their `k8s_psat` IDs.

The agent is `modules/services/spire-agent.nix` (needs `pki-dns-cert.nix` on
the same host). Its Workload API socket is `/run/spire/agent/public/api.sock`,
and it tells services apart by systemd unit. Entries for host services are
ClusterStaticEntries in `host-entries.yaml`, with IDs
`spiffe://home.garvey.sh/host/<host>/<service>` and selector
`systemd:id:<unit>`. Hosts running an agent: lydia, wabbajack, talos, dovahkiin,
winterhold, dragonsreach, fus, ro, dah, joor, zah, frul.

## S3 on Ceph RGW

An app reaches its RGW buckets with its JWT-SVID instead of a static key: RGW's
STS (AssumeRoleWithWebIdentity) trades the token for 1h credentials of the
app's role. The roles live in the RGW account `k8s` (`RGW77873637642885287`),
which trusts this OIDC provider with client ID (audience) `rgw.home.garvey.sh`.

1. Give the app its own ServiceAccount (pods sharing one share the role).
2. Declare it in `modules/services/rgw-roles.nix` (namespace, ServiceAccount,
   bucket prefix), bump `services.rgwRoles.version` there, and deploy a
   Ceph node (joor, zah or frul). Its role,
   `arn:aws:iam::RGW77873637642885287:role/nix-managed/<name>`, may use only
   buckets starting with the prefix, and creates them itself.
3. In the pod: keep a JWT-SVID with audience `rgw.home.garvey.sh` in a file
   (spiffe-helper as a native sidecar), and set `AWS_WEB_IDENTITY_TOKEN_FILE`,
   `AWS_ROLE_ARN`, `AWS_ROLE_SESSION_NAME` and
   `AWS_ENDPOINT_URL_STS=https://rgw.home.garvey.sh`, with the S3 endpoint
   `https://rgw.home.garvey.sh`. No `AWS_ACCESS_KEY_ID` may be set: static keys
   win over web identity in the AWS SDKs.

When testing a denial with the AWS CLI, use `aws s3api`: `aws s3` reports some
of RGW's AccessDenied responses as "argument of type 'NoneType' is not iterable".

## Apply (from `k8s/`)

OpenBao's `pki-cluster` mount and `k8s` auth (`pki/openbao/`), cert-manager,
approver-policy and `manifests/cert-manager/` must already be in place, and
Longhorn. The OIDC provider cannot start until its certificate Secret exists,
which needs the router deployed with `spiffe-oidc` in `certManagerAcme`.

```sh
kubectl apply -f vendor/spire-crds/spire-crds.yaml
kubectl apply -f manifests/spire/openbao-ca.yaml       # after the namespace exists
kubectl apply -f manifests/spire/certificate.yaml   # after the namespace exists
kubectl -n spire wait --for=condition=Ready certificate/spiffe-oidc-tls --timeout=5m
kubectl apply -f vendor/spire/spire.yaml
kubectl apply -f manifests/spire/network-policy.yaml
kubectl apply -f manifests/spire/host-entries.yaml
kubectl -n spire rollout status statefulset/spire-server
kubectl -n spire rollout status daemonset/spire-agent
kubectl -n spire rollout status deployment/spire-spiffe-oidc-discovery-provider
```

On a bare cluster, `vendor/spire/spire.yaml` creates the namespace: apply it
first, then the certificate; the provider pod waits for its Secret.

The chart's Helm hooks are not rendered. The ones it has only run tests and
relax the controller-manager's webhook during a Helm install; none is needed
here.

## Checks

```sh
kubectl -n spire exec spire-server-0 -c spire-server -- spire-server healthcheck
kubectl -n spire exec spire-server-0 -c spire-server -- spire-server agent list
kubectl -n spire get certificaterequests   # SPIRE's CA request: Approved, Ready
curl -s https://spiffe-oidc.home.garvey.sh/.well-known/openid-configuration
curl -s https://spiffe-oidc.home.garvey.sh/keys      # kty RSA, n/e, no x5c
# From a host: the server API answers (TLS with its SVID, URI SAN spire/server)
openssl s_client -connect spire.home.garvey.sh:443 </dev/null 2>/dev/null | openssl x509 -noout -ext subjectAltName
# Host agents (x509pop) and the entries parented to them
kubectl -n spire exec spire-server-0 -c spire-server -- spire-server agent list
kubectl -n spire exec spire-server-0 -c spire-server -- spire-server entry show -parentID spiffe://home.garvey.sh/spire/agent/x509pop/lydia.home.garvey.sh
```
