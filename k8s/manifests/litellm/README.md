# litellm

An OpenAI-compatible proxy in front of the models the cluster uses
(`configmap.yaml`):

| Model | Behind it |
|---|---|
| `qwen4-35b-a3b-wabbajack` | Qwen4-35B-A3B on llama.cpp (Vulkan, iGPU) on wabbajack (`hosts/wabbajack/configuration.nix`), no key; down when the server is stopped |
| `qwen3-embedding-4b` | Embeddings (`/v1/embeddings`) for the WoW corpus search: Qwen3-Embedding-4B on llama.cpp on wabbajack (`hosts/wabbajack/corpus-search.nix`), no key |
| `qwen3-reranker-0.6b-wow` | Reranking (`/rerank`) for the WoW corpus search: Qwen3-Reranker-0.6B fine-tuned on the corpus (Q8_0, ait nix-vuUmz.18) on llama.cpp on wabbajack, through litellm's `hosted_vllm` rerank route; about 1.7 s for 50 passages |
| `ergo` | Amazon Ergo 1.0 on Bedrock (`global.amazon.ergo-1.0`, text only), with the key in `AWS_BEARER_TOKEN_BEDROCK` ("Bedrock" below); prices set in `configmap.yaml` |
| `deepseek-v4p1-flash-1214` | DeepSeek V4.1 Flash 1214 on Fireworks (text and images), with the key in `FIREWORKS_API_KEY` ("Fireworks" below); prices set in `configmap.yaml` |
| `browser-driver` | An alias (`router_settings.model_group_alias`) for `deepseek-v4p1-flash-1214`; the browser agent's default, and one of the models a pi-box can be given |
| `factory-foreman`, `factory-implementer`, `factory-cold-reader`, `factory-judge` | The software factory's roles (ait nix-eWI6l, D8): each DeepSeek V4.1 Flash 1214 on Fireworks, like `deepseek-v4p1-flash-1214`, under its own name so a role can move alone; prices set for their keys' budgets |
| `habit-helper` | GPT-6.1 Sol through the Responses API (`openai/responses/gpt-6.1-sol`), with the key in `OPENAI_API_KEY` |
| `habit-admin` | DeepSeek V4 Flash (`deepseek/deepseek-v4-flash`), with the key in `DEEPSEEK_API_KEY` |
| `flake-fixer` | Claude Sonnet 5.5 (`anthropic/claude-sonnet-5-5`), with the key in `ANTHROPIC_API_KEY`; prices set in `configmap.yaml` for its budget |
| `wow-corpus-hotfix` | Claude Sonnet 5.5 (`anthropic/claude-sonnet-5-5`), for the wow-corpus hotfix stage (ait nix-vuUmz.12); prices set in `configmap.yaml` for the wow-corpus key's budget |
| `qwen4-35b-a3b` | Qwen4-35B-A3B on the ninfer container on talos (RTX 5090), with its key in `NINFER_API_KEY` ("ninfer" below); down when talos is off or the container is stopped |

Secrets come from OpenBao, mounted by `secret-provider-class.yaml`
(docs/openbao.md, "Pod secrets"), one file per ServiceAccount:

| File | ServiceAccount | What |
|---|---|---|
| `secrets/openbao/litellm/litellm.yaml` | `litellm` (deployment.yaml) | master key, database URL, provider keys |
| `secrets/openbao/litellm/litellm-register-keys.yaml` | `litellm-register-keys` (register-keys-job.yaml) | master key, the virtual keys it registers |

In-cluster clients use `http://litellm.litellm.svc.cluster.local:4000`. The
LoadBalancer (`service.yaml`, `2001:470:482f:2::4000`, open to all by
`network-policy.yaml`) is for callers outside the cluster. Both are plain
HTTP.

## Keys

Every call needs a key in `Authorization: Bearer`; without one litellm
answers 401. There are three kinds:

- **The master key**: admin, for managing keys. Held by litellm and the user
  only. It is in two places that must match: `LITELLM_MASTER_KEY` in
  `secrets/openbao/litellm/litellm.yaml` (litellm) and `master-key` in
  `secrets/openbao/litellm/litellm-register-keys.yaml` (register-keys-job.yaml).
