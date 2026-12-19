#!/usr/bin/env bash
# Makes a Forgejo machine account that authenticates with a JWT-SVID: the user
# (no usable password), and its Authorized Integration `spiffe`, which accepts
# JWTs from SPIRE's OIDC provider whose sub is the given SPIFFE ID, with the
# scopes write:repository and write:issue, for the given repository only.
# Prints the integration's audience on stdout: the workload fetches its
# JWT-SVID with exactly that one audience. Safe to run again: an existing
# account and integration are checked, not duplicated. Needs kubectl access to
# the forgejo and postgres namespaces (README.md, "Machine accounts").
# Usage: machine-account.sh <username> <spiffe-id> <owner/repo>
set -euo pipefail

if [ $# -ne 3 ]; then
  echo "usage: $0 <username> <spiffe-id> <owner/repo>" >&2
  exit 2
fi
user=$1 spiffe_id=$2 repo=$3
[[ $user =~ ^[a-z0-9][a-z0-9._-]*$ ]] || { echo "bad username: $user" >&2; exit 2; }
[[ $spiffe_id =~ ^spiffe://home\.garvey\.sh/[^*?]+$ ]] || { echo "bad SPIFFE ID: $spiffe_id" >&2; exit 2; }
[[ $repo =~ ^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$ ]] || { echo "bad repository: $repo" >&2; exit 2; }

command -v jq >/dev/null || jq() { nix run nixpkgs#jq -- "$@"; }
fj() { kubectl -n forgejo exec deploy/forgejo -c forgejo -- forgejo "$@"; }

issuer=https://spiffe-oidc.home.garvey.sh
integration=spiffe
scopes=(write:issue write:repository)

# The user. Its password is random and thrown away, so it cannot sign in or
# use git over HTTPS with one; the noreply domain is Forgejo's own.
if fj admin user list | awk -v u="$user" 'NR > 1 && $2 == u { f = 1 } END { exit !f }'; then
  echo "user $user exists" >&2
else
  fj admin user create --username "$user" --email "$user@noreply.git.home.garvey.sh" \
    --random-password --random-password-length 64 --must-change-password=false >/dev/null
  echo "user $user created" >&2
fi

# The CLI cannot list integrations, so look in the database (read-only).
primary=$(kubectl -n postgres get cluster postgres -o jsonpath='{.status.currentPrimary}')
existing=$(kubectl -n postgres exec -i "$primary" -c postgres -- \
  psql -U postgres -d forgejo -tA -v ON_ERROR_STOP=1 -v user="$user" -v name="$integration" <<'SQL'
SELECT json_build_object(
  'issuer', ai.issuer,
  'rules', ai.claim_rules -> 'rules',
  'scope', ai.scope,
  'all_repos', ai.resource_all_repos,
  'audience', ai.audience,
  'repos', (SELECT coalesce(json_agg(lower(r.owner_name) || '/' || r.lower_name), '[]'::json)
            FROM authorized_integ_resource_repo ar
            JOIN repository r ON r.id = ar.repo_id
            WHERE ar.integ_id = ai.id))
FROM authorized_integration ai JOIN "user" u ON u.id = ai.user_id
WHERE u.lower_name = lower(:'user') AND ai.name = :'name';
SQL
)

if [ -n "$existing" ]; then
  if [ "$(wc -l <<<"$existing")" -ne 1 ]; then
    echo "$user has more than one integration named $integration; remove the extra ones" >&2
    exit 1
  fi
  want=$(jq -cn --arg iss "$issuer" --arg sub "$spiffe_id" --arg repo "${repo,,}" \
    --args '{issuer: $iss, rules: [{claim: "sub", compare: "eq", value: $sub}],
             scope: ($ARGS.positional | sort), all_repos: false, repos: [$repo]}' "${scopes[@]}")
  have=$(jq -c '{issuer, rules, scope: (.scope | split(",") | sort), all_repos, repos: (.repos | sort)}' <<<"$existing")
  if [ "$have" != "$want" ]; then
    echo "$user already has an integration $integration that differs:" >&2
    echo "  have: $have" >&2
    echo "  want: $want" >&2
    echo "delete it (README.md, \"Machine accounts\") and run this again" >&2
    exit 1
  fi
  echo "integration $integration exists and matches" >&2
  jq -r .audience <<<"$existing"
  exit 0
fi

scope_flags=()
for s in "${scopes[@]}"; do scope_flags+=(--scope "$s"); done
created=$(fj admin user create-authorized-integration -u "$user" --name "$integration" \
  --description "JWT-SVID of $spiffe_id" --issuer "$issuer" \
  --claim-eq "sub=$spiffe_id" "${scope_flags[@]}" --repo "$repo")
echo "integration $integration created" >&2
echo "$user needs write access to $repo: add it as a collaborator (README.md, \"Machine accounts\")" >&2
jq -r .audience <<<"$created"
