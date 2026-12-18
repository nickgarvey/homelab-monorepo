# deploy

Go rewrite of the NixOS deploy orchestrator.

## What it does

Deploys NixOS configs to managed hosts. A precheck pass first resolves every
host's derivation and system path in one eval and probes all hosts concurrently
(see below). The remaining hosts then move through a pipeline — build, copy,
activate — that overlaps across hosts while keeping activation to one host at a
time.

Each activation is watchdog-protected: arm a `systemd-run` reboot timer, activate
via `switch-to-configuration test`, verify connectivity + system path, persist via
`switch-to-configuration boot`, disarm. If anything between arm and disarm fails
(network breakage, mis-activation, mid-deploy reboot), the watchdog reboots the
target to its previous boot generation.

The machine running the deploy is the exception. When a target's `/etc/machine-id`
matches the local one, no watchdog is armed for it, because its reboot would kill
the deploy and every other build on that machine. If either ID cannot be read,
the safe flow stops before activating.

The closure transfer happens **before** the watchdog is armed, so the at-risk
window contains only fast SSH RPCs, and the path activated is pinned by the
derivation resolved in the precheck (see Precheck pass).

## Quick start

The flake's devShell builds the binary and puts `deploy` on your PATH:

```sh
nix develop -c deploy --hosts ro
nix develop -c deploy                              # deploy the default hosts, build every host
nix develop -c deploy --hosts dragonsreach,talos
```

Or inside the devshell:

```sh
nix develop
deploy --hosts ro
```

Outside the devshell:

```sh
nix run .#deploy -- --hosts ro
```

## Flags

| Flag | Values | Default | Notes |
|---|---|---|---|
| `--hosts` | comma list | (all default hosts) | Named hosts deploy even if `Default=false` (e.g. `dovahkiin`). Without `--hosts`, the `Default=false` hosts are built but not deployed. |
| `--build` | flag | false | Build only; deploy nothing. Without `--hosts` it builds every host. |
| `--mode` | `safe` \| `switch` \| `boot` | `safe` | See modes below. |
| `--reboot` | `never` \| `auto` \| `always` \| `ask` | `never` | See reboot table below. `--mode boot` accepts only `never` and `always`. |
| `--force` | flag | false | Skip safety pre-checks (active print on printer hosts, NVIDIA driver update during a game, OpenBao Raft quorum). |
| `--on-failure` | `stop` \| `continue` | `stop` | What to do with the hosts still queued when one fails. A k3s failure always stops. |
| `--copy-jobs` | int | 4 | Concurrent closure copies. |
| `--max-jobs` | int | (nix.conf) | Passed to `nix build`. 0 leaves it to nix. |
| `--cores` | int | (nix.conf) | Passed to `nix build`. 0 leaves it to nix. |

### Modes

- **`safe`** — full watchdog flow. Use this unless you have a reason not to.
- **`switch`** — `nixos-rebuild switch`, no watchdog. Debug only. Not pipelined:
  nixos-rebuild does its own build and copy per host, so hosts run one at a time.
- **`boot`** — `nixos-rebuild boot`. Persists the new generation without
  activating it. Use for changes that require a reboot to take effect
  (e.g. dbus implementation switch). Nothing is activated, so there is nothing
  to compare against and **no reboot detection runs** — a reboot is owed by
  definition. `--reboot never` (default) stages and warns; `--reboot always`
  stages and reboots. `auto` and `ask` depend on detection and are rejected as a
  usage error.

### Reboot decision

`--reboot` is authoritative and applies uniformly to every host, including
`dragonsreach`, with one exception: the machine running the deploy (matched by
`/etc/machine-id`) is never rebooted, whatever the value. If a reboot is owed
there, it is reported as a warning. A host whose machine ID cannot be read is
treated the same way.

| value | behavior |
|---|---|
| `never` (default) | never reboot; warn in the summary if a reboot is owed |
| `auto` | reboot iff changed, no prompt |
| `always` | reboot every selected host, changed or not |
| `ask` | prompt `[y/N]` iff changed; skip silently if not |

"Changed" is detected in `safe` and `switch` mode only; see `boot` above.

