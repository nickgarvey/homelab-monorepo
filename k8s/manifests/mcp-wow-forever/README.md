# mcp-wow-forever

The WoW Forever MCP server, at `https://mcp.home.garvey.sh/wow-forever/mcp`
behind the gateway in `manifests/mcp` (module `wow-forever`, Authelia client
`claude-wow-forever`). It holds no data: it calls the auction API
(`manifests/mcp-wow-ah`, `api-*.yaml`) and the game data API
(`manifests/wow-gamedata`) over cluster DNS. Design: ait epic nix-QXYA4
(task nix-QXYA4.8). Code: `packages/wow-ah/cmd/wow-forever-mcp` and
`internal/forevermcp`. Analysis notes: `docs/wow-forever-auction-house.md`.

| File | What it holds |
|---|---|
| `namespace.yaml` | Namespace `mcp-wow-forever` |
| `service-account.yaml` | ServiceAccount `mcp-wow-forever`, no token |
| `secret-provider-class.yaml` | The litellm key for search_corpus (alias `mcp-wow-forever`), from OpenBao (`secrets/openbao/mcp-wow-forever/mcp-wow-forever.yaml`) |
| `corpus-pg-client-certificate.yaml` | The client certificate for corpus-pg, read-only role `wow_corpus_read` |
| `deployment.yaml` | The server, one replica, no state |
| `service.yaml` | ClusterIP :8000, reached only by the gateway |
| `network-policy.yaml` | Ingress from the MCP gateway (and probes) only; egress to the two APIs on 8080, corpus-pg on 5432, litellm on 4000 and DNS |

The namespace is excluded from the cluster-wide default deny
(`manifests/cilium/pod-ingress-default-deny.yaml`), so its own policy is the
pod's default deny. The APIs' policies admit this namespace.

## Tools

Read-only and data only.

| Tool | Source | What it gives |
|---|---|---|
| `status`, `search_items`, `item`, `snapshots`, `listings`, `item_listings` | auction API | The auction data (`packages/wow-ah/internal/mcpserver`): the collector's status, item details, snapshots and listings; each returns the same JSON as its auction API endpoint |
| `game_item` | game data API `/items/{id}` | An item from forever-db: sources, uses, what a recipe item teaches |
| `npc` | `/npcs/{id}` | Level, zones, spawns, what it sells and drops, its quests |
| `quest` | `/quests/{id}` | Givers, enders, objectives, rewards |
| `zone` | `/zones/{id}` | Parent, sub-zones, notable NPCs, quests |
| `game_search` | `/search` | Items, NPCs, quests and zones by name |
| `crafting_cost` | `/recipes/{id}` or `/items/{id}`, then listings per reagent | A recipe's reagents priced at the house's lowest unit buyout, vendor prices, the total, the crafted item's price after the AH cut (5% faction, 15% Blackwater) and the margin |
| `item_demand` | `/items/{id}`, then per house listings, snapshots and item_listings | Uses and sources, and per house the listings now and, over a window, units listed and units that disappeared (an upper bound on sales) |
| `search_corpus` | corpus-pg (`manifests/wow-corpus`, "corpus-pg") and litellm | Passages of the WoW Forever forum and Warcraft Tavern found by meaning: the question embedded (Qwen3-Embedding-4B, with the instruction prefix the corpus was searched with in the bake-off, ait nix-vuUmz.13), the 50 nearest from the HNSW index (`ef_search` 100), reranked by a Qwen3-Reranker-0.6B fine-tuned on the corpus (ait nix-vuUmz.18); about 2 s, most of it the reranker on wabbajack |
| `hotfixes` | corpus-pg, table `hotfixes` | The changes Blizzard's forum posts announce, one row per thing changed, newest first: date live, heading, the post's line, old and new values, URL; every query word must appear in the entity, heading or line. Extracted by the wow-corpus hotfix stage (ait nix-vuUmz.12) |

`item_demand` reads at most 30,000 `item_listings` rows per house (three pages
of the API's 10,000 cap); past that its window ends early and says so.

Environment: `AUCTION_API` (default `http://wow-ah-api.mcp-wow-ah.svc:8080`),
`GAMEDATA_API` (default `http://wow-gamedata.wow-gamedata.svc:8080`),
`API_TIMEOUT` (default `2m`), `LISTEN` (default `[::]:8000`), `MCP_PATH`
(default `/mcp`), `MCP_ALLOWED_HOSTS`.

## Deploy (from `k8s/`)

`crafting_cost` with a `recipe_id` needs the game data API's `/recipes/{id}`,
so deploy `manifests/wow-gamedata` at its current tag first.

```sh
nix build .#wow-forever-mcp-image
skopeo copy docker-archive:result docker://oci.garvey.sh/wow-forever-mcp:<tag>   # tag in deployment.yaml
kubectl apply -f manifests/mcp-wow-forever/
kubectl apply -f manifests/cilium/pod-ingress-default-deny.yaml
kubectl apply -f manifests/mcp/caddy-configmap.yaml       # the gateway reloads within a minute
kubectl apply -f manifests/authelia/configmap.yaml
kubectl -n authelia rollout restart deploy/authelia       # it reads its config only at start
bash manifests/mcp/smoke-test.sh
```

The image tag is `nix eval --raw .#wow-forever-mcp-image.imageTag`. Then add
the "WoW Forever" connector on claude.ai with the URL above; sign-in goes
through Authelia.

## Local runs

`kubectl port-forward` reaches the APIs without going through their network
policies (kubelet traffic is allowed on 8080):

```sh
kubectl -n mcp-wow-ah port-forward deploy/wow-ah-api 18080:8080 &
kubectl -n wow-gamedata port-forward deploy/wow-gamedata 18081:8080 &
AUCTION_API=http://localhost:18080 GAMEDATA_API=http://localhost:18081 LISTEN=127.0.0.1:18000 \
  nix run .#wow-forever-mcp
curl -s localhost:18000/mcp -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"crafting_cost","arguments":{"item_id":250068,"house":116}}}' |
  jq '.result.structuredContent'
```
