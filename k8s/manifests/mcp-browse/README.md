# Browse MCP

`https://mcp.home.garvey.sh/browse/mcp`: browse tasks. A client hands over a
browsing job in words; an agent on a model the client picks does it in a
disposable browser and answers. Epic nix-4mZOl.

## How a task runs

1. `start_browse_task(task, model?, instructions?, timeout_minutes?)` starts a
   `BrowseTask` workflow (`packages/agents/internal/browse`) in Temporal
   namespace `agents`, ID `browse/<task id>`, and waits up to 50 s.
   `wait_browse_task(task_id)` waits up to 50 s more each time, and
   `cancel_browse_task` cancels. Each result has a `next` field saying what
   to call next.
2. agents-worker (`manifests/agents`) runs `BrowseRun` on task queue
   `browse-run`, at most 8 at once: the browser-sessions MCP allows 10
   sessions in all, leaving 2 for other clients. Later tasks show as
   `queued`.
3. `BrowseRun` creates a sandbox of agent type `browser` (`agents/browser`)
   named `browse-<id>-<attempt>`, labelled `managed-by=browse-task`. Its pi
   has the browser-sessions MCP (provider `browser-mcp`) and litellm. The
   worker waits until `pi mcp list` reaches the MCP (a new sandbox's
   network can refuse the first connections for a second or two, and pi
   connects to its MCP servers only once, when it starts), then runs
   `pi -p --model litellm/<model>` once, under `timeout`, with the
   caller's instructions appended to the system prompt
   (`/sandbox/task-instructions.md`).
4. pi's stdout is the answer. Files it left in `/sandbox/outbox/` are
   streamed out (tar over exec) to `s3://agent-sessions/browser/<task id>/outbox/`,
   with no size limit but the sandbox's 2 GiB volume (OpenShell has no
   per-sandbox size). The session log and the answer are stored next to it.
   The browser sessions the agent started (from pi's log) keep their own
   downloads in `s3://browser-downloads/<session id>/`
   (`manifests/mcp-browser/README.md`, "Downloads"). The result lists the
   files and sessions and gives the `fetch` commands for both.
5. The workflow deletes the sandbox however the task ends, cancellation
   included. `SandboxReaper` (hourly) deletes any `browse-task` sandbox whose
   workflow is no longer running.

The agent ends its browser session itself (`agents/browser/instructions.md`).
When pi stops with a session still open (it timed out, failed, or forgot),
`BrowseRun` runs one more short pi turn in the same pi session that only
calls `end_session`, since the sandbox reaches the browser server through pi
alone. A session that survives even that ends after the browser server's
30-minute idle timeout. Left open, timed-out tasks would hold the server's
10 session slots and their Linodes for that half hour.

## Credentials

The browser sandboxes reuse pi-box's: agent-token grants `browser-litellm`
(pi-box's litellm key, so its models) and `browser-browser-mcp` (Authelia
client `pi-box-browser`), both for SPIFFE path `/agent/browser/`
(`manifests/agents/agent-token-configmap.yaml`). The models offered are the
`--model` flags in `deployment.yaml`; each must be in
`agents/browser/models.json` and allowed by that key.

This server logs in to Temporal as
`spiffe://home.garvey.sh/ns/mcp-browse/sa/browse-mcp` (write on `agents`,
`manifests/temporal/authz-configmap.yaml`). Clients sign in through Authelia
client `claude-browse` (`manifests/authelia/configmap.yaml`).

## Files

| File | What |
|---|---|
| `deployment.yaml` | The server (agents-worker image, `/bin/browse-mcp`) with spiffe-helper |
| `service.yaml` | ClusterIP :8000, reached only by the gateway |
| `network-policy.yaml` | Ingress from the gateway only; egress to Temporal and DNS |

## Deploy

```sh
nix run .#agents-apply                        # publishes the browser type, pushes its image
nix build .#agents-worker-image
skopeo copy docker-archive:result docker://oci.garvey.sh/agents-worker:<tag>   # tag in the deployments
kubectl apply -f manifests/agents/agent-token-configmap.yaml && kubectl -n agents rollout restart deploy/agent-token
kubectl apply -f manifests/agents/deployment.yaml
kubectl apply -f manifests/temporal/authz-configmap.yaml && kubectl -n temporal rollout restart deploy/temporal
kubectl apply -f manifests/mcp-browse/
kubectl apply -f manifests/cilium/pod-ingress-default-deny.yaml
kubectl apply -f manifests/mcp/caddy-configmap.yaml
kubectl apply -f manifests/authelia/configmap.yaml && kubectl -n authelia rollout restart deployment/authelia
```

Then add the connector on claude.ai with the URL
`https://mcp.home.garvey.sh/browse/mcp`.

## Fetching files

Files never pass through MCP. A finished task's `fetch` lists commands like

```sh
aws --profile rgw-browse --endpoint-url https://rgw.home.garvey.sh s3 sync s3://agent-sessions/browser/<task>/outbox/ ./browse-<task>/outbox/
aws --profile rgw-browse --endpoint-url https://rgw.home.garvey.sh s3 sync s3://browser-downloads/<session>/ ./browse-<task>/downloads-<session>/
```

run on the LAN (RGW is not reachable from outside). Browser downloads arrive
within a minute of their session ending; one still open when pi stops is
ended right after (see above), or when idle, up to 30 minutes later. `browser-downloads` expires objects after 30
days; the outbox stays with the task's archive.

The profile `rgw-browse` is a read-only RGW user, `browse-fetch`, in the `k8s`
account, made once by hand like `pages-upload` (`manifests/pages/README.md`):
`radosgw-admin` cannot set inline user policies, so the policy is put with a
temporary account-root user. On joor:

```sh
A=RGW77873637642885287
sudo radosgw-admin user create --uid=browse-fetch --display-name="browse tasks: fetch files (read-only)" --account-id=$A
sudo radosgw-admin user create --uid=tmp-root --display-name="temporary account root" --account-id=$A --account-root \
  | jq -r '.keys[0] | "export AWS_ACCESS_KEY_ID=\(.access_key) AWS_SECRET_ACCESS_KEY=\(.secret_key)"' > /tmp/tmp-root.env
cat > /tmp/browse-read.json <<'JSON'
{"Version": "2012-10-17", "Statement": [
  {"Effect": "Allow", "Action": ["s3:GetObject", "s3:ListBucket"],
   "Resource": ["arn:aws:s3:::browser-downloads", "arn:aws:s3:::browser-downloads/*"]},
  {"Effect": "Allow", "Action": "s3:GetObject", "Resource": "arn:aws:s3:::agent-sessions/browser/*"},
  {"Effect": "Allow", "Action": "s3:ListBucket", "Resource": "arn:aws:s3:::agent-sessions",
   "Condition": {"StringLike": {"s3:prefix": "browser/*"}}}
]}
JSON
(. /tmp/tmp-root.env; nix run nixpkgs#awscli2 -- --endpoint-url https://rgw.home.garvey.sh --region default \
  iam put-user-policy --user-name browse-fetch --policy-name browse-read --policy-document file:///tmp/browse-read.json)
sudo radosgw-admin user rm --uid=tmp-root; rm /tmp/tmp-root.env /tmp/browse-read.json
sudo radosgw-admin key create --uid=browse-fetch --key-type=s3 --gen-access-key --gen-secret | jq '.keys[0]'
```

Put that key in `~/.aws/credentials` on the workstation as `[rgw-browse]`
(`aws_access_key_id`, `aws_secret_access_key`), and in `~/.aws/config`:

```ini
[profile rgw-browse]
region = default
```
