# wow-addon-pin: edit modules/desktop/wow/addons.json, the lock of the WoW
# Forever addons that home-manager installs on talos
# (modules/desktop/wow/addons.nix). Run it anywhere in a checkout of
# homelab-monorepo. flake-bot's UpdaterRun runs `update` on dev daily (through
# the flake app update-wow-addons); by hand, commit and deploy talos after.
#
#   list                               the pinned addons
#   set NAME PROJECT [FILE_ID]         pin NAME to a file of CurseForge project
#                                      PROJECT: FILE_ID, or the newest release
#                                      built for Forever
#   set-github NAME OWNER/REPO ASSET [TAG]
#                                      pin NAME to a GitHub release asset; ASSET
#                                      is its name with {version} for the tag
#                                      without its leading v (QuestieDB:
#                                      Questie/QuestieDB QuestieDB-{version}-all.zip);
#                                      TAG, or the latest release
#   set-url NAME URL VERSION           pin NAME to a fixed zip URL
#   remove NAME                        drop NAME (its folders go at the next deploy)
#   hold NAME [REASON], unhold NAME    keep `outdated` and `update` off NAME (e.g.
#                                      after rolling it back), or let them back on
#   outdated                           pins with a newer release
#   update                             re-pin every outdated pin to its newest
#                                      release; prints "updated NAME: OLD -> NEW"
#                                      or "held back NAME", exits 1 if any was
#                                      held back
#
# `set*` take --only FOLDER,FOLDER... to install only those of the zip's
# top-level folders (many zips ship folders for other game flavors). Without
# it, re-pinning keeps the entry's current choice and a new entry gets every
# folder; folders the zip adds or drops are reported.
#
# Checks a new version must pass, or it is not pinned:
# - The zip: every entry under a top-level folder, each installed folder with a
#   .toc, no folder installed by two pins, size as CurseForge says.
# - Auctionator (entry `auctionator`): our AuctionatorNeutralHouse's
#   compatibility check (`wow-addons check`: $WOW_ADDONS_CHECK, else the one
#   this command was built with; WOW_ADDONS_CHECK= skips it).
# - QuestieDB contracts: a zip with QuestieDB records the contract range it
#   provides (questiedbContract), one with Questie the contract it needs
#   (requiresQuestiedbContract); a pin that would leave Questie without a
#   QuestieDB covering its contract is refused. `update` does QuestieDB first.
#
# A CurseForge file counts as built for Forever when its game versions include
# 1.60.*. The lock records the URL, the SRI hash, the zip's folders and the
# installed ones. WOW_ADDONS_LOCK overrides the lock file's path (for testing).

export LC_ALL=C
api="https://www.curseforge.com/api/v1/mods"
gh="https://api.github.com/repos"
ua="Mozilla/5.0"

die() { echo "wow-addon-pin: $*" >&2; exit 1; }

lock="${WOW_ADDONS_LOCK:-}"
if [[ -z "$lock" ]]; then
  top=$(git rev-parse --show-toplevel 2>/dev/null) || die "run it inside a checkout of homelab-monorepo"
  lock="$top/modules/desktop/wow/addons.json"
fi
[[ -f "$lock" ]] || die "no lock file at $lock"

# Our own addon and the data addons written at runtime; never pinned here.
reserved='^AuctionatorNeutralHouse(_Data|_BuyList)?$'

# Every file of a CurseForge project, newest first, one JSON object per line.
files() {
  local project="$1" page=0 total
  while :; do
    curl -fsS -A "$ua" "$api/$project/files?pageIndex=$page&pageSize=50&sort=dateCreated&sortDescending=true" >"$tmp/page.json" ||
      die "could not list the files of project $project"
    jq -c '.data[]' "$tmp/page.json"
    total=$(jq '.pagination.totalCount // 0' "$tmp/page.json")
    page=$((page + 1))
    (( page * 50 < total && page < 40 )) || break
  done
}

forever='any(.gameVersions[]; startswith("1.60"))'

