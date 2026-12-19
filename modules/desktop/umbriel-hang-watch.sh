# Body of the umbriel-hang-watch service (modules/desktop/umbriel-hang-watch.nix).
# writeShellApplication adds the shebang and `set -euo pipefail`.
set +e

OUT=${STATE_DIRECTORY:-/var/lib/umbriel-hang-watch}
FD_LIMIT=500       # Umbriel normally holds about 200 fds
TOPLEVEL_LIMIT=500 # top-level X windows; normally about 70, floods reach tens of thousands
PROP_LIMIT=300     # "Failed to get window property" in 10 s; quiet minutes have under 50
LAG_LIMIT_MS=1000  # libinput "lagging behind"; normal peaks are under 100 ms
mkdir -p "$OUT/baseline"

# Oldest match: "umbriel subscribe windows" (kanata-gamescope-layer) shares the name and starts later.
umbriel_pid() { pgrep -o -x .umbriel-wrappe; }

umbriel_journal() {
  journalctl _SYSTEMD_USER_UNIT=umbriel.service --no-pager -q --since "$1"
}

# "<failed property reads> <max input lag ms>" over the last 10 s. wlroots folds
# repeats into "last message repeated N times", so those counts are added back.
flood_signals() {
  umbriel_journal -10s 2>/dev/null | awk '
    /last message repeated/ {
      if (prev ~ /Failed to get window property/) { match($0, /repeated [0-9]+/); n += substr($0, RSTART + 9, RLENGTH - 9) }
      next
    }
    /Failed to get window property/ { n++ }
    /lagging behind by [0-9]+ms/ { match($0, /by [0-9]+ms/); ms = substr($0, RSTART + 3, RLENGTH - 5) + 0; if (ms > lag) lag = ms }
    { prev = $0 }
    END { print n + 0, lag + 0 }'
}

# "<res_base> <pid>" for every X client.
client_bases() {
  timeout 15 xrestop -b -m 1 2>/dev/null | awk '
    /^[0-9]+ - / { match($0, /PID:[ ]*[0-9-]+/); pid = substr($0, RSTART + 4, RLENGTH - 4); gsub(/ /, "", pid) }
    /res_base/ { print $3, pid }'
}

# One line per X client, most windows first: windows, pixmaps, resource base, pid, command.
xclients() {
  timeout 15 xrestop -b -m 1 2>&1 | awk '
    /^[0-9]+ - / {
      if (pid != "") print win, pix, base, pid
      match($0, /PID:[ ]*[0-9-]+/); pid = substr($0, RSTART + 4, RLENGTH - 4); gsub(/ /, "", pid)
      win = pix = 0; base = ""
    }
    /res_base/ { base = $3 }
    /windows/ { win = $3 }
    /^\tpixmaps/ { pix = $3 }
    END { if (pid != "") print win, pix, base, pid }' |
    sort -rn | while read -r w p b pid; do
      printf '%7s win %7s pix  base %-10s pid %-8s %s\n' "$w" "$p" "$b" "$pid" "$(cat "/proc/$pid/comm" 2>/dev/null || echo '?')"
    done
}

# Number of top-level X windows (children of the root).
toplevel_count() {
  timeout 5 xwininfo -root -children 2>/dev/null | grep -cE '^ +0x'
}

# Top-level X windows grouped by the client that created them, most first:
# "<windows> win  base <base> pid <pid> <comm>". A window id's high bits
# (id & 0xffe00000) are its client's resource base; 0x200000 is Umbriel's own
# XWM connection.
window_owners() {
  local t n base pid
  t=$(mktemp -d)
  timeout 20 xwininfo -root -children 2>/dev/null | grep -oE '^ +0x[0-9a-f]+' > "$t/wins"
  echo "toplevels: $(wc -l < "$t/wins")"
  awk '{ printf "0x%x\n", and(strtonum($1), 0xffe00000) }' "$t/wins" | sort | uniq -c | sort -rn | head -10 > "$t/owners"
  client_bases > "$t/bases"
  while read -r n base; do
    pid=$(awk -v b="$base" '$1 == b { print $2; exit }' "$t/bases")
    printf '%7s win  base %-10s pid %-8s %s\n' "$n" "$base" "${pid:-?}" "$(cat "/proc/${pid:-0}/comm" 2>/dev/null || echo '?')"
  done < "$t/owners"
  rm -rf "$t"
}

