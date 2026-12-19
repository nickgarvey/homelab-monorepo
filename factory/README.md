# factory

The software factory's definition for this repository, in
[Open Factory Spec](https://github.com/warpdotdev/open-factory-spec) v0.2.0
format. The factory machinery reads it at the commit a run starts from; a
change here affects only runs started after it lands.

| Path | What it is |
|---|---|
| `factory.yaml` | The repository, worker defaults, and the blueprint: the stages a run goes through, the edges between them (with `when` conditions) and the human gates. |
| `stages/*.md` | Stage prompts the blueprint refers to by file. |
| `workers/<name>/worker.md` | Workers: role, litellm alias (`factory-<role>`), runner, and instructions. Workers with `x-homelab.machinery` are actions the machinery runs itself, with no agent (verify, land, build-main). |
| `runners/<name>.yaml` | `light`: an OpenShell sandbox on k3s, image built from the flake package in `x-homelab.image.package`. `heavy`: a MicroVM on the hosts in `x-homelab.hosts`; its `dockerImage` is a placeholder. |
| `automations/<name>/automation.md` | What starts runs: Forgejo issues (priority 1) and scheduled housekeeping (priority 5, disabled until the factory runs them). |
| `outputs.nix` | The `factory-definition` flake check. |

Files follow the published schemas unchanged; homelab settings are under
`x-homelab:` keys, whose accepted values are in
`packages/factory/definition/schemas/homelab-extensions.schema.json`. Anything
left out takes the machinery's default (`DefaultDefaults` in
`packages/factory/definition/options.go`).

`nix flake check` (check `factory-definition`) validates the tree; so does
`nix run .#factory -- validate factory`. The machinery rejects OFS features it
does not implement instead of ignoring them: imports and `extends`, hooks,
benchmarks, scorers, skills, webhooks, secrets, MCP servers, network policies,
non-Linux or non-x86_64 runners, harnesses other than pi, and triggers other
than schedules and Forgejo issue events. `nix run .#factory -- resolve
factory` prints the definition as the machinery sees it.
