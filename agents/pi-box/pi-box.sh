# pi-box: interactive pi sessions in OpenShell sandboxes on the k3s gateway,
# away from this machine's keys. Packaged by agents/outputs.nix, which sets
# PI_BOX_IMAGE (the image's registry reference), PI_BOX_IMAGE_ARCHIVE (the
# image to push when the registry lacks it) and PI_BOX_POLICY (the sandbox
# policy as JSON), and puts openshell, pi-box-create, skopeo, git and tar on
# PATH.
# See agents/README.md, "pi-box".

workspace=agents
providers=(litellm alpine-packages)

usage() {
  cat >&2 <<'EOF'
usage: pi-box <command> [args]

  new NAME [DIR]   make a box, copy DIR (default .) into /sandbox/work and
                   open pi there. A git repository is copied as its committed
                   history (a clone), anything else as plain files.
  open NAME [ARGS] run pi in the box's /sandbox/work (ARGS go to pi)
  shell NAME       a shell in the box
  pull NAME        fetch the box's branches into this repository, as
                   refs/remotes/pi-box/NAME/*
  ls [--names]     list boxes (--names: only their names, one per line)
  stop NAME        stop a box, keeping /sandbox (apk installs are lost)
  start NAME       start a stopped box
  rm NAME          delete a box and its volume
EOF
  exit 2
}

os() { openshell --workspace "$workspace" "$@"; }

ensure_image() {
  if ! skopeo inspect --raw "docker://$PI_BOX_IMAGE" >/dev/null 2>&1; then
    echo "pi-box: pushing $PI_BOX_IMAGE" >&2
    skopeo copy --quiet "docker-archive:$PI_BOX_IMAGE_ARCHIVE" "docker://$PI_BOX_IMAGE"
  fi
}

cmd_open() {
  local name=$1
  shift
  os sandbox exec --tty --workdir /sandbox/work "$name" -- pi "$@"
}

cmd_new() {
  local name=$1 dir=${2:-.}
  [ -d "$dir" ] || { echo "pi-box: $dir is not a directory" >&2; exit 1; }
  ensure_image
  local args=(-workspace "$workspace" -image "$PI_BOX_IMAGE" -policy "$PI_BOX_POLICY")
  for p in "${providers[@]}"; do args+=(-provider "$p"); done
  pi-box-create "${args[@]}" "$name"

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
  new) [ $# -ge 1 ] && [ $# -le 2 ] || usage; cmd_new "$@" ;;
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
  stop | start) [ $# -eq 1 ] || usage; os sandbox "$command" "$1" ;;
  rm) [ $# -eq 1 ] || usage; os sandbox delete "$1" ;;
  -h | --help | help) usage ;;
  *) usage ;;
esac
