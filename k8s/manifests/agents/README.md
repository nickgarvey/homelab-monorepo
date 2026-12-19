| `pi-browser-mcp` | `/agent/pi/` | `browser-mcp` | Authelia access token for `https://mcp.home.garvey.sh/browser/mcp` (10 minutes), for pi-box sandboxes with `--browser` (`agents/README.md`, "pi-box") |
# agents

The agents worker's namespace. The worker runs agent sessions in OpenShell
sandboxes; the agents themselves are in the repo root's `agents/`.

## The worker

`deployment.yaml` runs `agents-worker` (`packages/agents`): the `ChatSession`,
`SessionCoordinator`, `SandboxReaper` and `Wakeup` workflows on task queue
`agents` in Temporal namespace `agents`. Each conversation is a `ChatSession`
with workflow ID `chat/<type>/<conversation>`; a message is its Update
`message`, sent with Update-with-Start, and the Update's result is the reply.
A conversation of a type with wake-ups also has a `Wakeup`,
`wakeup/<type>/<conversation>` ("Wake-ups" in `agents/README.md`). Sessions
keep their records in the `agents` database, and pi's session files go to RGW
bucket `agent-sessions`. The agent types are read from the
`agents-desired-state` ConfigMap, which `nix run .#agents-apply` writes; a
publish reaches the next turn without a restart.

### The reaper

A stopped sandbox keeps its PVC. The `sandbox-reaper` Schedule, which the
worker creates at start (and puts back if it was changed), runs the
`SandboxReaper` workflow hourly, skipping a run while the last is still going.
It deletes, each with its own activity that checks again first:

1. **Expired**: sandboxes stopped longer than their type's
   `session.retention` (7 days unless declared; also for a type no longer
   published), and their PVCs. A row a message has claimed since, or that
   stopped again since, is skipped.
2. **Stuck**: rows left in `deleting` by a crash.
3. **Orphans**: sandboxes labelled `managed-by=agents-worker` whose name no
   live row holds. Names are recorded before a sandbox is created, so a
   create in progress is never taken for one.
4. **Vanished**: stopped rows whose sandbox is gone from the gateway (deleted
   by hand) are marked deleted, so the next message creates a fresh one.

Only stopped rows are expired or marked vanished; a running session's lost
sandbox is replaced by its next turn. The run's result counts each step and
names what it deleted. To run it now, from the break-glass path:

```sh
temporal schedule trigger --schedule-id sandbox-reaper --address 127.0.0.1:7236 --namespace agents
```

### Metrics and alerts

The worker serves the Temporal SDK's metrics on port 9090 (`/metrics`),
scraped by `pod-monitor.yaml`. The alerts in
`manifests/prometheus/rules/agents.yaml` email when the worker is down, no
reaper run has completed for 3 hours, reap steps fail in two runs in a row,
or stopping a sandbox has failed for over an hour.

The gateway's certificate is issued by the cluster-ca ClusterIssuer, so the
worker trusts it with the `ca.crt` of its own gateway certificate's Secret,
the same root.

The image is `nix build .#agents-worker-image`; its tag is the store hash of
`packages/agents`, so any change there changes the tag in `deployment.yaml`:

```sh
nix build .#agents-worker-image
skopeo copy docker-archive:result docker://oci.garvey.sh/agents-worker:$(nix eval --raw .#agents-worker-image.imageTag)
```

To send a message by hand, from the Temporal break-glass path ("Ports" in
`manifests/temporal/README.md`):

```sh
temporal workflow execute-update-with-start --address 127.0.0.1:7236 \
  --namespace agents --task-queue agents --type ChatSession \
  --workflow-id chat/habit-admin/<conversation> --id-conflict-policy UseExisting \
  --input '{"Type":"habit-admin","Conversation":"<conversation>"}' \
  --update-name message --update-input '{"Text":"hello"}'
```

## Identity at the OpenShell gateway

The worker logs in to the gateway with `openshell-certificate.yaml`: a 24h
client certificate from the cluster CA with subject
`CN=agents-worker, OU=openshell`, which the gateway reads as user
`agents-worker` with its user role (see "Certificate users" in
`manifests/openshell/README.md`). The `cluster-agents-worker` policy in
`manifests/cert-manager/cluster-policies.yaml` allows that subject only to
Certificates in this namespace. The OpenShell Go SDK reads the files once, when
a client is made, so the worker makes a new client when they change. The
certificate has no URI SAN, which the gateway would refuse. The gateway's own
certificate is from the same CA, so the Secret's `ca.crt` verifies it.

