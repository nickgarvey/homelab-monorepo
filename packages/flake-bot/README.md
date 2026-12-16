# flake-bot

Keeps `dev` current with `nix flake update` and publishes each `dev` commit's host
systems for hosts to switch to without building (ait nix-b77Zn). It runs on wabbajack as
`flake-bot.service` (modules/services/flake-bot.nix), a Temporal worker on task queue
`flake-bot` in namespace `flake-bot`, reached through
`frontend.temporal.k8s.home.garvey.sh:7233` (k8s/manifests/temporal/README.md, "Workers").

## Workflows

| Workflow | Schedule | What it does |
|---|---|---|
| `FlakeLockUpdate` | `flake-lock-update`, daily 10:00 UTC | Rebuilds `flake-update` (a local branch) as `origin/dev` + one fresh `nix flake update` commit + the patches it carried, builds every target and pushes what built to celler. If every target built: a lock update alone fast-forwards `dev` on GitHub; with anything else on top, it opens or updates a pull request (see "Pull requests"). A failed run pushes nothing to GitHub |
| `DevBuild` | `dev-build`, every 15 minutes | Builds `origin/dev`'s head if `manifest.json` does not cover it yet, pushes what built to celler and merges it into `manifest.json` |
| `WowAddonUpdate` | `wow-addon-update`, daily 09:00 UTC | Runs every updater app (see "Updaters") on `origin/dev`, one commit each for what they changed, builds every target (anything the commits did not change is already built) and pushes what built to celler, and fast-forwards `dev`. A build failure pushes nothing. An updater that says something is stuck (exit 1) still lands its changes; the run then fails with `UpdaterStuck` |

Targets are every `nixosConfiguration` (its toplevel) and every `checks.x86_64-linux`
entry. Each is evaluated on its own; all that evaluate are built in one
`nix build --keep-going`. Every workflow fails, with the failed targets in the error,
when any target fails; `DevBuild` still publishes the hosts that built.

The worker runs one activity at a time, so builds never compete and the jobs'
git steps never share the clone. Its state is in `/var/lib/flake-bot`: `repo` (the
clone), `work/update`, `work/dev` and `work/updaters` (a worktree each), `logs` (one build log per commit, one log per updater run).

## Carried patches

`flake-update` is a branch of the bot's clone on wabbajack (`/var/lib/flake-bot/repo`).
Whenever the bot moves it, it records the `dev` commit it was built on in
`refs/flake-bot/update-base`. A commit between that base and the branch, other than
the bot's own lock update (trailer `Flake-Bot: lock-update`), is a patch: a fix the
update needs. Counting from the recorded base, not from today's `dev`, keeps a `dev`
whose history was rewritten from bringing its old commits along. Each run
cherry-picks the patches onto the new lock update with `--empty=drop`, so one `dev`
already has drops out, and moves the branch only once they are applied. A patch that
no longer applies stops the run before the build and leaves the branch as it was;
the run fails with type `PatchConflict`.

Every commit on `flake-update` comes from the bot's own commit, cherry-pick or
`git am`, so the bot is its committer. A run that finds a patch with another
committer fails with type `ForeignCommits` (alert `FlakeBotRunErrored`) before
touching anything: it would otherwise go into the pull request. Close the pull
request without merging, or with none open delete `flake-update` in the clone, and
the next run starts over from `dev`.

Fixing a broken update by hand: put the fix on `dev`. The next run builds the new
lock on top of it (and drops any carried patch the fix makes empty).

## The fixer

When the update does not build, or a carried patch no longer applies, `FlakeLockUpdate`
has the fixer try, up to three times, each attempt followed by a full build:

1. The worker checks out the current head in `work/fix` and writes the job to
   `/var/lib/flake-bot/fixer/in`: `task.md` (the failed targets with their errors,
   the end of the build log, or the patches that no longer apply, with their diffs)
   and `start.bundle` (a git bundle of the head). It starts `flake-bot-fixer.service`,
   which a polkit rule lets it start.
2. That unit (`flake-fixer host`, as root) adds the host's store database and a copy
   of the worker's fetcher caches to `in/`, makes a fresh `out/` and a fresh overlay
   disk, and boots the `flake-fixer` MicroVM (modules/microvm/flake-fixer.nix). It
   returns when the VM powers off, and stops it after 10 hours (as long as a full
   build may take, since pi may rebuild that much to check its fix).