# Property changes per top-level window over 5 s, busiest first:
# "<changes> <window> pid=<pid> <comm> name=<title> props: <property>x<count> ...".
# Windows of base 0x200000 belong to Umbriel's own XWM connection (selection transfers among them).
propscan() {
  local t w s a n base pid props name
  t=$(mktemp -d)
  client_bases > "$t/bases"
  local wins
  wins=$(timeout 10 xwininfo -root -children 2>/dev/null | grep -oE '^ +0x[0-9a-f]+' | tr -d ' ')
  # Two xprop processes per window would fork tens of thousands during a flood.
  if [ "$(echo "$wins" | wc -w)" -gt "$TOPLEVEL_LIMIT" ]; then
    echo "toplevels: $(echo "$wins" | wc -w) (over $TOPLEVEL_LIMIT, property scan skipped)"
    rm -rf "$t"
    return
  fi
  for w in $wins; do
    (
      timeout 3 xprop -id "$w" > "$t/$w.static" 2>/dev/null
      timeout 5 xprop -spy -id "$w" > "$t/$w.spy" 2>/dev/null
    ) &
  done
  wait
  echo "toplevels: $(echo "$wins" | wc -w)"
  for w in $wins; do
    s=$(wc -l < "$t/$w.static")
    a=$(wc -l < "$t/$w.spy")
    n=$((a - s))
    [ "$n" -gt 10 ] || continue
    base=$(printf '0x%x' $((w & 0xffe00000)))
    pid=$(awk -v b="$base" '$1 == b { print $2; exit }' "$t/bases")
    props=$(tail -n +"$((s + 1))" "$t/$w.spy" | grep -oE '^[A-Za-z_]+' | sort | uniq -c | sort -rn | head -6 | awk '{ printf "%sx%s ", $2, $1 }')
    name=$(grep -m1 -E '^(_NET_WM_NAME|WM_NAME)' "$t/$w.static" | cut -d= -f2- | cut -c1-60)
    echo "$n $w pid=${pid:-?} $(cat "/proc/${pid:-0}/comm" 2>/dev/null || echo '?') name=$name props: $props"
  done | sort -rn | head -12
  rm -rf "$t"
}

pipes_by_proc() {
  for p in /proc/[0-9]*; do
    n=$(find "$p/fd" -maxdepth 1 -lname 'pipe:*' 2>/dev/null | wc -l)
    if [ "$n" -gt 100 ]; then
      echo "$n ${p#/proc/} $(cat "$p/comm" 2>/dev/null)"
    fi
  done | sort -rn | head -15
}

