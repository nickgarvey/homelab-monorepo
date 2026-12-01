---
name: garage-bucket
description: Provision, inspect, or grant access to a bucket/key on the homelab garage S3 cluster. Use when asked to create an S3 bucket, make garage credentials, list buckets/keys, or check garage cluster status.
---

# Provisioning garage buckets and keys

Garage runs in a systemd-nspawn container named `garage` on **lydia** and
**wabbajack** (two-node cluster, RF=2). Config lives in
`modules/containers/garage.nix`; the `garage-init` unit only bootstraps the
`default` bucket, so every other bucket/key exists purely as cluster state —
creating one is a **runtime** operation, not a repo edit.

## Running the CLI

`machinectl shell` swallows output. Use `systemd-run --pipe`, set PATH, and
source the sops-rendered env file for `GARAGE_RPC_SECRET`:

```bash
ssh lydia 'sudo -n systemd-run -M garage --pipe --quiet /bin/sh -c \
  "export PATH=/run/current-system/sw/bin:\$PATH; . /run/garage.env; \
   export GARAGE_RPC_SECRET GARAGE_ADMIN_TOKEN; garage status"'
```

Everything below is the `garage ...` part of that wrapper. Either node works.

## Provision a bucket with its own key

```
garage bucket create <name>
garage key create <name>-key
garage bucket allow --read --write --owner <name> --key <name>-key
```

`key create` prints the Key ID and Secret key **once** — capture that output.
Convention here: one key per bucket, named `<bucket>-key` (see `zot-key`,
`llm-models-key`).

Verify with `garage bucket info <name>` — the authorized key should show `RWO`.

## Other commands

- `garage bucket list`, `garage key list`, `garage key info <key>`
- `garage status` — healthy nodes, zones, capacity
- Revoke: `garage bucket deny --read --write --owner <bucket> --key <key>`
- Delete: `garage bucket delete --yes <name>`, `garage key delete --yes <key>`

## Handing over credentials

Write an env-style file with `umask 077`:

```
AWS_ACCESS_KEY_ID=GK...
AWS_SECRET_ACCESS_KEY=...
AWS_DEFAULT_REGION=garage
AWS_ENDPOINT_URL=https://garage.home.garvey.sh
```

The endpoint resolves over LAN IPv6 only (blocky on the router).

awscli uploads need `AWS_REQUEST_CHECKSUM_CALCULATION=when_required`, or garage
rejects them.

## Making a key permanent config

Only needed if a NixOS host must consume the bucket. Pattern:
`secrets/<name>.yaml` (sops) + a module rendering a `sops.templates` env file —
see `modules/llms/hf-to-garage.nix` and `secrets/llm-models.yaml`. Ad-hoc keys
for humans or one-off consumers don't need this.

## Gotchas

- Write quorum is 2, so **one node down blocks all writes**, including bucket
  creation.
- Changing the replication factor is not an online operation; it needs a
  `meta/cluster_layout` wipe on every node.
- Adding a node needs `garage repair blocks` after `layout apply`, otherwise
  block transfer stalls at 0.
