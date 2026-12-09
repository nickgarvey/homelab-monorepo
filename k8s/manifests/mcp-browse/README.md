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
   `browse-run`, at most 2 at once: the browser-sessions MCP allows 3
   sessions in all. Later tasks show as `queued`.
3. `BrowseRun` creates a sandbox of agent type `browser` (`agents/browser`)
   named `browse-<id>-<attempt>`, labelled `managed-by=browse-task`. Its pi
   has the browser-sessions MCP (provider `browser-mcp`) and litellm. The
   worker runs `pi -p --model litellm/<model>` once, under `timeout`, with
   the caller's instructions appended to the system prompt
   (`/sandbox/task-instructions.md`).
4. pi's stdout is the answer; text files it left in `/sandbox/outbox/` come
   back as artifacts. The session log, the answer and the outbox are stored
   in the `agent-sessions` bucket under `browser/<task id>/`.
5. The workflow deletes the sandbox however the task ends, cancellation
   included. `SandboxReaper` (hourly) deletes any `browse-task` sandbox whose
   workflow is no longer running.

The agent ends its browser session itself (`agents/browser/instructions.md`);
one it leaves open ends after the browser server's 30-minute idle timeout.

## Credentials

The browser sandboxes reuse pi's: agent-token grants `browser-litellm` (pi's
litellm key, so pi's models) and `browser-browser-mcp` (Authelia client
`pi-box-browser`), both for SPIFFE path `/agent/browser/`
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