The user role reaches only the gateway workspace `agents`, of which the
operator makes it a member; elsewhere it is refused "not a member of
workspace". Profiles, providers and workspaces stay with the operator: profile
import needs the workspace's admin role. Profiles and providers belong to a
workspace, so `agents` needs its own, imported with `--workspace agents`.
Checked 2026-10-11 from a pod holding the certificate: create, exec, stop,
start, exec, delete in `agents`; refused in `default` and refused `profile
import`.

## Temporal, Postgres and RGW

All three know the worker by its ServiceAccount, `agents-worker`:

- **Temporal**: its X.509-SVID
  (`spiffe://home.garvey.sh/ns/agents/sa/agents-worker`) has `write` in the
  Temporal namespace `agents` (`manifests/temporal/authz-configmap.yaml`).
  That covers its activities' own client calls too (Update-with-Start,
  Signal-with-Start and queries), which need at most `write`.
- **Postgres**: the `agents` role and database, logged in with
  `postgres-client-certificate.yaml` (CN `agents`, 24h), the only login
  `manifests/postgres/cluster.yaml` accepts for the role. The
  `cluster-agents-postgres` policy allows it only here.
- **RGW**: the role `agents-worker` in `modules/services/rgw-roles.nix`, for
  buckets starting with `agent-sessions`, reached with a JWT-SVID through STS
  ("S3 on Ceph RGW" in `manifests/spire/README.md`). Its ARN is
  `arn:aws:iam::RGW77873637642885287:role/nix-managed/agents-worker`.

## The token service

`agent-token` (`packages/agents`, `cmd/agent-token`) hands out credentials to
SPIFFE identities: an OAuth2 token endpoint for the `client_credentials`
grant, with a JWT-SVID as the client assertion. It is what OpenShell provider
profiles with a `token_grant` call ("Provider token grants" in
`manifests/openshell/README.md`), so a sandbox's model key or data token never
lives in the sandbox; any in-cluster workload can use it with its own pod SVID
too. Nothing about where a request comes from counts: pod IPs are reachable
from the LAN, so the JWT-SVID is the only thing it trusts.

```
POST https://agent-token.agents.svc.cluster.local/token
Content-Type: application/x-www-form-urlencoded

grant_type=client_credentials
client_assertion_type=urn:ietf:params:oauth:client-assertion-type:jwt-spiffe   (or ...:jwt-bearer)
client_assertion=<JWT-SVID>
audience=<what the credential is for>
```

The JWT-SVID must be signed by a key in the trust domain's JWT bundle (from
the SPIRE Workload API), be unexpired, have a SPIFFE ID in `home.garvey.sh`,
and carry exactly one audience,
`spiffe://home.garvey.sh/ns/agents/sa/agent-token`, the service's own ID. A
token for several audiences is refused, so no other service that received it
could replay it here. `scope` is refused. A grant is answered
`{"access_token": ..., "token_type": "Bearer", "expires_in": <seconds>}` with
`Cache-Control: no-store`; anything else is an OAuth error,
`{"error": ..., "error_description": ...}`: `invalid_client` (401) for a bad
assertion, `invalid_target` (400) when no grant matches, `invalid_request`,
`unsupported_grant_type` or `invalid_scope` (400) for a malformed request. The
supervisor logs both fields and answers the agent's request with a 502.

**Grants** are in `agent-token-configmap.yaml`, read at start (restart the
Deployment after a change; it refuses to start on a bad one). Each maps a
SPIFFE ID path and a requested `audience` to one credential:

```yaml
grants:
  - name: pi-litellm
    path: /agent/pi/              # ends in "/": every ID below it; otherwise exactly this ID
    audience: litellm
    static:                       # a secret from a file, e.g. a litellm virtual key
      file: /etc/agent-token/credentials/litellm-pi
      expiresIn: 5m               # the expires_in sent, so how long the supervisor caches it
  - name: habit-data
    path: /agent/habit-helper/
    audience: habit-data
    jwt:                          # an HS256 JWT signed with the key in keyFile, e.g. for PostgREST
      keyFile: /etc/agent-token/habit-data/postgrest-jwt-key
      ttl: 5m
      claims: {role: habit_agent, aud: habit-data} # plus sub (the SPIFFE ID), iat and exp, set by the service
  - name: pi-browser-mcp
    path: /agent/pi/
    audience: browser-mcp
    oauth2:                       # a token from another authorization server, by client_credentials
      tokenURL: https://auth.home.garvey.sh/api/oidc/token
      clientID: pi-box-browser
      secretFile: /etc/agent-token/credentials/pi-box-browser  # client_secret_basic
      audience: https://mcp.home.garvey.sh/browser/mcp           # sent as `audience`; scope is optional
```

