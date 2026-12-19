#!/usr/bin/env bash
# Adds Forgejo's auth source `authelia` (Authelia OIDC, client `forgejo` in
# k8s/manifests/authelia/configmap.yaml), or brings an existing one in line
# with this file. Safe to run again: after a change here or a new client
# secret. Needs kubectl access to the forgejo namespace and the sops key for
# k8s/secrets/openbao/forgejo/forgejo.yaml (README.md, "Accounts").
# Usage: oidc-source.sh
set -euo pipefail

cd "$(git -C "$(dirname "$0")" rev-parse --show-toplevel)"
command -v sops >/dev/null || sops() { nix run nixpkgs#sops -- "$@"; }
fj() { kubectl -n forgejo exec deploy/forgejo -c forgejo -- forgejo "$@"; }

name=authelia

# The image has no shell, so the secret cannot be read from a file in the pod:
# it goes in as an argument of the exec.
secret=$(sops -d --extract '["secrets"]["identity"]["oidc-client-secret"]' \
  k8s/secrets/openbao/forgejo/forgejo.yaml)

# The callback is https://git.home.garvey.sh/user/oauth2/authelia/callback,
# Authelia's redirect URI. The username, email and groups come from the
# userinfo endpoint ([oauth2_client] in configmap.yaml). Authelia lets only
# ngarvey in; the required claim refuses anyone else here as well.
settings=(
  --name "$name"
  --provider openidConnect
  --key forgejo
  --secret "$secret"
  --auto-discover-url https://auth.home.garvey.sh/.well-known/openid-configuration
  --scopes openid --scopes profile --scopes email --scopes groups
  --required-claim-name preferred_username
  --required-claim-value ngarvey
  --group-claim-name groups
  --admin-group admins
)

id=$(fj admin auth list | awk -v n="$name" 'NR > 1 && $2 == n { print $1 }')
if [ -z "$id" ]; then
  fj admin auth add-oauth "${settings[@]}"
  echo "auth source $name added"
else
  fj admin auth update-oauth --id "$id" "${settings[@]}"
  echo "auth source $name (id $id) updated"
fi
unset secret settings
fj admin auth list
# The running server keeps the provider it built at start (or at its first
# use): a changed source takes effect after a restart.
echo "now: kubectl -n forgejo rollout restart deploy/forgejo"