- **Virtual keys for SPIFFE identities**, one per agent type, each limited to
  its models. Sandboxes never see them: agent-token hands them to sandbox
  supervisors that prove their identity with a JWT-SVID, and the supervisor
  injects the key ("The token service" in `manifests/agents/README.md`).

  | Alias | Models | agent-token grants |
  |---|---|---|
  | `pi` | `browser-driver`, `qwen4-35b-a3b-wabbajack`, `qwen4-35b-a3b` | `/agent/pi/` (pi-box), `/agent/browser/` |
  | `habit-helper` | `habit-helper` | `/agent/habit-helper/` |
  | `habit-admin` | `habit-admin` | `/agent/habit-admin/` |
  | `factory-foreman`, `factory-cold-reader`, `factory-judge` | the model of the same name | `/agent/factory-<role>/` (the factory's light workers) |

  The values are in two places that must match: `virtual-keys` and
  `habit-admin` in `secrets/openbao/litellm/litellm-register-keys.yaml`
  (register-keys-job.yaml), and `litellm` and `litellm-habit-admin` in
  `secrets/openbao/agents/agent-token.yaml` (agent-token). The factory keys
  are `factory` (keys `factory-<role>`) in the first and `litellm-factory`
  (keys `litellm-factory-<role>`) in the second.
  `register-keys-job.yaml` registers them with litellm, with their alias and
  models, and is safe to re-run.
- **The flake-bot's key**, alias `flake-fixer`, model `flake-fixer`, for the
  fixer the flake-bot worker on wabbajack runs (ait nix-b77Zn). It reaches
  litellm through the LoadBalancer. The value is in two places that must
  match: `flake-fixer` in `secrets/openbao/litellm/litellm-register-keys.yaml`
  (register-keys-job.yaml, which also sets its budget) and
  `litellm_flake_fixer_key` in `secrets/flake-bot.yaml` (wabbajack).
- **The corpus worker's key**, alias `wow-corpus`, models `qwen3-embedding-4b` and
  `wow-corpus-hotfix`, for the wow-corpus search and hotfix stages (ait
  nix-vuUmz.16, nix-vuUmz.12). The value is in two places that
  must match: `wow-corpus` in `secrets/openbao/litellm/litellm-register-keys.yaml`
  and `LITELLM_KEY` in `secrets/openbao/wow-corpus/wow-corpus.yaml`.
- **The WoW Forever MCP's key**, alias `mcp-wow-forever`, models
  `qwen3-embedding-4b` and `qwen3-reranker-0.6b-wow`, for search_corpus (ait
  nix-vuUmz.17): `mcp-wow-forever` in `secrets/openbao/litellm/litellm-register-keys.yaml`
  and `LITELLM_KEY` in `secrets/openbao/mcp-wow-forever/mcp-wow-forever.yaml`.
- **The factory implementer's key**, alias and model `factory-implementer`
  (ait nix-eWI6l), for the factory's heavy runner (nix-eWI6l.3.4):
  `factory-implementer` under `factory` in `secrets/openbao/litellm/litellm-register-keys.yaml`.
- **Named static keys** for callers outside the cluster (a workstation, a
  script): one per holder, so each can be revoked alone. None exist yet.

Virtual keys are stored in the `litellm` database on the shared postgres
(`manifests/postgres/`), as hashes. litellm logs in as role `litellm` with a
password (inside `DATABASE_URL` in `secrets/openbao/litellm/litellm.yaml`, the same as
`postgres-litellm` in `secrets/k8s/postgres/postgres-litellm.yaml`) over TLS,
checking the server's certificate against the cluster CA (`postgres-ca.yaml`).
Not a client certificate, as other roles use: litellm's Prisma engine reads
a client certificate (PKCS#12 only) once and keeps it, so a short-lived one
would stop working when it expired.

Only `flake-fixer` ($20 per 30 days), `wow-corpus` ($5 per 30 days) and the
factory keys (`factory-foreman` $20, `factory-implementer` $50,
`factory-cold-reader` and `factory-judge` $10, per 30 days) have a
budget, set by `register-keys-job.yaml`; litellm refuses their calls once it is
spent. The other keys have no budget
or limits: what they may call is their whole restriction.

### Minting a named static key

With the master key (from the sops file) and the models the holder
needs:

```sh
MASTER=$(sops -d --extract '["secrets"]["litellm"]["LITELLM_MASTER_KEY"]' secrets/openbao/litellm/litellm.yaml)
curl -sS http://litellm.litellm.k8s.home.garvey.sh:4000/key/generate \
  -H "Authorization: Bearer $MASTER" -H 'Content-Type: application/json' \
  -d '{"key_alias": "<holder>", "models": ["qwen4-35b-a3b-wabbajack"]}'
```

The answer's `key` is shown only this once; give it to the holder. Revoke it
with `/key/delete`, `{"key_aliases": ["<holder>"]}`. Aliases are unique, and
`pi` and `habit-helper` are taken. `/key/list` shows all keys.

### Rotating a virtual key

Put the new value in both places (`sops secrets/openbao/litellm/litellm-register-keys.yaml`,
`sops secrets/openbao/agents/agent-token.yaml`), push both
(`homelab-secrets push secrets/openbao/litellm/litellm-register-keys.yaml secrets/openbao/agents/agent-token.yaml`)
and `kubectl -n agents rollout restart deploy/agent-token`, delete the old key
(`/key/delete` with `{"key_aliases": ["<alias>"]}`) and re-run the Job, which
then registers the new value under the alias. Supervisors pick up the new key
when their cached one expires (agent-token's `expiresIn`, 1h).

## DeepSeek

`DEEPSEEK_API_KEY` (`secrets.deepseek` in `secrets/openbao/litellm/litellm.yaml`) is the key
for the `habit-admin` model. It is the one pi uses on the
workstations, `deepseek-api-key` in `secrets/llm-api-keys.yaml`, copied
across. From the repo root:

```sh
sops set k8s/secrets/openbao/litellm/litellm.yaml \
  '["secrets"]["deepseek"]["DEEPSEEK_API_KEY"]' \
  "$(sops -d --extract '["deepseek-api-key"]' secrets/llm-api-keys.yaml | jq -R .)"
(cd k8s && homelab-secrets push secrets/openbao/litellm/litellm.yaml)
kubectl -n litellm rollout restart deploy/litellm
```

## OpenAI

`OPENAI_API_KEY` (`secrets.openai` in `secrets/openbao/litellm/litellm.yaml`) is litellm's own
key: an OpenAI service account key, restricted to model capabilities, in a
project of its own. It is not the workstations' `openai-api-key`. To replace
it, write the new key to a file and, from the repo root:

```sh
printf '"%s"' "$(tr -d '\n' < key-file)" | sops set --value-stdin \
  k8s/secrets/openbao/litellm/litellm.yaml \
  '["secrets"]["openai"]["OPENAI_API_KEY"]'
(cd k8s && homelab-secrets push secrets/openbao/litellm/litellm.yaml)
kubectl -n litellm rollout restart deploy/litellm
```

## Anthropic

`ANTHROPIC_API_KEY` (`secrets.anthropic` in `secrets/openbao/litellm/litellm.yaml`) is the
key for the `flake-fixer` model. The SecretProviderClass mounts it, so litellm does not
start without it. To set or replace it, write the key to a file and, from the repo root:

```sh
printf '"%s"' "$(tr -d '\n' < key-file)" | sops set --value-stdin \
  k8s/secrets/openbao/litellm/litellm.yaml \
  '["secrets"]["anthropic"]["ANTHROPIC_API_KEY"]'
(cd k8s && homelab-secrets push secrets/openbao/litellm/litellm.yaml)
kubectl -n litellm rollout restart deploy/litellm
```

## Bedrock

`AWS_BEARER_TOKEN_BEDROCK` (`secrets.bedrock` in `secrets/openbao/litellm/litellm.yaml`)
is a Bedrock API key (it starts `ABSK`) for the `ergo` model. Its IAM user needs
`bedrock:CallWithBearerToken` as well as `bedrock:InvokeModel*`. The
SecretProviderClass mounts it, so litellm does not start without it. To set or
replace it, write the key to a file and, from the repo root:

```sh
printf '"%s"' "$(tr -d '\n' < key-file)" | sops set --value-stdin \
  k8s/secrets/openbao/litellm/litellm.yaml \
  '["secrets"]["bedrock"]["AWS_BEARER_TOKEN_BEDROCK"]'
(cd k8s && homelab-secrets push secrets/openbao/litellm/litellm.yaml)
kubectl -n litellm rollout restart deploy/litellm
```

## Fireworks

`FIREWORKS_API_KEY` (`secrets.fireworks` in `secrets/openbao/litellm/litellm.yaml`)
is the key for the `deepseek-v4p1-flash-1214` model. It is the one pi uses on
the workstations, `fireworks-api-key` in `secrets/llm-api-keys.yaml`, copied
across. The SecretProviderClass mounts it, so litellm does not start without
it. From the repo root:

```sh
sops -d --extract '["fireworks-api-key"]' secrets/llm-api-keys.yaml | jq -R . \
  | sops set --value-stdin k8s/secrets/openbao/litellm/litellm.yaml \
    '["secrets"]["fireworks"]["FIREWORKS_API_KEY"]'
(cd k8s && homelab-secrets push secrets/openbao/litellm/litellm.yaml)
kubectl -n litellm rollout restart deploy/litellm
```

## ninfer

`qwen4-35b-a3b` is the ninfer container on talos (`packages/ninfer/outputs.nix`),
reached at `talos.home.garvey.sh:8080` (opened in talos's firewall). ninfer
answers only calls with its key, `server.api_key` in `/srv/models/ninfer.toml` on
talos. The same key is `NINFER_API_KEY` (`secrets.ninfer` in
`secrets/openbao/litellm/litellm.yaml`) and `ninfer-api-key` in
`secrets/llm-api-keys.yaml` (local pi on talos). To replace it, generate one and
put it in all three, from the repo root:

```sh
key=$(openssl rand -hex 32)
printf '"%s"' "$key" | sops set --value-stdin \
  k8s/secrets/openbao/litellm/litellm.yaml '["secrets"]["ninfer"]["NINFER_API_KEY"]'
printf '"%s"' "$key" | sops set --value-stdin secrets/llm-api-keys.yaml '["ninfer-api-key"]'
ssh talos "sed -i 's/^api_key = .*/api_key = \"$key\"/' /srv/models/ninfer.toml && docker restart ninfer"
(cd k8s && homelab-secrets push secrets/openbao/litellm/litellm.yaml)
kubectl -n litellm rollout restart deploy/litellm
```

and deploy talos for local pi.

## Apply (from `k8s/`)

The database first, with `secrets/k8s/postgres/postgres-litellm.yaml`, the
`litellm` role and pg_hba lines in `cluster.yaml`, and the `litellm`
`Database` in `databases.yaml`, then its grants ("Adding an app" in
`manifests/postgres/README.md`):

```sh
homelab-secrets push secrets/k8s/postgres/postgres-litellm.yaml
kubectl apply -f manifests/postgres/cluster.yaml -f manifests/postgres/databases.yaml
kubectl -n postgres exec postgres-1 -c postgres -- psql -U postgres -c \
  'REVOKE CONNECT ON DATABASE litellm FROM PUBLIC; GRANT CONNECT ON DATABASE litellm TO litellm;'
```

Then litellm and its keys. litellm's own secrets must be in OpenBao before it
starts, and the Job's before it runs (the pods fail to mount otherwise), and
their roles must exist (`homelab-secrets tofu apply`). The Job waits for
litellm to be ready:

```sh
homelab-secrets push secrets/openbao/litellm/litellm.yaml secrets/openbao/litellm/litellm-register-keys.yaml
kubectl apply -f manifests/litellm/namespace.yaml
kubectl apply -f manifests/litellm/secret-provider-class.yaml
kubectl apply -f manifests/litellm/postgres-ca.yaml -f manifests/litellm/configmap.yaml
kubectl apply -f manifests/litellm/deployment.yaml -f manifests/litellm/register-keys-job.yaml
kubectl apply -f manifests/litellm/service.yaml -f manifests/litellm/network-policy.yaml
kubectl -n litellm wait --for=condition=Complete job/litellm-register-keys --timeout=10m
kubectl -n litellm logs job/litellm-register-keys
```

litellm creates its tables at start. The image is the floating
`main-stable` tag, pulled once per node (`IfNotPresent`).