`expiresIn` and `ttl` default to 5m and may be 1m to 1h. A static secret must
be a token68 string (what the supervisor accepts); a JWT key at least 32
bytes, as for PostgREST's `jwt-secret`. An `oauth2` grant's token is kept and
handed out again until a minute before it expires, and its `expires_in` is
that remaining time, so the supervisor asks again before it lapses; a failed
request is not kept. Its client secret never leaves agent-token. The service refuses to start if two
grants for one audience could match the same ID, if a grant covers
`/agent/untyped/` (sandboxes created without an agent type, whose creator chose
no identity), or if a file is missing or invalid. Credential files are read
again for every grant, but they come from OpenBao at mount time
(`agent-token-secret-provider-class.yaml`, docs/openbao.md "Pod secrets"), so a
changed value goes out after `kubectl -n agents rollout restart
deploy/agent-token`. The values are in `secrets/openbao/agents/agent-token.yaml`. The
credential files are in one directory, `/etc/agent-token/credentials`: the
litellm virtual keys (`litellm` and `litellm-habit-admin`) and two throwaway
test values, `test-static-token` and `test-jwt-key` (`credentials`), that no
grant uses. `pi-box-browser` (`authelia`) is the Authelia client secret of
the `pi-browser-mcp` grant (client `pi-box-browser` in
`manifests/authelia/configmap.yaml`, which holds its pbkdf2 digest).
The `habit-data` and `habit-admin` grants (Habit Helper's PostgREST,
`manifests/habit-helper/README.md`) sign with `postgrest-jwt-key`, mounted at
`/etc/agent-token/habit-data`; PostgREST holds the same key. The
`habit-admin-api` grant signs with `jwt-key`, mounted at
`/etc/agent-token/admin-api`; the bridge holds the same key.

The committed grants:

| Grant | SPIFFE IDs | Audience | Credential |
|---|---|---|---|
| `pi-litellm` | `/agent/pi/` (pi-box) | `litellm` | `litellm-pi` (alias `pi`: `browser-driver`, `qwen4-35b-a3b-wabbajack`, `qwen4-35b-a3b`) |
| `habit-helper-litellm` | `/agent/habit-helper/` | `litellm` | `litellm-habit-helper` (alias `habit-helper`: `habit-helper`) |
| `habit-data` | `/agent/habit-helper/` | `habit-data` | JWT with `role: habit_agent` |
| `habit-admin` | `/ns/agents/sa/agents-matrix` (the bridge's pod) | `habit-data` | JWT with `role: habit_admin` |
| `habit-admin-litellm` | `/agent/habit-admin/` | `litellm` | `litellm-habit-admin` (alias `habit-admin`: `habit-admin`) |
| `habit-admin-api` | `/agent/habit-admin/` | `habit-admin` | JWT with `aud: habit-admin`, which the bridge's admin API checks |
| `factory-heavy-wabbajack-litellm` | `/host/wabbajack/factory-heavy` (the factory's heavy-runner worker) | `litellm` | `litellm-factory-implementer` (alias `factory-implementer`) |

litellm decides what each key may call ("Keys" in
`manifests/litellm/README.md`). They go out with `expiresIn: 1h`, which only
sets how long a supervisor caches one: it keeps a granted token for
`expires_in` less 30 seconds (at most an hour) and asks again after that, or
for the profile's `cache_ttl` instead if it sets one (`0s`: every request).

**HTTPS.** The certificate (`agent-token-certificate.yaml`) is from the
cluster-ca ClusterIssuer, for the Service's names only; the
`cluster-agent-token` policy in `manifests/cert-manager/cluster-policies.yaml`
allows exactly those, and only here. Our supervisor image trusts the cluster-ca
root (`packages/openshell`), which is how a profile's `https://` token endpoint
verifies. It is a cert-manager certificate rather than the pod's X.509-SVID
because the supervisor's TLS library (rustls-webpki) refuses certificates
with a URI SAN under the root's name constraint ("Certificate users" in
`manifests/openshell/README.md`). The service reloads the files when
cert-manager renews them.

**Network.** In the cluster the Service is ClusterIP. Services on NixOS hosts
with a SPIRE identity (`spiffe://home.garvey.sh/host/<host>/<service>`) reach
it on the LAN at `https://agent-token-lan.agents.k8s.home.garvey.sh/token`
(`agent-token-service-lb.yaml`, `2001:470:482f:2::5021`), whose
CiliumNetworkPolicy opens 443 to all: the JWT-SVID and the grants gate every
request, wherever it comes from. Such callers verify the certificate against
their SPIRE trust bundle. A grant under `/host/` must name one service
exactly; a prefix would hand the credential to every service on a host.

A profile using it:

```yaml
credentials:
  - name: api_key
    auth_style: bearer
    header_name: Authorization
    token_grant:
      grant_type: client_credentials
      token_endpoint: https://agent-token.agents.svc.cluster.local/token
      jwt_svid_audience: spiffe://home.garvey.sh/ns/agents/sa/agent-token
      client_assertion_type: urn:ietf:params:oauth:client-assertion-type:jwt-spiffe
      audience: litellm
```

The image is `nix build .#agent-token-image`, tagged like the worker's (the
store hash of `packages/agents`):