3. In the VM (`flake-fixer guest-run`), pi with the `flake-fixer` model (Claude
   Sonnet 5.5 through litellm, $20 per 30 days) works on a clone of the bundle as an
   unprivileged user: it reads the repo's AGENTS.md, investigates and checks with the
   VM's own nix, and commits its fix in the repo's commit shape. The VM hands back
   `format-patch` files of those commits and pi's output in `out/`.
   - The VM shares the host's `/nix/store` read-only (its writes go to the overlay)
     and `in/` read-only; it holds only the litellm key.
   - Its network reaches only litellm (a forward on the host) and the binary caches
     (a filtering proxy on the host); the host's firewall drops all else from its tap
     and forwards nothing, so its builds cannot fetch from anywhere else either.
4. The worker reads `out/` as plain files only (one symlink or oversize file rejects
   the whole patch set), applies the patches with `git am` in its own worktree (every
   git command of the worker runs with hooks off) and builds everything. If that
   builds, the commits move `flake-update` and go up as a pull request (below). If
   not, the next attempt starts from them with the new failure.

An attempt with no commit and no escalation (the fixer found nothing it trusts) ends the
run. A run whose attempts all fail fails with `FixFailed`; one litellm refused for the
budget, with `FixerBudget`; one whose model call failed to authenticate (a revoked or
wrong key, litellm's or the provider's), with `FixerUnavailable`. Each attempt's
commits and the end of the fixer's output are in the run's result. The worker runs
without a fixer when `--fixer-unit` is empty; the run then fails with `BuildFailed` or
`PatchConflict`.

### What the fixer may fix

It adapts the repo to the update; it does not work around it. The rules are in its
prompt (`RenderTask` in `internal/bot/fix.go`):

- **May:** adapt our config to a nixpkgs change (renamed or removed options with a stated
  replacement, changed types, changed defaults), follow a rename nixpkgs' own error
  names, fix our own packages. Only under `hosts/`, `modules/` and `packages/`, one
  cause per commit.
- **Escalates instead:** patching software, disabling or skipping tests, holding a
  package at an older version, removing a package or feature from a host, loosening
  `allowBroken` / `permittedInsecurePackages` / `allowUnfree` / `allowUnsupportedSystem`,
  working around a nixpkgs module (`disabledModules`, `mkForce` over nixpkgs internals,
  silencing assertions or warnings), any change elsewhere or to the lock.

When only some breaks are fixable, it commits those and escalates the rest. The worker
checks every returned commit as a backstop (paths, and added Nix lines such as
`doCheck = false`, `disabledModules`, `allowBroken`, `patches`); the first commit that
breaks a rule, and those after it, become an escalation instead.

### Escalations

The fixer writes what it may not fix to `escalation.json`: what fails, its diagnosis, the
change it would have made (not applied), the rule that stopped it, and a draft upstream
report. The run then carries the fixes it did make on `flake-update`, opens an issue
labelled `flake-bot` per problem ("Flake update needs you: …"), or updates the open one
for the same problem (matched by a key in the body), and ends; that is not a failure of
the bot, so it raises no alert. Nothing lands: `dev` keeps its lock until the break is
fixed on `dev`. The bot never files anything upstream. The issues are closed with a
comment when an update lands or goes up as a pull request.

## Pull requests

