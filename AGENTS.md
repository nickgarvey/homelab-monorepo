# Homelab Monorepo Conventions

One repo for the whole homelab. It was assembled from four repos imported with
full history. Their last commits here, under the directory names of the time:
nix-configs 5523915675c1, k8s-gitops e0587a96190a, homelab-nixpkgs
f2968153c12c, homelab-esp32-devices 4270cefde70d.

| Directory | What it holds | Its own conventions |
|---|---|---|
| `hosts/` | One directory per NixOS host, with Incus VMs under `hosts/vms/` (plus `seed.nix`, the image they are created from); `hosts/outputs.nix` defines every `nixosConfiguration`. | below |
| `modules/` | Shared NixOS modules, grouped by concern; dotfiles and other inputs sit beside the module that uses them. | below |
| `patches/` | Patches for bugs in upstream software (nixpkgs or the project itself). Each patch starts with a header: Upstream, Upstreamable (and if not, why), How, Written (date, version), Last checked, Remove when. | — |
| `secrets/` | SOPS secrets for NixOS hosts. (k8s and firmware secrets live in their own directories.) | — |
| `docs/` | Runbooks and notes for hosts and infrastructure. | — |
| `devshells/` | The dev shells (`default`, `makernexus`, `pcb`). | — |
| `packages/` | Software we build: packages, container images, the `deploy` tool. | — |
| `k8s/` | Kubernetes manifests for the k3s cluster, applied by hand (no in-cluster GitOps controller). | `k8s/AGENTS.md` |
| `firmware/` | ESP32 device firmware (ESP-IDF) and its dev shell. | — |
| `agents/` | Agents run in OpenShell sandboxes on k3s: per-agent image, sandbox policy, provider profile and instructions. | `agents/README.md` |
| `factory/` | The software factory's definition for this repository (Open Factory Spec v0.2.0, homelab settings under `x-homelab:`), validated by a flake check; the machinery is in `packages/factory/`. | `factory/README.md` |
| `hardware/` | PCB designs, one directory per board: the circuit in SKiDL, the KiCad project, layout scripts and fab outputs. Tools are in `nix develop .#pcb`. | — |
| `pki/` | The private root CA: its certificate, its sops-encrypted key, and the scripts that create it and sign intermediates. | `pki/README.md` |
| `.agents/skills/` | Agent skills, one `SKILL.md` per skill. pi reads them here; Claude Code reads them through the `.claude/skills` symlink. | — |

## equipment-business

`~/equipment-business` is a separate private repo whose content is competitive
data. It uses infra from here (namespace `equipment-business`, RGW roles and
buckets, Temporal access, browse tasks), and those grants belong here. Nothing
else about it does: no business strategy, data sources, products, prices or
findings, and no description of how it uses a service beyond what the grant
needs (namespace, service account, bucket, access). This covers code, comments,
docs, examples, test fixtures, commit messages and ait issues. A feature it
prompts is written here as a general feature, with no examples drawn from it.
Refer to it only as "equipment-business (that repo's deploy/k8s)".

## The flake

There is one flake, at the repo root, with one `flake.lock`. `hosts/`,
`devshells/`, `packages/`, `firmware/`, `agents/`, `factory/`, `pki/`, `k8s/` and `modules/desktop/wow/`
each define their outputs in their own `outputs.nix`, and `flake.nix` merges them,
failing evaluation if two define the same output name. Nix finds the root flake from any subdirectory,
so `nix run .#deploy` and `nix build .#<pkg>` work from anywhere in the repo.

- `nix develop` gives the default shell: deploy, go, python, kubectl, helm, skopeo,
  jq. The `openshell` CLI is left out (a from-source Rust build that no binary
  cache has); talos has it installed, elsewhere get it with
  `nix shell .#openshell`.
  The only other shells are `.#esp32` (ESP-IDF; needed for anything in
  `firmware/`), `.#pcb` (SKiDL, KiCad, Freerouting; needed for anything in
  `hardware/`) and `.#makernexus`.