```sh
nix build .#agent-token-image
skopeo copy docker-archive:result docker://oci.garvey.sh/agent-token:$(nix eval --raw .#agent-token-image.imageTag)
```

## The Matrix bridge

`agents-matrix` (`matrix-*.yaml`; what it does is in `agents/README.md`,
"Matrix") runs the agents-worker image with its own ServiceAccount,
`agents-matrix`:

- **Temporal**: its X.509-SVID
  (`spiffe://home.garvey.sh/ns/agents/sa/agents-matrix`, kept fresh by
  spiffe-helper) has `write` in the namespace `agents`, for Update-with-Start
  on the `ChatSession`s, cancelling `Wakeup`s, and polling the
  `agents-matrix` task queue, where it posts wake-up replies.
- **Synapse**: the appservice registration (`registration` in
  `secrets/openbao/agents/agents-matrix.yaml`, mounted from OpenBao by
  `matrix-secret-provider-class.yaml`) holds the
  `as_token` the bridge acts as the agents' users with, and the `hs_token`
  Synapse sends with each transaction to
  `http://agents-matrix.agents.svc.cluster.local:8009` (`matrix-service.yaml`).
  That hop is plaintext inside the cluster; the bridge refuses a transaction
  without the `hs_token`. Synapse has the same registration as
  `appservice-agents.yaml` in `secrets/openbao/matrix/synapse.yaml`.
- **Habit Helper's PostgREST**, for the admin API: spiffe-helper also keeps
  a JWT-SVID for agent-token (`/run/spiffe/jwt_svid.token`), which the
  `habit-admin` grant (`agent-token-configmap.yaml`) trades for a 5-minute
  PostgREST token with role `habit_admin`.
- **The admin API**, which the habit-admin agent's sandboxes reach at
  `http://agents-matrix.agents.svc.cluster.local:8010/run`
  (`agents/habit-admin/admin-api-profile.yaml`): the bridge refuses a request
  without a JWT signed with `jwt-key`
  (`admin-api` in `secrets/openbao/agents/agents-matrix.yaml`; agent-token's
  `secrets/openbao/agents/agent-token.yaml` holds the same value) and carrying
  `aud: habit-admin`.

Its state is in Matrix and Temporal only, so it can be restarted at any time;
a turn running at the time still finishes, but its reply is not posted. A
wake-up reply waits in Temporal for the bridge, up to an hour.