# The first of a project's files (newest first) matching a jq condition, as
# JSON, or nothing. jq picks the first itself: `| head -1` would kill it with
# SIGPIPE, which pipefail turns into a failure.
first_file() { # PROJECT CONDITION
  files "$1" >"$tmp/files.jsonl"
  jq -cn "first(inputs | select($2))" "$tmp/files.jsonl"
}

newest_forever() { # PROJECT -> file JSON, or nothing
  first_file "$1" ".releaseType == 1 and $forever"
}

latest_tag() { # OWNER/REPO -> tag of the latest release
  local -a auth=()
  # flake-bot passes its GitHub App token: the unauthenticated limit is per
  # address, and the homelab shares one.
  [[ -z "${GITHUB_TOKEN:-}" ]] || auth=(-H "Authorization: Bearer $GITHUB_TOKEN")
  curl -fsS "${auth[@]}" -H "Accept: application/vnd.github+json" "$gh/$1/releases/latest" | jq -r .tag_name ||
    die "could not read the latest release of $1"
}

# A TOC field from a file in the zip: $1 path in the zip, $2 field name.
zip_toc_field() {
  unzip -p "$tmp/addon.zip" "$1" 2>/dev/null | tr -d '\r' | sed -n "s/^## $2: *//p" | head -1
}

# QuestieDB contract metadata of the zip at $tmp/addon.zip, as a JSON object.
contracts() {
  local max min need
  if grep -qxF QuestieDB/src/config.lua "$tmp/entries"; then
    max=$(unzip -p "$tmp/addon.zip" QuestieDB/src/config.lua | sed -n 's/^config\.contractVersion *= *\([0-9]*\).*/\1/p')
    min=$(unzip -p "$tmp/addon.zip" QuestieDB/src/config.lua | sed -n 's/^config\.minSupportedContract *= *\([0-9]*\).*/\1/p')
    [[ "$max" =~ ^[0-9]+$ && "$min" =~ ^[0-9]+$ ]] || die "could not read QuestieDB's contract range from src/config.lua"
    jq -nc --argjson min "$min" --argjson max "$max" '{ questiedbContract: [$min, $max] }'
  elif grep -qxF Questie/Questie_Forever.toc "$tmp/entries"; then
    need=$(zip_toc_field Questie/Questie_Forever.toc X-QuestieDB-Contract)
    [[ "$need" =~ ^[0-9]+$ ]] || die "Questie_Forever.toc has no X-QuestieDB-Contract"
    jq -nc --argjson n "$need" '{ requiresQuestiedbContract: $n }'
  else
    echo '{}'
  fi
}