- There is one `nixpkgs`. Two inputs keep their own locked nixpkgs on purpose:
  `nixpkgs-esp-dev` (pins ESP-IDF for the firmware) and `nixos-raspberrypi`
  (skyforge's vendor kernel must match its userspace). Ceph is held to one major
  by an assertion in `modules/services/ceph.nix`.

Paths in comments and docs ("k8s/manifests/zot/deployment.yaml",
"modules/networking/dns.nix") are relative to the repo root unless they start
with `./`.

SOPS rules for every directory are in the root `.sops.yaml`.

## Packages

Everything under `packages/` is built from this repo. Two kinds live there:

- Packages with an `outputs.nix` are flake outputs (`nix build .#<name>`);
  hosts use them as `inputs.self.packages.<system>.<name>`.
- Packages with a `default.nix` (helium-browser, agent-issue-tracker, agents, bosl2, thinkrail, jwt-svid-proxy,
  storj-gateway-st) are built by the module that uses them, with
  `pkgs.callPackage ../../packages/<name> { }`.

`deploy` is neither: it has only Go source, and `packages/outputs.nix` builds
it inline as the `deploy` flake output (also used as the `deploy-tests` check).

## NixOS: module taxonomy

Modules live under `modules/` grouped by concern. Add new modules to the
narrowest matching subdir; create a new one only when you have ≥2 related files.

| Subdir | What belongs here |
|---|---|
| `core/` | Baseline config applied to virtually every host (NixOS defaults, SSH, locale, CA certs). Currently: `nixos-common`, `nspawn-cleanup`, `server-base` (networkd + systemd-boot + sops defaults for LAN servers; k3s-common builds on it). |
| `networking/` | Network configuration and shared host-address data. Currently: `networkd`, `network-manager`, `dns`, `zone` (Knot zone file built from the dns.nix data), `lan-hosts`, `ipv6-accept-ra-routes`, `thunderbolt-mesh` (FRR-routed Thunderbolt mesh between the storage nodes). |
| `desktop/` | Workstation/desktop features (Wayland compositors, audio, packages, udev rules for peripherals). Currently: `common-workstation`, `umbriel` (Umbriel compositor session with the noctalia shell), `steam`, `upower-overlay`, `printer`, `orca-slicer`, `orca-skyforge` (OrcaSlicer preset host + API key for skyforge), `openscad` (OpenSCAD + BOSL2, and the Claude Code skill for LLM-written parts), `zot-push` (containers auth.json for pushing to oci.garvey.sh), `wow/` (World of Warcraft: Forever on talos, removable as the directory plus its import and its `outputs.nix` line in `flake.nix`: addons pinned in `addons.json` and installed by home-manager, `wow-addon-pin`, the `update-wow-addons` app flake-bot runs daily, the hourly collector-price data addon). |
| `services/` | Host services that don't fit a tighter category. Currently: `smb-automount`, `fancontrol`, `ceph` (mon/mgr/OSD/RGW/MDS on joor/zah/frul, no Rook), `ceph-restore` (restore tools for the Ceph backups the k3s worker makes), `cephfs-mount` (~/local-drive on CephFS, per-host cephx key), `ceph-cluster` (fsid and mon hosts, plain data shared by ceph and cephfs-mount), `home-assistant` (Home Assistant podman pod on lydia: HA, Z-Wave JS, Matter server, OTBR), `ha-cert-probe` (checks the cert Home Assistant serves), `home-assistant-backup` (daily archive of lydia's `/fast/homeassistant` to the `homeassistant-backup` RGW bucket), `netboot-server` (pixiecore PXE for live-netboot), `repo-backup` (daily archive of ~/homelab-monorepo, ait DB included, to CephFS with 30-day retention), `vector-agent` (host metrics pushed to Prometheus; the journal shipped to VictoriaLogs on hosts with a SPIRE agent), `netconsole` (kernel log over UDP to the k3s receiver in `k8s/manifests/netconsole/`), `flake-bot` (the flake-update, dev-build and updater-app Temporal worker, `packages/flake-bot`; no host imports it since the Forgejo cutover, ait nix-eWI6l.1.7). |
| `k3s/` | Kubernetes cluster node configuration. Currently: `k3s-common`. |
| `router/` | Router subsystem (nftables, DHCP, DNS, IPv6 tunnel, NAT64). Exposes a `default.nix` — import the directory. |
| `containers/` | systemd-nspawn container definitions. Common networking lives in `common.nix`. |
| `microvm/` | MicroVM guest definitions. |
| `virtualisation/` | VM hypervisors and their guests. Currently: `incus`, `incus-vms` (VMs a host owns: project, profile, client cert, creation from the seed image), `incus-guest` (baseline for NixOS guests in Incus VMs), `incus-metrics` (Vector scrapes Incus /1.0/metrics with its JWT-SVID), `incus-browser-sessions` (the restricted project, WireGuard-only bridge and image for packages/browser-sessions). |
| `llms/` | LLM tooling. Currently: `pi` (terminal coding agent), `thinkrail` (JetBrains' pi IDE, CLI served to the browser). |
| `home/` | home-manager config. Currently: `ngarvey` (imported by `common-workstation`), and the dotfiles it installs in `dotfiles/`. |

## NixOS: imports

Hosts import individual files by path:

```nix
imports = [
  ../../modules/core/nixos-common.nix
  ../../modules/networking/networkd.nix
  ../../modules/desktop/common-workstation.nix
];
```

No `default.nix` aggregators — except `router/`, which intentionally exposes
one. Hosts opt in to each module explicitly.

## NixOS: host `configuration.nix` structure

```nix
imports = [
  ./hardware-configuration.nix          # hardware-config first
  # shared modules, grouped by subdir:
  ../../modules/core/nixos-common.nix
  ../../modules/networking/networkd.nix
  ../../modules/services/fancontrol.nix
  # host-specific opt-ins last
];
# host-specific config below the imports block
```

## NixOS: paths escaping `modules/`

A file used by a single module (a dotfile, a script, a JSON data file) sits
next to that module and is referenced as `./<file>`; home-manager dotfiles are
under `modules/home/dotfiles/`. Root directories (`packages/`, `patches/`,
`secrets/`) are reached by paths relative to the module's own location: from a
subdir such as `modules/desktop/` they are two levels up (`../../`), not one.
Example: `../../patches/my-fix.patch`.

## NixOS: module header comment

The first non-blank line of each module should be a `#` comment describing its
purpose in one sentence, so `ls` + skimming the top of a file is enough to
understand what it does.

## Deploys and reboots

The deploy tool warns "needs reboot" whenever a host's running kernel differs
from its new generation. Treat that as informational: do not relay it, suggest
a reboot, or list it as a follow-up. The human decides when hosts reboot. Only
raise a reboot when the task itself cannot finish without one (e.g. a kernel
module or kernel parameter the change depends on).

## Branches and landing

`main` is the only long-lived branch; there is no `dev`. Several agents work
on the repo at once, so:

1. Do every change, however small, on its own branch in a fresh worktree
   under `.claude/worktrees/`, branched from `main`. Commits there can be
   messy.
2. When the work is finished, consolidate the branch into one commit per
   piece of work (one ticket, one commit) in the shape below, and check that the consolidated tree is identical to
   the one you tested (`git diff <old-tip> <new-tip>` is empty).
3. Rebase onto the latest `main` and land by fast-forward only: `git fetch .
   <branch>:main`, or `git merge --ff-only <branch>` in the checkout that has
   `main`. Confirm with `git log --oneline -3 main`.

Agents never push; the human pushes `main`.

## Commit messages

Use this shape, with the subject on the first line:

```
<subject>

Human Text:
None

LLM Text:
<body: what changed and why>
```

Leave `Human Text:` as `None`; the human fills it in later. Put your
explanation under `LLM Text:` (leave it empty if the subject says it all). Do
not add a `Co-Authored-By:` trailer.