"Changed" = the running kernel version differs from
`/run/current-system/kernel-modules/...`, or `/run/booted-system/kernel-params`
differs (as a set) from `/run/current-system/kernel-params`.

## Per-host policy

Source of truth: `hosts.go` `AllHosts`. `Order` no longer decides when a host is
deployed — in `safe` mode that is decided by readiness — it only orders this
table, the precheck report, and hosts that become ready in the same poll tick.
Summary:

| Host | Order | k8s health | Plain `deploy` | Notes |
|---|---|---|---|---|
| fus / ro / dah | 10–12 | ✓ | ✓ | control plane; SSH + IPv6 gateway ping |
| joor / zah / frul | 13–15 | ✓ | ✓ | k3s agents + Ceph nodes (Ceph gate, below); SSH + IPv6 gateway ping |
| wabbajack | 20 | – | ✓ | build helper (held, below); SSH + gateway ping + IPv6 gateway ping |
| talos | 21 | – | ✓ | SSH + gateway ping; NVIDIA game check (below) |
| lydia | 30 | – | ✓ | build helper (held, below); SSH + gateway ping |
| browser | 31 | – | ✓ | Incus VM on lydia (`Parent`, below); SSH only |
| dovahkiin | 40 | – | build only | deploys only when named explicitly |
| skyforge | 50 | – | ✓ | aarch64; needs binfmt on the deploying machine; printer idle pre-check |
| dragonsreach | 99 | – | ✓ | SSH + internet ping + DNS + IPv6 tunnel + IPv6 internet |

### VMs and their parent (browser)

A host with `Parent` set (`hosts.go`) is a VM running on that host under
Incus (`modules/virtualisation/incus-vms.nix`). `browser` runs on lydia. The
deploy still reaches it over SSH at its own address; `Parent` only orders
and gates it (`parent.go`):

- **Selection is exact.** `--hosts lydia` does not add browser, and
  `--hosts browser` does not add lydia. A plain run selects both.
- **The parent must declare the VM.** The precheck evaluates, once per parent
  per run, the names in `nixosConfigurations.<parent>.config.homelab.incus.vms`
  (none if the option is absent), and refuses a VM that is not among them as a
  failure.
- **Build and copy stay parallel; activation waits.** When both are in the
  run, the VM's activation is held until the parent's whole deploy has
  finished, health checks and any reboot included
  (`[activate] browser is a VM on lydia: holding…`). lydia is also a build
  helper, so in practice browser activates after the fleet build and lydia.
- **Parent failed or skipped → VM skipped.** In the precheck or at any later
  stage, the VM is reported as skipped with the reason `parent lydia failed`
  (or `skipped`), not attempted and not counted as a failure. A parent
  cancelled by `--on-failure stop` cancels its VM too.
- **Parent rebooted → wait for the VM.** Incus autostarts the VM once the
  parent is up, so the VM's SSH is polled with the same wait used after a
  reboot (up to 5 min) before it is deployed.
- **The plan nests VMs** under their parent when both are in it.

`--mode switch` and `--mode boot` deploy one host at a time in `Order`, which
puts each parent before its VMs (a test enforces this), and apply the same
skip and reboot-wait checks before each VM.

### Ceph gate (joor / zah / frul)

Hosts with `CephHealthCheck` (`ceph.go`) wrap the whole per-host deploy, in
every mode:

- **Before:** refuse if an OSD on any *other* host is down. Taking a second
  node's OSD down would leave placement groups below `min_size` and stall I/O.
  The host's own OSD may already be down, since a deploy is often the fix.
- **After** (including any reboot): wait up to 5 min for every OSD up and every
  PG `active+clean` before moving on to the next host.

The gate sets no `noout`: the cluster never marks a down OSD out
(`mon osd down out interval = 0` in `modules/services/ceph.nix`), so an OSD
restarting does not start re-replication however long it takes.

The queries run over SSH on the host itself; each storage node holds the admin
keyring. Serial activation (below) is what makes this a rolling gate.

### Drain before reboot (k3s nodes)

Before rebooting a host with `K8sHealthCheck` (fus/ro/dah/joor/zah/frul), in
every mode, the tool drains its node (`drain.go`):