Only the lock update lands on `dev` by itself. A run that builds with anything else on
top (the fixer's commits, or patches carried from an earlier run) force-pushes its head
to `flake-bot/update` on GitHub and opens a pull request into `dev`, or updates the open
one; then the run ends. The description lists the inputs that moved, the commits, what
failed before the fix and each fixer attempt's summary. While it is open, each daily
run rebuilds it on the newest `dev` and force-pushes the branch again.

- Merge it, by any method, to land it. The next run finds `dev` has the change and
  drops the patch as empty.
- Close it without merging to reject it. The next run sees the closed pull request
  whose head is its `flake-update`, drops those commits and starts over from `dev`.

The worker exports when the open pull request was opened
(`homelab_flake_bot_pr_opened_timestamp_seconds`, read from GitHub), and
`FlakeBotPRWaiting` emails once one has waited 12 hours, then daily. A run that
conflicts or fails leaves the pull request as it was, on an older `dev`: check its
commits against the list in its description before merging.

The bot pushes nothing else to GitHub but `dev` (only fast-forwards, by the ruleset).
It opens pull requests with the App's Pull requests permission.

## Updaters

An updater is a flake app named `update-<something>` (`apps.x86_64-linux`) that keeps
pins in the repo current itself; the bot knows nothing about what it updates.
`WowAddonUpdate` finds them on `dev` and runs each with `nix run .#update-<something>` in
its worktree, with `GITHUB_TOKEN` set to the App's token for GitHub's API. The
contract:

- It edits files in the repo (its working directory is the repo's top).
- Its stdout is the commit message: the subject on the first line, then the body. The
  bot commits in the repo's shape with the trailer `Flake-Bot: updater`.
- Exit 0: done, even if some of what it updates failed today: it keeps its own record
  of failures and decides when one needs a person. Exit 1: done, but something has
  been stuck that long (`update-wow-addons`: an addon failing to update for 7 days); its
  changes are committed and the run fails with `UpdaterStuck` after landing. Anything
  else: failed; its changes are dropped and the run errors.

To add one, define the app in the flake; the next run picks it up. Today:
`update-wow-addons` (modules/desktop/wow/outputs.nix), which re-pins the WoW Forever
addons in `modules/desktop/wow/addons.json`. It is the only one, so the workflow and its
schedule are named for it (`WowAddonUpdate`, `wow-addon-update`); adding an updater for
something else means renaming both.

## Manifest

`s3://flake-bot/manifest.json` on RGW (`https://rgw.home.garvey.sh/flake-bot/manifest.json`,
readable by anyone; the worker sets that bucket policy):

```json
{
  "commit": "<newest dev commit built>",
  "subject": "...",
  "built_at": "...",
  "hosts": {
    "dovahkiin": { "path": "/nix/store/...-nixos-system-dovahkiin-...", "commit": "...", "subject": "...", "built_at": "..." }
  }
}
```

A host that failed to build keeps its previous entry.

## Identity

- Temporal: its X.509-SVID `spiffe://home.garvey.sh/host/wabbajack/flake-bot` from the
  host's SPIRE agent (selector `systemd:id:flake-bot.service`).
- RGW: the same ID's JWT-SVID, for STS role `flake-bot` (modules/services/rgw-roles.nix).
- GitHub: App `garvey-homelab-bot` (ID 5962895, installation 186728033), one-hour
  installation tokens from its key in `secrets/flake-bot.yaml`, passed to git as an HTTP
  header through git's config environment. Rulesets keep it off `main` and stop it
  force-pushing or deleting `dev`.
- celler: the push token `wabbajack` in `secrets/celler-push.yaml`.

## Running a workflow now

```sh
temporal schedule trigger --schedule-id flake-lock-update --namespace flake-bot ...
```

(`wow-addon-update` for `WowAddonUpdate`, `dev-build` for `DevBuild`)

with the connection flags of an identity that may write to the namespace, or from the
Temporal UI.

## Metrics and alerts

The worker serves `/metrics` on `127.0.0.1:9478`, which Vector on wabbajack pushes to
Prometheus (job `flake-bot`). The values come from Temporal, the newest runs of each
workflow, so a restarted worker exports them again at once:

| Metric | |
|---|---|
| `homelab_flake_bot_last_success_timestamp_seconds{workflow}` | close time of the newest successful run |
| `homelab_flake_bot_last_run_timestamp_seconds{workflow}` | close time of the newest closed run |
| `homelab_flake_bot_last_run_failed{workflow,reason}` | 1 if that run failed; `reason` is its error type (`BuildFailed`, `PatchConflict`, `FixFailed`, `FixerBudget`, `FixerUnavailable`, `UpdaterStuck`, `DevMoved`) or status (`Failed`, `TimedOut`, `Terminated`, ...) |
| `homelab_flake_bot_last_run_failed_targets{workflow}` | targets that run could not build |

The alerts are in `k8s/manifests/prometheus/rules/flake-bot.yaml` and email once a day
while they last. They are about the bot failing to run, not about what it found:

| Alert | When |
|---|---|
| `FlakeBotRunErrored` | the newest run of any workflow failed for a reason of the bot's own (a step that kept failing, a timeout); not `BuildFailed`, `PatchConflict`, `FixFailed`, `UpdaterStuck`, `FixerBudget`, `FixerUnavailable`, or a run someone stopped |
| `FlakeBotUpdaterStuck` | the newest `WowAddonUpdate` failed with `UpdaterStuck`: an updater says something has been stuck long enough to need a person |
| `FlakeBotFixerBudget` | litellm refused the fixer for its budget |
| `FlakeBotFixerUnavailable` | a fixer model call failed to authenticate: the flake-fixer key or litellm's provider key was rejected |
| `FlakeBotUpdateStale` | no successful `FlakeLockUpdate` for 3 days; this is also how an update that does not build even after the fixer shows |
| `FlakeBotDevBuildStale` | no successful `DevBuild` for 12 hours |
| `FlakeBotMetricsMissing` | no metrics from the worker for an hour |

An update needing review is a GitHub pull request, not an alert.
