# mcp-browser

The browser-sessions MCP server (`packages/browser-sessions`) at
`https://mcp.home.garvey.sh/browser/mcp`, behind the gateway in `manifests/mcp`
(Authelia clients `claude-browser` for claude.ai, `pi-browser` for pi on the
workstations, `modules/llms/pi.nix`, and `pi-box-browser` for pi-box sandboxes
with `--browser`, through agent-token: `agents/README.md`, "pi-box"). It gives
agents browsers whose traffic leaves the internet from a Linode in a region
they pick. How agents use it:
`.agents/skills/browser-session/SKILL.md`. Design: ait epic
nix-8nhR0.

A session is two disposable machines, both named `bs-<id>`:

- A Linode Nanode built from the `linode-exit` image (`hosts/linode-exit`).
  It reads WireGuard keys from its metadata user-data and NATs its one peer
  to the internet. It has no SSH.
- An ephemeral Incus VM on lydia built from the `browser-session` image
  (`hosts/vms/browser-session`). It runs XFCE, Chromium and the Playwright and
  computer-use MCP servers, like the `browser` VM. Its only way out is the
  WireGuard tunnel to the Linode: the `bsbr0` bridge's ACL drops everything
  else (`modules/virtualisation/incus-browser-sessions.nix`).

The server forwards the browser tools to a session's VM over Incus exec. Each
forwarded tool takes a `session` argument. Sessions end on `end_session`, or
after 30 minutes without a tool call. After a restart, the server adopts the
`bs-*` pairs it finds and deletes halves left without their other half.

## Capacity

At most 10 sessions exist at once (`MAX_SESSIONS`, which must not exceed
lydia's `homelab.incus.browserSessions.maxSessions`, the project's
`limits.instances`). Each VM has 2 vCPUs, 4 GiB and a 20 GiB disk.

Before a session starts, the server checks that lydia can hold it, and
refuses with the figures if not, before any Linode or VM exists. It reads
the host's available memory and the `default` pool's free space from Incus
(`/1.0/resources`, which the project-restricted certificate may read). A
VM's memory is allocated as its guest touches it, so each existing session
also counts what it may still take: its 4 GiB less what its VM uses now. A
session starts only if, after all that and its own 4 GiB and 20 GiB, at
least `MEM_RESERVE_GIB` (16) of memory and `DISK_RESERVE_GIB` (50) of disk
stay free. If Incus cannot be read, nothing starts. One capacity check runs
at a time, so two starts cannot both take the last room.

## Downloads

What a session's browser downloads is kept: Chromium and the Playwright MCP
(`--output-dir`) both save to `/home/claude/Downloads` in the VM. When a
session ends (`end_session`, idle, or a lost half), in the background:

1. the server waits up to 10 minutes for downloads under way to finish
   (no `*.crdownload`, and the folder has stopped growing);
2. deletes the Linode;
3. streams a tar of the folder out over Incus exec and uploads each file to
   `s3://browser-downloads/<session id>/` on `https://rgw.home.garvey.sh`;
4. deletes the VM, also when the upload failed (logged).

An orphan VM (a restart mid-export, a lost Linode) is exported the same way.
The bucket's objects expire after 30 days (set by the server at start). The
server reaches RGW as role `browser-sessions`
(`modules/services/rgw-roles.nix`) with its JWT-SVID (spiffe-helper,
`spiffe-helper-configmap.yaml`). VMs have a 20 GiB root. To fetch: see
`manifests/mcp-browse/README.md`, "Fetching files".

To watch a session or take it over, open its VM in the Incus web UI
(`https://incus.home.garvey.sh:8443`, project `browser-sessions`).

| File | What it holds |
|---|---|
| `deployment.yaml` | The server; config by env |
| `service.yaml` | ClusterIP :8000, reached only by the gateway |
| `secret-provider-class.yaml` | ServiceAccount `browser-sessions` and its OpenBao mount of the Linode token and the Incus client key |
| `network-policy.yaml` | Ingress from the gateway only; egress to `api.linode.com`, Incus on lydia (:8443), RGW and DNS |
| `spiffe-helper-configmap.yaml` | The JWT-SVID for RGW (STS) |

## Secrets

`secrets/openbao/mcp-browser/browser-sessions.yaml` holds:

- `incus.key`, the key of `hosts/vms/browser-session/incus-client.crt`, which
  lydia trusts for the `browser-sessions` project only;
- `linode.token`, a Linode personal access token with Linodes and Images
  read/write. It is used only by this service.

The first time, run `homelab-secrets tofu apply` so that OpenBao gets the
`mcp-browser.browser-sessions` role. Then push both secrets with
`homelab-secrets push`.

## Linode image

```sh
packages/browser-sessions/upload-exit-image.sh
```

The script uploads the current `linode-exit` build. Run it again whenever
`hosts/linode-exit` changes. The server always uses the newest available
`linode-exit-*` image, so delete old ones by hand.

## Deploy

1. Deploy lydia, which sets up the project, the bridge, the image and the
   certificate.
2. Build and push the image, then apply the manifests:

   ```sh
   nix build .#browser-sessions-image
   skopeo copy docker-archive:result docker://oci.garvey.sh/browser-sessions:<tag>   # tag in deployment.yaml
   kubectl apply -f manifests/mcp-browser/
   kubectl apply -f manifests/cilium/pod-ingress-default-deny.yaml
   kubectl apply -f manifests/mcp/caddy-configmap.yaml
   kubectl apply -f manifests/authelia/configmap.yaml && kubectl -n authelia rollout restart deployment/authelia
   ```

3. Add the connector on claude.ai with the URL
   `https://mcp.home.garvey.sh/browser/mcp`.

## Cost

Each session is one Nanode, about $0.0075 an hour, billed while it exists.
There is also image storage. Make sure nothing is left behind:

```sh
nix run nixpkgs#linode-cli -- linodes list --tags browser-sessions
incus list --project browser-sessions
```