```
kubectl drain <node> --ignore-daemonsets --delete-emptydir-data --timeout=600s
```

so single-replica workloads (celler, Postgres, …) restart on another node within
a minute or so instead of being down for the whole reboot. Once the host answers
SSH again the node is uncordoned, whether or not it came back in time.

- **Evictions a PodDisruptionBudget refuses are retried** until the timeout.
  The ones that do this on purpose are Longhorn's instance-manager budgets,
  which hold while the node has the last healthy replica of a volume
  (`node-drain-policy: block-if-contains-last-replica`). That happens right
  after the previous control-plane node's reboot, until its replicas rebuild,
  so the drain is also the wait for that.
- **A failed drain fails the host**: the node is uncordoned, it is not
  rebooted (the warning says the reboot is still owed), and, as for any k3s
  failure, the rest of the rollout stops.
- **Pods with no controller are not forced.** kubectl refuses to drain a node
  that has one, and the drain fails instead of deleting something nothing would
  recreate.
- The single-instance CNPG clusters set `enablePDB: false`
  (`k8s/manifests/postgres/cluster.yaml`, `k8s/manifests/wow-corpus/corpus-pg-cluster.yaml`).
  Their budget could only ever refuse, and would stall every drain of their node.
- An interrupted run (Ctrl-C mid-reboot) can leave a node cordoned:
  `kubectl get nodes` shows `SchedulingDisabled`; `kubectl uncordon <node>`.

### Printer pre-check (skyforge)

During the precheck pass, any host in the `printer` group is asked over SSH
whether a print is active — `curl` against moonraker on the host's own
loopback, since it is not reachable from the network — before anything is
built. If the
printer is busy, the host is **skipped** (not failed). Pass `--force` to
override and deploy regardless.

### NVIDIA game check (talos)

Activating another NVIDIA driver version swaps the userspace libraries while the
old kernel module stays loaded until a reboot, so anything that then opens the
GPU fails. A host with `NvidiaGameCheck` (`nvidia.go`) is therefore **skipped**
(not failed) when both hold:

- the driver version in the new system differs from the one behind the host's
  `/run/opengl-driver`, and
- Steam is running a game: it starts each one, non-Steam shortcuts included,
  under a process named `reaper`. A launcher started from Steam (Battle.net)
  counts as a game for as long as it is open. Games started outside Steam are
  not seen.

It is checked in the precheck pass, before anything is built, and in `safe` mode
again right before activation, since a game may have started during the build. If
the host cannot be asked about games, it is skipped. `--mode boot` activates
nothing and is not checked. Pass `--force` to override.

## Precheck pass

Before any host is touched, the run does two things for the whole fleet at once:

1. **Resolve** every selected host's system toplevel in a single `nix eval`.
   One process means nixpkgs is evaluated once for the fleet rather than once
   per host (~30s for nine hosts).
2. **Probe** all hosts concurrently: SSH reachability, moonraker print state for
   the `printer` group, and whether the host already runs *and* boots the
   resolved path. Alongside the probes, each selected VM's parent is evaluated
   for the VMs it declares (see VMs and their parent).

The result is printed as a `Plan` block in host order (the probes are
concurrent; the reporting is not, so the output stays deterministic).

This decides these things before the first build runs:

- **Up to date** hosts skip build and copy entirely. They still go through the
  post-deploy path, because a host can be running the right config and still owe
  a reboot from an earlier one.
- **Mid-print** printer hosts are skipped without having built the most
  expensive closure in the fleet first. `--force` overrides.
- **Hosts mid-game** that would get another NVIDIA driver version are skipped.
  `--force` overrides.
- **Unreachable** hosts fail in seconds instead of after a multi-minute build.
- **VMs** their parent does not declare fail; VMs whose parent failed or was
  skipped here are skipped.

A k3s node that fails the precheck aborts the whole run: the rolling deploy
takes one node down at a time assuming the other two are up, so rolling a second
with one already down would risk etcd quorum. This mirrors what a mid-deploy k3s
failure already does.

The precheck resolves each host's *derivation* as well as its output path, and
the pipeline builds that derivation rather than the flake reference. Nothing
re-evaluates between the precheck and activation, so the path that is activated
is necessarily the one that was built.