# Would the lock, with entry $1 set to $2 (JSON), leave every Questie with a
# QuestieDB covering its contract? Dies with the reason if not.
check_contracts() {
  local msg
  msg=$(jq -r --arg n "$1" --argjson e "$2" '
    .[$n] = $e
    | [.[] | .questiedbContract | select(.)] as $have
    | [to_entries[] | select(.value.requiresQuestiedbContract)
       | . as $c
       | select(all($have[]; $c.value.requiresQuestiedbContract < .[0] or $c.value.requiresQuestiedbContract > .[1]))
       | "\($c.key) needs QuestieDB contract \($c.value.requiresQuestiedbContract); pinned QuestieDB provides \($have | map("\(.[0])-\(.[1])") | join(", ") | if . == "" then "none" else . end)"]
    | join("; ")' "$lock")
  [[ -z "$msg" ]] || die "$msg"
}

# Check the zip at $tmp/addon.zip and write the entry NAME into the lock.
# $1 NAME, $2 the entry's source fields as a JSON object; $only from --only.
record() {
  local name="$1" fields="$2" bad f owner hash missing added check entry
  local -a zipf sel

  unzip -Z1 "$tmp/addon.zip" >"$tmp/entries" || die "not a zip"
  bad=$(grep -E '^/|(^|/)\.\.(/|$)|^[^/]+$' "$tmp/entries" || true)
  [[ -z "$bad" ]] || die "entries outside a top-level folder:"$'\n'"$bad"
  mapfile -t zipf < <(cut -d/ -f1 "$tmp/entries" | sort -u)

  if [[ -n "$only" ]]; then
    mapfile -t sel < <(tr ',' '\n' <<<"$only" | sed '/^$/d' | sort -u)
  elif jq -e --arg n "$name" 'has($n)' "$lock" >/dev/null; then
    mapfile -t sel < <(jq -r --arg n "$name" '.[$n].folders[]' "$lock")
    missing=$(comm -23 <(printf '%s\n' "${sel[@]}") <(printf '%s\n' "${zipf[@]}"))
    [[ -z "$missing" ]] || die "the new zip no longer has $(paste -sd' ' <<<"$missing"); pass --only to choose its folders"
    added=$(comm -13 <(jq -r --arg n "$name" '.[$n].zipFolders[]' "$lock" | sort) <(printf '%s\n' "${zipf[@]}"))
    [[ -z "$added" ]] || echo "$name: the zip adds $(paste -sd' ' <<<"$added"), not installed (add with --only)"
  else
    sel=("${zipf[@]}")
  fi
  (( ${#sel[@]} > 0 )) || die "no folders to install"

  for f in "${sel[@]}"; do
    printf '%s\n' "${zipf[@]}" | grep -qxF "$f" || die "the zip has no folder $f (it has: ${zipf[*]})"
    grep -qE "^$f/[^/]+\.toc$" "$tmp/entries" || die "folder $f has no .toc"
    [[ ! "$f" =~ $reserved ]] || die "$f is ours, not pinned here"
    owner=$(jq -r --arg n "$name" --arg f "$f" 'to_entries[] | select(.key != $n and (.value.folders | index($f))) | .key' "$lock")
    [[ -z "$owner" ]] || die "folder $f is already installed by $owner"
  done

  check="${WOW_ADDONS_CHECK-${WOW_ADDONS_CHECK_DEFAULT:-}}"
  if [[ "$name" == auctionator && -n "$check" ]]; then
    rm -rf "$tmp/gate"
    mkdir "$tmp/gate"
    unzip -q "$tmp/addon.zip" 'Auctionator/*' -d "$tmp/gate"
    if ! "$check" check "$tmp/gate/Auctionator" >"$tmp/gate.log" 2>&1; then
      cat "$tmp/gate.log" >&2
      die "this Auctionator fails AuctionatorNeutralHouse's compatibility check; not pinned"
    fi
    echo "$name: compatibility check passed"
  fi

  hash=$(nix hash file --sri --type sha256 "$tmp/addon.zip" 2>/dev/null)
  entry=$(jq -nc --argjson fields "$fields" --argjson c "$(contracts)" --arg hash "$hash" \
    --argjson zipf "$(printf '%s\n' "${zipf[@]}" | jq -R . | jq -s .)" \
    --argjson sel "$(printf '%s\n' "${sel[@]}" | jq -R . | jq -s .)" \
    '$fields + { hash: $hash, zipFolders: $zipf, folders: $sel } + $c')
  check_contracts "$name" "$entry"

  jq --arg n "$name" --argjson e "$entry" '.[$n] = $e | to_entries | sort_by(.key) | from_entries' "$lock" >"$tmp/lock.json"
  mv "$tmp/lock.json" "$lock"
  echo "$name: installs ${sel[*]}"
}

check_name() { [[ "$1" =~ ^[a-z0-9-]+$ ]] || die "NAME may use a-z, 0-9 and - only"; }

cmd_list() {
  jq -r 'to_entries[] | [.key, .value.version,
      (if .value.project then "curseforge \(.value.project) \(.value.file)"
       elif .value.github then "github \(.value.github) \(.value.tag)" else "url" end),
      ((.value.folders|join(" ")) + (if .value.hold then "  [held: \(.value.hold)]" else "" end))] | @tsv' "$lock" |
    column -t -s $'\t' -N NAME,VERSION,SOURCE,FOLDERS
}

cmd_set() {
  local name="${1:?usage: set NAME PROJECT [FILE_ID]}" project="${2:?usage: set NAME PROJECT [FILE_ID]}" fid="${3:-}"
  local file url size fields
  check_name "$name"
  [[ "$project" =~ ^[0-9]+$ ]] || die "PROJECT is CurseForge's numeric project ID"

  if [[ -z "$fid" ]]; then
    file=$(newest_forever "$project")
    [[ -n "$file" ]] || die "project $project has no release built for Forever (game version 1.60.*)"
  else
    [[ "$fid" =~ ^[0-9]+$ ]] || die "FILE_ID is CurseForge's numeric file ID"
    file=$(first_file "$project" ".id == $fid")
    [[ -n "$file" ]] || die "project $project has no file $fid"
    jq -e "$forever" <<<"$file" >/dev/null || die "file $fid is not built for Forever (no 1.60.* game version)"
  fi
  fid=$(jq -r .id <<<"$file")
  echo "$name: $(jq -r '.fileName + " (" + .displayName + ", " + .dateCreated[0:10] + ")"' <<<"$file")"

  url=$(curl -fsSL -A "$ua" -o "$tmp/addon.zip" -w '%{url_effective}' "$api/$project/files/$fid/download") ||
    die "download failed"
  [[ "$url" == https://* ]] || die "download ended at $url"
  size=$(stat -c %s "$tmp/addon.zip")
  [[ "$size" == "$(jq -r .fileLength <<<"$file")" ]] || die "downloaded $size bytes, CurseForge says $(jq -r .fileLength <<<"$file")"

  fields=$(jq -c --arg url "$url" '{ project: .projectId, file: .id, version: .displayName, fileName: .fileName, url: $url }' <<<"$file")
  record "$name" "$fields"
}

cmd_set_github() {
  local usage="usage: set-github NAME OWNER/REPO ASSET [TAG]"
  local name="${1:?$usage}" repo="${2:?$usage}" pattern="${3:?$usage}" tag="${4:-}"
  local version asset url
  check_name "$name"
  [[ "$repo" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] || die "OWNER/REPO, e.g. Questie/QuestieDB"
  [[ "$pattern" == *"{version}"* ]] || die "ASSET must contain {version}"
  [[ -n "$tag" ]] || tag=$(latest_tag "$repo")
  version="${tag#v}"
  asset="${pattern//\{version\}/$version}"
  url="https://github.com/$repo/releases/download/$tag/$asset"
  echo "$name: $repo $tag, $asset"
  curl -fsSL -o "$tmp/addon.zip" "$url" || die "could not download $url"
  record "$name" "$(jq -nc --arg r "$repo" --arg p "$pattern" --arg t "$tag" --arg v "$version" --arg a "$asset" --arg u "$url" \
    '{ github: $r, asset: $p, tag: $t, version: $v, fileName: $a, url: $u }')"
}

cmd_set_url() {
  local name="${1:?usage: set-url NAME URL VERSION}" url="${2:?usage: set-url NAME URL VERSION}" version="${3:?usage: set-url NAME URL VERSION}"
  check_name "$name"
  [[ "$url" == https://* ]] || die "URL must be https"
  curl -fsSL -o "$tmp/addon.zip" "$url" || die "download failed"
  record "$name" "$(jq -nc --arg url "$url" --arg v "$version" '{ version: $v, fileName: ($url | split("/") | last), url: $url }')"
}

cmd_hold() {
  local name="${1:?usage: hold NAME [REASON]}" reason="${2:-held by hand}"
  jq -e --arg n "$name" 'has($n)' "$lock" >/dev/null || die "$name is not pinned"
  jq --arg n "$name" --arg r "$reason" '.[$n].hold = $r' "$lock" >"$tmp/lock.json"
  mv "$tmp/lock.json" "$lock"
  echo "holding $name at $(jq -r --arg n "$name" '.[$n].version' "$lock"): $reason"
}

cmd_unhold() {
  local name="${1:?usage: unhold NAME}"
  jq -e --arg n "$name" 'has($n)' "$lock" >/dev/null || die "$name is not pinned"
  jq --arg n "$name" 'del(.[$n].hold)' "$lock" >"$tmp/lock.json"
  mv "$tmp/lock.json" "$lock"
  echo "$name is updated again"
}

cmd_remove() {
  local name="${1:?usage: remove NAME}"
  jq -e --arg n "$name" 'has($n)' "$lock" >/dev/null || die "$name is not pinned"
  jq --arg n "$name" 'del(.[$n])' "$lock" >"$tmp/lock.json"
  mv "$tmp/lock.json" "$lock"
  echo "removed $name"
}

# Each pin with a newer release, providers of QuestieDB contracts first:
# NAME, the `set*` arguments for the newest release (tab-separated), and its
# version, one per line. URL pins are reported on stderr.
newer() {
  local name kind a b c newest tag
  while IFS=$'\t' read -r name kind a b c; do
    case "$kind" in
    curseforge)
      newest=$(newest_forever "$a")
      [[ -n "$newest" && "$(jq -r .id <<<"$newest")" != "$b" ]] || continue
      printf '%s\tset\t%s\t%s\t%s\n' "$name" "$a" "$(jq -r .id <<<"$newest")" "$(jq -r .displayName <<<"$newest")"
      ;;
    github)
      tag=$(latest_tag "$a")
      [[ "$tag" != "$c" ]] || continue
      printf '%s\tset-github\t%s\t%s\t%s\t%s\n' "$name" "$a" "$b" "$tag" "${tag#v}"
      ;;
    held)
      echo "$name: held ($a); not updated (unhold $name to update it again)" >&2
      ;;
    *)
      echo "$name: pinned by URL; check its releases by hand" >&2
      ;;
    esac
  done < <(jq -r 'to_entries | sort_by(if .value.questiedbContract then 0 else 1 end, .key)[]
      | [.key] + (if .value.hold then ["held", .value.hold, "", ""]
                  elif .value.project then ["curseforge", (.value.project|tostring), (.value.file|tostring), ""]
                  elif .value.github then ["github", .value.github, .value.asset, .value.tag]
                  else ["url", "", "", ""] end) | @tsv' "$lock")
}

cmd_outdated() {
  local name cmd args any=0
  while IFS=$'\t' read -r name cmd args; do
    any=1
    printf '%s\t%s -> %s\n' "$name" "$(jq -r --arg n "$name" '.[$n].version' "$lock")" "${args##*$'\t'}"
  done < <(newer)
  [[ $any == 1 ]] || echo "every pin is on its newest release"
}

cmd_update() {
  local line name cmd old held=0
  local -a f
  newer >"$tmp/newer"
  while IFS= read -r line; do
    IFS=$'\t' read -r -a f <<<"$line"
    name="${f[0]}" cmd="${f[1]}"
    old=$(jq -r --arg n "$name" '.[$n].version' "$lock")
    # A separate run per addon, so one that fails leaves the others' pins.
    # The last field is the version, not an argument.
    if WOW_ADDONS_LOCK="$lock" bash "$0" "$cmd" "$name" "${f[@]:2:${#f[@]}-3}" >"$tmp/set.log" 2>&1; then
      echo "updated $name: $old -> $(jq -r --arg n "$name" '.[$n].version' "$lock")"
      grep 'the zip adds' "$tmp/set.log" | sed 's/^/  /' || true
    else
      held=1
      echo "held back $name at $old (newest: ${f[-1]}):"
      sed 's/^/  /' "$tmp/set.log"
    fi
  done <"$tmp/newer"
  return "$held"
}

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

only=""
args=()
while (( $# )); do
  case "$1" in
  --only) only="${2:?--only needs FOLDER,FOLDER...}"; shift 2 ;;
  --only=*) only="${1#--only=}"; shift ;;
  *) args+=("$1"); shift ;;
  esac
done
set -- "${args[@]}"

case "${1:-}" in
list) cmd_list ;;
set) shift; cmd_set "$@" ;;
set-github) shift; cmd_set_github "$@" ;;
set-url) shift; cmd_set_url "$@" ;;
remove) shift; cmd_remove "$@" ;;
hold) shift; cmd_hold "$@" ;;
unhold) shift; cmd_unhold "$@" ;;
outdated) cmd_outdated ;;
update) cmd_update ;;
*) die "usage: wow-addon-pin list | set NAME PROJECT [FILE_ID] | set-github NAME OWNER/REPO ASSET [TAG] | set-url NAME URL VERSION | remove NAME | hold NAME [REASON] | unhold NAME | outdated | update  [--only FOLDER,...]" ;;
esac
