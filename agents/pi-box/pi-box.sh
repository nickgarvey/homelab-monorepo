# pi-box: interactive pi sessions in OpenShell sandboxes on the k3s gateway,
# away from this machine's keys. Packaged by agents/outputs.nix, which sets
# PI_BOX_IMAGE (the image's registry reference), PI_BOX_IMAGE_ARCHIVE (the
# image to push when the registry lacks it), PI_BOX_POLICY (the sandbox policy
# as JSON), PI_BOX_MODELS (every model a box may be given, as pi's models.json),
# PI_BOX_SETTINGS (pi's settings.json, without a model) and PI_BOX_NODE (the
# node the image's pi runs under, as the sandbox sees it), and puts
# openshell, pi-box-create, skopeo, git, tar and jq on PATH.
# See agents/README.md, "pi-box".

workspace=agents
providers=(litellm alpine-packages)

usage() {
  cat >&2 <<'EOF'
usage: pi-box <command> [args]

  new --model MODEL [--browser] NAME [DIR]
                   make a box for MODEL, copy DIR (default .) into
                   /sandbox/work and open pi there. The box's pi knows only
                   MODEL, for the box's whole life. A git repository is copied
                   as its committed history (a clone), anything else as plain
                   files.
                   --browser: as `browser on` (below), from the start.
  open NAME [ARGS] run pi in the box's /sandbox/work (ARGS go to pi, except
                   --model, --models and --provider: the box keeps its model)
  shell NAME       a shell in the box
  pull NAME        fetch the box's branches into this repository, as
                   refs/remotes/pi-box/NAME/*
  ls [--names]     list boxes (--names: only their names, one per line)
  models           the models a box may be given, one per line
  stop NAME        stop a box, keeping /sandbox (apk installs are lost)
  start NAME       start a stopped box
  rm NAME          delete a box and its volume
  browser on|off NAME
                   give the box's pi the browser-sessions MCP, or take it
                   away. Each browser session it starts is a Linode, billed
                   while it lasts.
EOF
  echo "  MODEL is one of: $(model_ids | tr '\n' ' ')" >&2
  exit 2
}

os() { openshell --workspace "$workspace" "$@"; }

model_ids() { jq -r '.providers.litellm.models[].id' "$PI_BOX_MODELS"; }

# write_model BOX MODEL: the box's models.json lists only MODEL, and its
# settings.json makes it the default, so pi in the box has no other model to
# pick. (The litellm key would allow the others: this is pi's config only.)
write_model() {
  local models settings
  models=$(jq --arg m "$2" '.providers.litellm.models |= map(select(.id == $m))' "$PI_BOX_MODELS")
  settings=$(jq --arg m "$2" '.defaultModel = $m' "$PI_BOX_SETTINGS")
  # $1 and $2 inside the quotes are the box's sh's, the JSON passed after them.
  # shellcheck disable=SC2016
  os sandbox exec --no-tty "$1" -- sh -c \
    'printf "%s\n" "$1" > /sandbox/.pi/agent/models.json && printf "%s\n" "$2" > /sandbox/.pi/agent/settings.json' \
    sh "$models" "$settings"
}

# check_profiles PROVIDER...: refuse when a provider's profile on the gateway
# does not let this image's node out: the profiles follow nixpkgs only when
# agents-apply runs, the image whenever this workstation is rebuilt, and pi
# would otherwise get EACCES on every call.
check_profiles() {
  local p
  for p in "$@"; do
    if ! os provider profile export "$p" -o json | jq -e --arg node "$PI_BOX_NODE" 'any(.binaries[]?; . == $node)' >/dev/null; then
      echo "pi-box: the gateway's $p profile does not let this pi-box's node ($PI_BOX_NODE) out; publish the profiles of this workstation's revision with 'nix run .#agents-apply'" >&2
      exit 1
    fi
  done
}

ensure_image() {
  if ! skopeo inspect --raw "docker://$PI_BOX_IMAGE" >/dev/null 2>&1; then
    echo "pi-box: pushing $PI_BOX_IMAGE" >&2
    skopeo copy --quiet "docker-archive:$PI_BOX_IMAGE_ARCHIVE" "docker://$PI_BOX_IMAGE"
  fi
}

# The browser MCP in pi's mcp.json: the URL only, since the supervisor adds
# the token (provider browser-mcp). Deferred, as on the workstations
# (modules/llms/pi.nix), so its tools enter the context only when loaded.
browser_mcp_json='{"mcpServers":{"browser":{"url":"https://mcp.home.garvey.sh/browser/mcp","description":"Disposable Chromium browsers whose traffic exits the internet from a Linode in a region you pick: start_session, Playwright and computer-use tools, end_session.","exposure":"deferred","timeout":120}}}'

write_mcp_json() {
  # $1 inside the quotes is the box's sh's, the JSON passed after it.
  # shellcheck disable=SC2016
  os sandbox exec --no-tty "$1" -- sh -c 'printf "%s\n" "$1" > /sandbox/.pi/agent/mcp.json' sh "$browser_mcp_json"
}

cmd_browser() {
  local state=$1 name=$2
  case "$state" in
    on)
      check_profiles browser-mcp
      os sandbox provider attach --wait "$name" browser-mcp
      write_mcp_json "$name"
      ;;
    off)
      os sandbox exec --no-tty "$name" -- rm -f /sandbox/.pi/agent/mcp.json
      os sandbox provider detach "$name" browser-mcp
      ;;
    *) usage ;;
  esac
}

cmd_open() {
  local name=$1 arg
  shift
  # A box keeps the model `new` gave it: pi would take any other one named
  # here, warning only, and the litellm key would allow it.
  for arg in "$@"; do
    case "$arg" in
      --model | --model=* | --models | --models=* | --provider | --provider=*)
        echo "pi-box: a box keeps the model it was made with; $arg is refused" >&2
        exit 2
        ;;
    esac
  done
  os sandbox exec --tty --workdir /sandbox/work "$name" -- pi "$@"
}

cmd_new() {
  local browser='' model=''
  while [ $# -gt 0 ]; do
    case "$1" in
      --browser) browser=1; shift ;;
      --model) [ $# -ge 2 ] || usage; model=$2; shift 2 ;;
      --model=*) model=${1#--model=}; shift ;;
      -*) usage ;;
      *) break ;;
    esac
  done
  [ -n "$model" ] || { echo "pi-box: new needs --model MODEL" >&2; usage; }
  model_ids | grep -qxF -- "$model" || { echo "pi-box: no model $model" >&2; usage; }
  [ $# -ge 1 ] && [ $# -le 2 ] || usage
  local name=$1 dir=${2:-.}
  [ -d "$dir" ] || { echo "pi-box: $dir is not a directory" >&2; exit 1; }
  check_profiles litellm ${browser:+browser-mcp}
  ensure_image
  local args=(-workspace "$workspace" -image "$PI_BOX_IMAGE" -policy "$PI_BOX_POLICY")
  for p in "${providers[@]}"; do args+=(-provider "$p"); done
  [ -z "$browser" ] || args+=(-provider browser-mcp)
  pi-box-create "${args[@]}" "$name"
  write_model "$name" "$model"

  # Each way uploads one file: `sandbox upload` of a directory would nest it
  # under its own name inside /sandbox/work.
  local tmp
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' RETURN
  if git -C "$dir" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    if [ -n "$(git -C "$dir" status --porcelain)" ]; then
      echo "pi-box: $dir has uncommitted changes; the box gets only committed history" >&2
    fi
    git -C "$dir" bundle create --quiet "$tmp/repo.bundle" --all
    os sandbox upload --no-git-ignore "$name" "$tmp/repo.bundle" /tmp/repo.bundle
    os sandbox exec --no-tty "$name" -- sh -c \
      'git clone --quiet /tmp/repo.bundle /sandbox/work && git -C /sandbox/work remote remove origin && rm /tmp/repo.bundle'
  else
    tar -C "$dir" -cf "$tmp/work.tar" .
    os sandbox upload --no-git-ignore "$name" "$tmp/work.tar" /tmp/work.tar
    os sandbox exec --no-tty "$name" -- sh -c \
      'tar -xf /tmp/work.tar -C /sandbox/work && rm /tmp/work.tar'
  fi
  [ -z "$browser" ] || write_mcp_json "$name"
  cmd_open "$name"
}

cmd_pull() {
  local name=$1
  git rev-parse --git-dir >/dev/null || exit 1
  local tmp
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' RETURN
  os sandbox exec --no-tty "$name" -- git -C /sandbox/work bundle create --quiet /sandbox/.pull.bundle --all
  # Downloads come only from under /sandbox.
  os sandbox download "$name" /sandbox/.pull.bundle "$tmp/"
  git fetch "$tmp/.pull.bundle" "+refs/heads/*:refs/remotes/pi-box/$name/*"
  os sandbox exec --no-tty "$name" -- rm -f /sandbox/.pull.bundle
  git for-each-ref --format='%(refname:short) %(objectname:short) %(subject)' "refs/remotes/pi-box/$name/"
}

[ $# -ge 1 ] || usage
command=$1
shift
case "$command" in
  new) cmd_new "$@" ;;
  open) [ $# -ge 1 ] || usage; cmd_open "$@" ;;
  shell) [ $# -eq 1 ] || usage; os sandbox exec --tty --workdir /sandbox/work "$1" -- bash ;;
  pull) [ $# -eq 1 ] || usage; cmd_pull "$1" ;;
  ls)
    case "$*" in
      "") os sandbox list --selector managed-by=pi-box ;;
      --names) os sandbox list --selector managed-by=pi-box --names ;;
      *) usage ;;
    esac
    ;;
  models) [ $# -eq 0 ] || usage; model_ids ;;
  stop | start) [ $# -eq 1 ] || usage; os sandbox "$command" "$1" ;;
  rm) [ $# -eq 1 ] || usage; os sandbox delete "$1" ;;
  browser) [ $# -eq 2 ] || usage; cmd_browser "$1" "$2" ;;
  -h | --help | help) usage ;;
  *) usage ;;
esac