That pinning is load-bearing, not an optimisation. `inputs.self.lastModified`
reaches the closure of every host importing `modules/containers/knot-auth.nix`
(the zone serial reads it), so *any* change to the source tree — a commit, or
merely staging a file — moves those hosts' store paths. A build that re-evaluated could produce a different path than the precheck
committed to, and the poller below would wait forever on one that never appears.

The same coupling blunts the up-to-date skip: after editing anything in the repo,
those hosts look stale even when nothing about them actually changed.

## Pipelined deploy

`--mode safe` overlaps the stages across hosts. A host copies as soon as its own
build lands and activates as soon as its own copy lands, without waiting for any
other host:

```
  ┌─ nix build  (ONE process, every changed host, --keep-going) ───────────┐
  │     poller: nix path-info per pending host, every 2s                   │
  └──────────┬─────────────────────────────────────────────────────────────┘
             │ this host's path is valid
             ▼
      copy workers (--copy-jobs, default 4)   nix copy --to ssh-ng://…
             │ this host's copy succeeded
             ▼
      activation worker (exactly ONE)         the safe flow below
```

Both queues are buffered to the host count, so no stage can block another.

**One `nix build` for the whole fleet** is what bounds this machine. A single nix
client is capped at nix's `max-jobs` no matter how many hosts are selected;
N concurrent `nixos-rebuild` processes would each get their own budget, so the
ceiling would be `max-jobs × N`. It also means derivations shared between hosts
are built once rather than once per host. `--max-jobs` and `--cores` are passed
through for when the machine is also in use.

`--keep-going` is why one host failing does not abort the others' builds; per-host
success is then decided by `nix path-info`, not by parsing the build log.

**Activation stays serial** — exactly one host is ever inside a watchdog window.
Everything that depended on that still holds for free: the k3s rolling gate
(`WaitForK8sReady` runs inside the activation, so the next node cannot start
until the previous one is Ready), the Ceph gate (likewise, until every PG is
active+clean again) and the `--reboot ask` prompt.

**Build helpers activate after the build.** wabbajack and lydia (`Builder` in
`hosts.go`) take remote builds from talos (`modules/core/nix-builder.nix`), and
activating one can restart its nix-daemon, which kills the builds it is running
for the other hosts. A helper that becomes ready while the fleet build is still
going is held (`[activate] <host> is a build helper: holding…`) and activates as
soon as the build finishes. Other hosts activate around it as usual, and a held
helper is still cancelled if an earlier failure stops the run.

Ordering is otherwise first-ready-first-served rather than fixed by `Order`;
`Order` survives only as the tiebreak between hosts that become ready in the same
poll tick, which keeps runs reproducible. In particular **the router is no longer
deployed last**. Activating `dragonsreach` restarts its network, so a copy in
flight to another host can fail; that host is reported failed and re-running
redeploys only what did not land.

The closure transfer is `nix copy --to ssh-ng://<host> --substitute-on-destination
--no-check-sigs`, not `nixos-rebuild --target-host --sudo`. The remote nix-daemon
does the store write, so no sudo is involved.

`--no-check-sigs` is required, not an optimisation. Everything the pipeline
copies was just built locally and carries no signature, and `nix copy` asks the
destination to verify signatures by default — it does **not** relax that just
because the connection is trusted. Without the flag a transfer dies partway with
`cannot add path '...' because it lacks a signature by a trusted key`.

The flag is a request, not a bypass: the destination only honours it for a
connecting user in its `trusted-users`, which `modules/core/nixos-common.nix`
sets fleet-wide. Both halves are needed — `nix store info --store ssh-ng://<host>`
reporting `"trusted":true` only means the daemon *would permit* an unsigned add,
not that `nix copy` will request one.

## Remote builders

talos hands builds to two helpers, so one host's long compile does not hold up
the rest. wabbajack is preferred: 32 threads, a 96G cap and 2 jobs, with
speedFactor 4 so big-parallel builds such as Ceph and kernels land there first,
including aarch64 through binfmt. lydia comes next: 16 threads, a 48G cap and
2 jobs. talos keeps its own build slots, so `nix build`, and this tool's one
fleet build, spread derivations across all three machines. Only talos uses
helpers; dovahkiin and the other hosts always build locally.

