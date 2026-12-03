# wow-addon-pin: edit modules/desktop/wow/addons.json, the lock of the WoW
# Forever addons that home-manager installs on talos
# (modules/desktop/wow/addons.nix). Run it from a checkout of the repo, then
# commit and deploy talos.
#
#   list                            the pinned addons
#   set NAME PROJECT [FILE_ID]      pin NAME to a file of CurseForge project
#                                   PROJECT: FILE_ID, or the newest release
#                                   built for Forever
#   set-url NAME URL VERSION        pin NAME to a zip at URL (an addon that is
#                                   not on CurseForge, e.g. a GitHub release)
#   remove NAME                     drop NAME (its folders go at the next deploy)
#   outdated                        CurseForge pins with a newer Forever release
#
# `set` and `set-url` take --only FOLDER,FOLDER... to install only those of the
# zip's top-level folders (many zips ship folders for other game flavors).
# Without it, re-pinning keeps the entry's current choice and a new entry gets
# every folder; folders the zip adds or drops are reported.
#
# A file counts as built for Forever when its game versions include 1.60.*.
# The zip is downloaded and checked: its size against CurseForge's record, that
# every entry sits under a top-level folder, and that each installed folder has
# a .toc. The lock records the URL, the SRI hash, the zip's folders and the
# installed ones. WOW_ADDONS_LOCK overrides the lock file's path (for testing).

export LC_ALL=C
api="https://www.curseforge.com/api/v1/mods"
ua="Mozilla/5.0"

die() { echo "wow-addon-pin: $*" >&2; exit 1; }

lock="${WOW_ADDONS_LOCK:-}"
if [[ -z "$lock" ]]; then
  top=$(git rev-parse --show-toplevel 2>/dev/null) || die "run it inside the homelab-monorepo checkout"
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

# Check the zip at $tmp/addon.zip and write the entry NAME into the lock.
# $1 NAME, $2 the entry's source fields as a JSON object; $only from --only.
record() {
  local name="$1" fields="$2" bad f owner hash missing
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
  hash=$(nix hash file --sri --type sha256 "$tmp/addon.zip" 2>/dev/null)

  jq --arg n "$name" --argjson fields "$fields" --arg hash "$hash" \
    --argjson zipf "$(printf '%s\n' "${zipf[@]}" | jq -R . | jq -s .)" \
    --argjson sel "$(printf '%s\n' "${sel[@]}" | jq -R . | jq -s .)" '
      .[$n] = ($fields + { hash: $hash, zipFolders: $zipf, folders: $sel })
      | to_entries | sort_by(.key) | from_entries' "$lock" >"$tmp/lock.json"
  mv "$tmp/lock.json" "$lock"
  echo "$name: installs ${sel[*]}"
}

check_name() { [[ "$1" =~ ^[a-z0-9-]+$ ]] || die "NAME may use a-z, 0-9 and - only"; }

cmd_list() {
  jq -r 'to_entries[] | [.key, .value.version, (if .value.project then "curseforge \(.value.project) \(.value.file)" else "url" end), (.value.folders|join(" "))] | @tsv' "$lock" |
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

cmd_set_url() {
  local name="${1:?usage: set-url NAME URL VERSION}" url="${2:?usage: set-url NAME URL VERSION}" version="${3:?usage: set-url NAME URL VERSION}"
  check_name "$name"
  [[ "$url" == https://* ]] || die "URL must be https"
  curl -fsSL -o "$tmp/addon.zip" "$url" || die "download failed"
  record "$name" "$(jq -nc --arg url "$url" --arg v "$version" '{ version: $v, fileName: ($url | split("/") | last), url: $url }')"
}

cmd_remove() {
  local name="${1:?usage: remove NAME}"
  jq -e --arg n "$name" 'has($n)' "$lock" >/dev/null || die "$name is not pinned"
  jq --arg n "$name" 'del(.[$n])' "$lock" >"$tmp/lock.json"
  mv "$tmp/lock.json" "$lock"
  echo "removed $name"
}

cmd_outdated() {
  local name project fid newest any=0
  while IFS=$'\t' read -r name project fid; do
    if [[ -z "$project" ]]; then
      echo "$name: pinned by URL ($(jq -r --arg n "$name" '.[$n].url' "$lock")); check its releases by hand"
      continue
    fi
    newest=$(newest_forever "$project")
    [[ -n "$newest" && "$(jq -r .id <<<"$newest")" != "$fid" ]] || continue
    any=1
    printf '%s\t%s -> %s\t(set %s %s)\n' "$name" "$(jq -r --arg n "$name" '.[$n].version' "$lock")" \
      "$(jq -r '.displayName + " " + .dateCreated[0:10]' <<<"$newest")" "$name" "$project"
  done < <(jq -r 'to_entries[] | [.key, (.value.project // ""), (.value.file // "")] | @tsv' "$lock")
  [[ $any == 1 ]] || echo "every CurseForge pin is on its newest Forever release"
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
set-url) shift; cmd_set_url "$@" ;;
remove) shift; cmd_remove "$@" ;;
outdated) cmd_outdated ;;
*) die "usage: wow-addon-pin list | set NAME PROJECT [FILE_ID] | set-url NAME URL VERSION | remove NAME | outdated  [--only FOLDER,...]" ;;
esac
