# Bash completion for pi-box: its commands, box names (from `pi-box ls
# --names`, which asks the gateway) for the commands that take one, and
# `new`'s --model (from `pi-box models`), --browser and directory. Installed
# by agents/outputs.nix in share/bash-completion/completions, where
# bash-completion loads it on first use.

_pi_box_names() {
  mapfile -t COMPREPLY < <(compgen -W "$(pi-box ls --names 2>/dev/null)" -- "$1")
}

_pi_box() {
  local cur=${COMP_WORDS[COMP_CWORD]}
  local commands="new open shell pull ls models stop start rm browser help"

  if [ "$COMP_CWORD" -eq 1 ]; then
    mapfile -t COMPREPLY < <(compgen -W "$commands" -- "$cur")
    return
  fi

  case "${COMP_WORDS[1]}" in
    open | shell | pull | stop | start | rm)
      [ "$COMP_CWORD" -eq 2 ] && _pi_box_names "$cur"
      ;;
    browser)
      if [ "$COMP_CWORD" -eq 2 ]; then
        mapfile -t COMPREPLY < <(compgen -W "on off" -- "$cur")
      elif [ "$COMP_CWORD" -eq 3 ]; then
        _pi_box_names "$cur"
      fi
      ;;
    new)
      # --model MODEL and --browser, in either order, then the name (new, so
      # nothing to offer), then a directory.
      local i=2 name_at
      while :; do
        case "${COMP_WORDS[i]-}" in
          --model) i=$((i + 2)) ;;
          --browser | --model=*) i=$((i + 1)) ;;
          *) break ;;
        esac
      done
      name_at=$i
      if [ "${COMP_WORDS[COMP_CWORD - 1]}" = --model ]; then
        mapfile -t COMPREPLY < <(compgen -W "$(pi-box models 2>/dev/null)" -- "$cur")
      elif [ "$COMP_CWORD" -le "$name_at" ] && [[ $cur == -* ]]; then
        mapfile -t COMPREPLY < <(compgen -W "--model --browser" -- "$cur")
      elif [ "$COMP_CWORD" -eq $((name_at + 1)) ]; then
        compopt -o filenames
        mapfile -t COMPREPLY < <(compgen -d -- "$cur")
      fi
      ;;
    ls)
      if [ "$COMP_CWORD" -eq 2 ]; then
        mapfile -t COMPREPLY < <(compgen -W "--names" -- "$cur")
      fi
      ;;
  esac
}

complete -F _pi_box pi-box
