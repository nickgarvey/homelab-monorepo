#!/usr/bin/env bash
# Uploads the linode-exit image (hosts/linode-exit, nix build .#linode-exit-image)
# to Linode as linode-exit-<date>-<store hash>, flagged cloud-init so that
# instances created from it accept metadata user-data. browser-sessions uses
# the newest one. Image storage is billed (about $0.10/GB a month; the image
# is about 2.5 GB unpacked). Older linode-exit images are listed, not deleted.
#
#   packages/browser-sessions/upload-exit-image.sh   # REGION=us-lax by default
#
# The Linode token is the service's own, from
# k8s/secrets/openbao/mcp-browser/browser-sessions.yaml.
set -euo pipefail

repo=$(git rev-parse --show-toplevel)
img=$(nix build --no-link --print-out-paths "$repo#linode-exit-image")
file=$(echo "$img"/*.img.gz)
label="linode-exit-$(date +%Y%m%d)-$(basename "$img" | cut -c1-8)"

LINODE_CLI_TOKEN=$(nix run nixpkgs#sops -- -d --extract '["secrets"]["linode"]["token"]' \
  "$repo/k8s/secrets/openbao/mcp-browser/browser-sessions.yaml")
export LINODE_CLI_TOKEN
lc() { nix run nixpkgs#linode-cli -- --suppress-warnings "$@"; }
jq() { nix run nixpkgs#jq -- "$@"; }

images() { lc images list --json --all-rows | jq -r '.[] | select(.is_public == false and (.label | startswith("linode-exit-"))) | "\(.id) \(.label) \(.status)"'; }

if images | grep -q " $label "; then
  echo "already uploaded as $label"
else
  lc image-upload --region "${REGION:-us-lax}" --label "$label" --cloud-init "$file"
fi

for _ in $(seq 120); do
  status=$(images | awk -v l="$label" '$2 == l { print $3 }')
  echo "$label: $status"
  [ "$status" = available ] && break
  sleep 10
done
[ "$status" = available ] || { echo "not available after 20 minutes" >&2; exit 1; }

echo "linode-exit images (browser-sessions uses the newest):"
images