To change the registration (a new agent type's user, new tokens), change both
copies the same way, decrypting only into a pipe:

```sh
sops -d secrets/openbao/agents/agents-matrix.yaml \
  | yq '.secrets.registration["registration.yaml"]'   # check the current namespace
# Edit with `sops secrets/openbao/agents/agents-matrix.yaml`, then copy it into Synapse's:
REG=$(sops -d secrets/openbao/agents/agents-matrix.yaml | yq '.secrets.registration["registration.yaml"]')
printf '%s\n' "$REG" | jq -Rs . \
  | sops set --value-stdin secrets/openbao/matrix/synapse.yaml '["secrets"]["secrets"]["appservice-agents.yaml"]'
unset REG
homelab-secrets push secrets/openbao/agents/agents-matrix.yaml \
  secrets/openbao/matrix/synapse.yaml
kubectl -n matrix rollout restart deploy/synapse
kubectl -n agents rollout restart deploy/agents-matrix
```

## Apply (from `k8s/`)

`manifests/cert-manager/cluster-policies.yaml` first, and the gateway with
`mtls_auth` (`manifests/openshell/README.md`).

```sh
kubectl apply -f manifests/agents/namespace.yaml
kubectl apply -f manifests/agents/service-account.yaml
kubectl apply -f manifests/agents/openshell-certificate.yaml
kubectl -n agents wait --for=condition=Ready certificate/agents-worker-openshell
openshell workspace create --name agents
openshell workspace member add --workspace agents --subject agents-worker --role user
```

The platform, with `manifests/cert-manager/cluster-policies.yaml` applied:

```sh
kubectl apply -f manifests/agents/postgres-client-certificate.yaml
kubectl apply -f manifests/postgres/cluster.yaml -f manifests/postgres/databases.yaml
kubectl -n postgres exec postgres-1 -c postgres -- psql -U postgres -c \
  'REVOKE CONNECT ON DATABASE agents FROM PUBLIC; GRANT CONNECT ON DATABASE agents TO agents;'
kubectl apply -f manifests/temporal/authz-configmap.yaml
kubectl -n temporal rollout restart deploy/temporal
kubectl -n temporal port-forward deploy/temporal 7236:7236 &
temporal operator namespace create --namespace agents --retention 72h --address 127.0.0.1:7236
```

The worker, after `nix run .#agents-apply` has written its ConfigMap and the
image is pushed:

```sh
kubectl apply -f manifests/agents/spiffe-helper-configmap.yaml
kubectl apply -f manifests/agents/deployment.yaml
kubectl apply -f manifests/agents/pod-monitor.yaml -f manifests/prometheus/rules/agents.yaml
```

The token service, with `manifests/cert-manager/cluster-policies.yaml` applied
and its image pushed. Sandboxes reach it only once their supervisor runs our
image with the root (pki/root.crt) ("Upgrading" in `manifests/openshell/README.md`
for pushing and pinning it). Its keys must be in OpenBao before the pod
starts (it fails to mount otherwise), and its OpenBao role must exist
(`homelab-secrets tofu apply`, which creates one per file in `secrets/openbao/`):

```sh
homelab-secrets push secrets/openbao/agents/agent-token.yaml
kubectl apply -f manifests/agents/agent-token-service-account.yaml
kubectl apply -f manifests/agents/agent-token-secret-provider-class.yaml
kubectl apply -f manifests/agents/agent-token-certificate.yaml
kubectl -n agents wait --for=condition=Ready certificate/agent-token-tls
kubectl apply -f manifests/agents/agent-token-configmap.yaml
kubectl apply -f manifests/agents/agent-token-deployment.yaml
kubectl apply -f manifests/agents/agent-token-service.yaml
kubectl apply -f manifests/agents/agent-token-service-lb.yaml
kubectl -n agents rollout status deploy/agent-token
```

The RGW role takes effect when a Ceph node (joor, zah or frul) is deployed. `postgres-1` is whichever
instance is primary (`kubectl -n postgres get cluster postgres`).

The Matrix bridge, with Synapse and MAS running (`manifests/matrix`) and the
agents-worker image that has `agents-matrix` pushed, and its OpenBao role
(`homelab-secrets tofu apply`):

```sh
kubectl apply -f manifests/temporal/authz-configmap.yaml
kubectl -n temporal rollout restart deploy/temporal
kubectl apply -f manifests/matrix/configmap.yaml
kubectl -n matrix rollout restart deploy/synapse
homelab-secrets push secrets/openbao/agents/agents-matrix.yaml
kubectl apply -f manifests/agents/matrix-service-account.yaml \
  -f manifests/agents/matrix-secret-provider-class.yaml \
  -f manifests/agents/matrix-spiffe-helper-configmap.yaml \
  -f manifests/agents/matrix-service.yaml -f manifests/agents/matrix-deployment.yaml
kubectl -n agents rollout status deploy/agents-matrix
```