- **Helper side:** `modules/core/nix-builder.nix`. `nix.sshServe` creates
  `nix-ssh`, which is forced to `nix-daemon --stdio` with no TTY or forwarding.
  Builds run in the helper's nix-daemon cgroup with a per-host `MemoryMax`, low
  CPU and IO weight, and Nice 10, so they yield to the host's own services.
  sshd's keepalive ends a build ~30s after talos disappears.
- **talos side:** `nix.buildMachines` in `hosts/talos/configuration.nix`. The
  daemon logs in with talos's SSH host key, and each helper's host key is pinned
  (`publicHostKey`), so there is no separate secret. Helpers fetch inputs from
  the caches themselves (`builders-use-substitutes`). Root's SSH config gives
  them `ConnectTimeout 5` and a ~30s keepalive cutoff.
- **Helpers are optional.** An unreachable helper costs ~5–12s, then the
  derivation builds elsewhere, locally if need be. Losing a helper mid-build
  fails only the derivations it was running; re-running finishes them.
  Activation of a helper waits for the build (above).
- **Results** are copied back to talos, and `celler-watch-store` there pushes
  them to celler like any local build.
- **Trust:** talos accepts a helper's outputs unsigned and deploys them
  everywhere, so a compromised helper could ship a tampered build to every
  host. `nix-ssh` is a trusted user on the helper, which Nix treats as root
  there.

Checking and repairing:

```sh
cat /etc/nix/machines                       # on talos: the helpers it uses
k=$(awk '$1 ~ /lydia/ {print $NF}' /etc/nix/machines)
sudo nix store info --store "ssh-ng://nix-ssh@lydia?ssh-key=/etc/ssh/ssh_host_ed25519_key&base64-ssh-public-host-key=$k"
# "Trusted: 1" means auth works. A plain `nix store info --store ssh-ng://…`
# fails host-key checking, because it does not read the machines file.
```

A build log line `building '…' on 'ssh-ng://nix-ssh@wabbajack'` shows where a
derivation ran. If none ever show up, the helpers are being skipped: a helper
is down, or a key changed. A reinstalled talos has a new host key: update the
key in `modules/core/nix-builder.nix`. A reinstalled helper: update its
`publicHostKey` (base64 of its `/etc/ssh/ssh_host_ed25519_key.pub`) in talos's
config. Nothing fails meanwhile; builds just stay on talos.

## Safe deploy flow

Per host, once its closure is already on the target:

```
1. Stop stale deploy-watchdog-* + nixos-rebuild    (pre-watchdog)
   units from prior runs
2. Arm watchdog (systemd-run, 2 min)              ─┐
3. switch-to-configuration test                    │
4. Verify connectivity (per-host checks, 3 retries)│ at-risk window
5. Verify /run/current-system == built path        │ (only fast SSH RPCs)
   — released here if the switch simply didn't take│
6. Persist: nix-env --set + switch-to-config boot  │
7. Disarm watchdog                                ─┘

8. Reboot if needed (per the decision table above; k3s nodes drained first)
   + k8s health (if applicable)
