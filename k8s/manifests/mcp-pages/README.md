# mcp-pages

The pages MCP server (`packages/pages-mcp`) at
`https://mcp.home.garvey.sh/pages/mcp`, behind the MCP gateway
(`manifests/mcp`). Its tools work on the RGW bucket `pages` that
`https://pages.home.garvey.sh` serves (`manifests/pages`):

- `list_pages(folder, limit)`: files under a folder, newest first.
- `read_page(path)`: one file's text (truncated at 1 MB).
- `create_page(path, content)`: a new text file (`.html`, `.css`, `.js`,
  `.svg`, `.json`, `.md`, …, up to 5 MB), only at `<origin>/<topic>/<page>`
  or `<origin>/<topic>/<subfolder>/...`: nothing at the top level or directly
  under `<origin>`, and no `index.html` directly under `<origin>/<topic>/`.
  `<origin>` is the app creating the page (`claude-web`, `claude-code`,
  `claude-duet`, `codex-desktop`, ...).

Nothing it creates can be changed or deleted through it. Its RGW role
`pages-mcp` (`modules/services/rgw-roles.nix`, access `create`) has no delete
permission, and the server refuses a path that already exists. Deleting or
replacing a page is done by hand with the `pages` upload profile
(`manifests/pages/README.md`).

S3 credentials come from the pod's JWT-SVID, as in `manifests/pages`; no key
is stored.

## Connect

In claude.ai, add a custom connector with the URL
`https://mcp.home.garvey.sh/pages/mcp`, then sign in with Authelia (Authelia
client `claude-pages`).

## Apply (from `k8s/`)

Deploy a Ceph node (joor, zah or frul) first, for the role; then:

```sh
kubectl apply -f manifests/mcp-pages/namespace.yaml
kubectl apply -f manifests/mcp-pages/
kubectl apply -f manifests/cilium/pod-ingress-default-deny.yaml
kubectl apply -f manifests/authelia/configmap.yaml   # then restart Authelia
kubectl apply -f manifests/mcp/caddy-configmap.yaml  # the reload container picks it up
```