capture() {
  local pid=$1 reason=$2 dir i s culprit
  dir=$OUT/$(date +%Y%m%d-%H%M%S)
  mkdir -p "$dir"
  echo "$reason" > "$dir/reason"
  cp -r "$OUT/baseline" "$dir/baseline-before"
  # The flood's windows live only seconds, so their owners are recorded first.
  { echo "=== $(date +%T)"; window_owners; } > "$dir/window-owners.log" 2>&1
  # Every ~15 s for about 3 minutes: who owns the top-level windows, which
  # windows change which properties, and X client sizes.
  for i in $(seq 0 12); do
    if [ "$i" -gt 0 ]; then
      { echo "=== $(date +%T)"; window_owners; } >> "$dir/window-owners.log" 2>&1
    fi
    { echo "=== $(date +%T) $(flood_signals | awk '{ print "failed-prop/10s=" $1, "max-lag-ms=" $2 }')"; propscan; } >> "$dir/properties.log" 2>&1
    {
      echo "=== $(date +%T) umbriel fds: $(find "/proc/$pid/fd" -maxdepth 1 2>/dev/null | wc -l)"
      grep -E 'State|VmRSS' "/proc/$pid/status"
      xclients
    } >> "$dir/xclients.log" 2>&1
    if [ "$i" -eq 0 ]; then
      # Stacks of the process owning the most top-level windows (else the one changing
      # properties fastest) show which call, the app's or Wine's, makes them.
      culprit=$(awk -v u="$pid" '$2 == "win" && $6 ~ /^[0-9]+$/ && $6 != u { print $6; exit }' "$dir/window-owners.log")
      [ -n "$culprit" ] && [ "$culprit" != "$pid" ] || culprit=$(awk '/^toplevels/ { getline; if (match($0, /pid=[0-9]+/)) print substr($0, RSTART + 4, RLENGTH - 4); exit }' "$dir/properties.log")
      if [ -n "$culprit" ] && [ "$culprit" != "$pid" ]; then
        echo "culprit pid $culprit $(cat "/proc/$culprit/comm" 2>/dev/null)" > "$dir/culprit-stacks.txt"
        for s in 1 2 3; do
          echo "=== sample $s" >> "$dir/culprit-stacks.txt"
          timeout 30 gdb -p "$culprit" -batch -ex 'thread apply all bt 15' 2>&1 | grep -E '^(#|Thread)' >> "$dir/culprit-stacks.txt"
          sleep 0.5
        done
      fi
      find "/proc/$pid/fd" -mindepth 1 -maxdepth 1 -printf '%l\n' 2>/dev/null |
        sed -E 's/[0-9]+/N/g' | sort | uniq -c | sort -rn | head > "$dir/umbriel-fds.txt"
      pipes_by_proc > "$dir/pipes-by-proc.txt"
      timeout 15 xlsclients -l > "$dir/xlsclients.txt" 2>&1
      timeout 20 xwininfo -root -children > "$dir/root-children.txt" 2>&1
      ps -eo pid,ppid,stat,pcpu,pmem,etime,wchan:25,args --sort=-pcpu | cut -c1-250 | head -60 > "$dir/ps.txt"
      for s in 1 2 3; do
        timeout 20 gdb -p "$pid" -batch -ex 'bt 30' 2>&1 | grep -E '^#' > "$dir/umbriel-stack-$s.txt"
        sleep 0.5
      done
      umbriel_journal -15min > "$dir/umbriel-journal-before.txt" 2>&1
    fi
    sleep 5
  done
  umbriel_journal -20min > "$dir/umbriel-journal-after.txt" 2>&1
  echo "captured to $dir"
}

last_capture=0
tick=0
while true; do
  pid=$(umbriel_pid)
  if [ -n "$pid" ]; then
    fds=$(find "/proc/$pid/fd" -maxdepth 1 2>/dev/null | wc -l)
    top=$(toplevel_count)
    read -r props lag < <(flood_signals)
    now=$(date +%s)
    if { [ "$fds" -gt "$FD_LIMIT" ] || [ "${top:-0}" -gt "$TOPLEVEL_LIMIT" ] ||
      [ "${props:-0}" -gt "$PROP_LIMIT" ] || [ "${lag:-0}" -gt "$LAG_LIMIT_MS" ]; } &&
      [ $((now - last_capture)) -gt 600 ]; then
      last_capture=$now
      capture "$pid" "$(date) fds=$fds toplevels=$top failed-prop/10s=$props max-lag-ms=$lag"
    fi
    # A baseline every 60 s, the last 10 kept, shows what grew before the trigger.
    if [ $((tick % 30)) -eq 0 ]; then
      {
        echo "=== $(date +%T) umbriel fds: $fds toplevels: $top failed-prop/10s: $props max-lag-ms: $lag"
        echo "--- top-level window owners"
        window_owners
        echo "--- property changes over 5 s"
        propscan
        echo "--- X clients"
        xclients
      } > "$OUT/baseline/$(date +%H%M%S).txt" 2>&1
      find "$OUT/baseline" -type f -printf '%T@ %p\n' | sort -rn | tail -n +11 | cut -d' ' -f2- | xargs -r rm -f
    fi
  fi
  tick=$((tick + 1))
  sleep 2
done