```

A host the precheck found already up to date skips straight to step 8, since it
may still owe a reboot from an earlier run.

### When the watchdog fires

The target reboots to its previous boot generation. The run reports the host as
failed and moves on according to `--on-failure`; a k3s node always hard-stops the
remaining rollout, for cluster stability.

### When the watchdog is released early

Step 6 is what changes the boot default, so up to that point a watchdog reboot
can only land the host back on the generation it is already running. Two failure
paths therefore stop the timer instead of letting it fire:

- **Step 5, host still on its pre-deploy generation.** Step 4 has just proved it
  reachable, and `/run/current-system` still names what it came up on, so the
  activation did not take effect and the reboot would restore the config already
  live. The host is reported failed; investigate the activation failure and
  re-run for that host. An unreadable path, or a third generation we can't
  account for, still leaves the watchdog armed.
- **Step 2, arm reported failure.** The arm is deliberately not retried, so a
  failure may still have armed the timer before the connection died. Nothing has
  been activated at that point, so the timer is stopped before aborting.

Steps 3 and 4 keep the watchdog: there the host may be unreachable, and the
reboot to its persisted boot generation is the only recovery.

### Why we don't use `nixos-rebuild test` / `nixos-rebuild boot` under the watchdog

`nixos-rebuild` re-evals and re-checks the closure on every invocation. The
pipeline already populated the target's nix store with `nix copy`, so we can call
`switch-to-configuration` directly on the known store path. This keeps the
watchdog window to seconds — and the re-eval would also be free to produce a
different path than the one that was copied.

## Connection reuse

A safe deploy issues 15–25 remote commands per host. Each one used to be its own
`ssh` process, and so its own TCP + key exchange + auth handshake. The run now
opens **one ControlMaster per host** and every command rides it: `SSHControl`
(`ssh.go`) owns a socket directory under `/tmp` for the life of the process,
`ExecRunner` carries it, and `SSHArgv` splices in `ControlMaster=auto` +
`ControlPath` + `ControlPersist`. `nixos-rebuild`'s own ssh calls join the same
master via `NIX_SSHOPTS`.

The interesting part is what happens when a connection drops — which it does
routinely, since activation restarts networkd and reboots are a normal outcome.
Without a master, a drop costs nothing: the next command simply dials again.
With one, a drop leaves a socket that still *looks* alive, and a new session on
it ignores `ConnectTimeout` and blocks for ~45s. Left unhandled that turns a
healthy host into a failed connectivity check, and a failed connectivity check
reboots the box. Three things prevent it:

1. **Liveness probes never use the master.** The reboot wait, the
   post-activation probe, and the `ssh` connectivity check use `SSHRunDirect`
   (`ControlMaster=no`, `ControlPath=none`). Asking "is this host back?" is only
   meaningful over a fresh handshake.
2. **Everything else redials once.** `SSHRun` treats exit 255 or a timeout as a
   transport failure, discards the master and retries. Every command routed this
   way is idempotent. Arming the watchdog and activation use `SSHRunOnce`
   instead — the first must not run twice, the second does its own disconnect
   handling.
3. **The master is dropped where a drop is expected**: after activation
   (unconditionally — exiting 0 does not mean the connection survived), after
   issuing a reboot, between connectivity retries, and after `nixos-rebuild
   switch`.

`ControlPersist=300` is the backstop for anything that escapes: an orphaned
master reaps itself. Masters are closed per host as the run moves on, on normal
exit, and on SIGINT/SIGTERM.

Set `DEPLOY_NO_SSH_MUX=1` to turn all of this off; the argv is then identical to
the pre-multiplexing tool.

## Run log (journald)

Every run is also written to the journal of the machine running `deploy`, so it
can be read after the terminal is gone:

```sh
journalctl -t deploy                     # all runs
journalctl -t deploy -p err              # failures only
journalctl DEPLOY_RUN_ID=<id>            # one run
journalctl -t deploy DEPLOY_HOST=talos   # one host's results
```

What is journaled, all tagged `SYSLOG_IDENTIFIER=deploy` and `DEPLOY_RUN_ID`:

- every line the tool prints (stdout at info, stderr at err);
- a start entry with the full command line (`DEPLOY_EVENT=start`, `DEPLOY_ARGV`);
- one result per host (`DEPLOY_HOST`, `DEPLOY_RESULT`: `deployed`, `built`,
  `skipped`, `failed`, `build-failed`, `copy-failed`, `deploy-failed`, `cancelled`);
- an end entry (`DEPLOY_EVENT=end`, `DEPLOY_EXIT`, `DEPLOY_OUTCOME`), including
  when SIGINT, SIGTERM or SIGHUP ends the run (`interrupted by hangup`).

The nix build log streams to the terminal only. When a build fails, its last 40
lines are journaled as one entry. The full log of each derivation is in
`/nix/var/log/nix/drvs` (`nix log <drv>`). Without journald the run carries on
with terminal output only.

## Tests / development

```sh
cd packages/deploy && nix develop -c go test ./...
cd packages/deploy && nix develop -c go vet  ./...
nix flake check                                   # runs the same go test
```

All command invocations go through a `Runner` interface so the deploy state
machine is tested with a `FakeRunner` — no real ssh required.
