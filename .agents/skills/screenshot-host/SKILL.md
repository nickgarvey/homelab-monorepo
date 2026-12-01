---
name: screenshot-host
description: Capture a screenshot of a running Umbriel workstation session (dovahkiin, talos) over SSH, and launch or drive GUI apps in that session — including clicking, typing, and pressing keys via dotool. Use when asked to screenshot a host, see what is on screen, confirm a graphical app actually loaded, or reproduce a GUI bug end to end.
---

# Screenshotting an Umbriel workstation

`dovahkiin` and `talos` run the Umbriel compositor with the noctalia shell
(`modules/desktop/umbriel.nix`). This skill was rewritten for Umbriel from the
niri version before it had been run against a live Umbriel session; if a
command here does not behave as described, fix this file.

## Reaching the session

Umbriel's IPC socket is `$XDG_RUNTIME_DIR/umbriel-<WAYLAND_DISPLAY>.sock`. Glob
it, and derive `WAYLAND_DISPLAY` from it, rather than hardcoding either:

```bash
ssh dovahkiin 'export XDG_RUNTIME_DIR=/run/user/1000
  export UMBRIEL_SOCKET=$(ls $XDG_RUNTIME_DIR/umbriel-*.sock | head -1)
  export WAYLAND_DISPLAY=$(basename "$UMBRIEL_SOCKET" .sock | sed "s/^umbriel-//")
  umbriel outputs'
```

The same lines are assumed by every snippet below; call it `$ENV`. `umbriel`
inspection commands (`outputs`, `windows`, `focused-window`, `workspaces`)
accept `--json`.

## Taking the shot

There is no screenshot tool installed. Fetch `grim` on the target, as with
dotool below. Umbriel supports the screencopy protocol, and grim writes the file
synchronously, so there is no race between taking the shot and copying it:

```bash
ssh dovahkiin "$ENV
  GRIM=\$(nix build --no-link --print-out-paths nixpkgs#grim)/bin/grim
  \$GRIM /tmp/shot.png                 # every output
  \$GRIM -o DP-1 /tmp/shot-dp1.png     # one output, by connector name"
scp dovahkiin:/tmp/shot.png "$SCRATCHPAD/shot.png"
```

Then `Read` the local file to look at it, and `SendUserFile` it if the user
should see it too.

grim only sees what is on an output. A window on another workspace (WoW,
Steam games, anything under `[Xwayland]` in `umbriel windows`) can still be
captured without switching workspaces, straight from X:

```bash
export DISPLAY=$(systemctl --user show-environment | sed -n 's/^DISPLAY=//p')
XDT=$(nix build --no-link --print-out-paths nixpkgs#xdotool)/bin/xdotool
IM=$(nix build --no-link --print-out-paths nixpkgs#imagemagick)/bin
$IM/import -window "$($XDT search --name '^World of Warcraft$' | head -1)" /tmp/wow.png
```

Don't use noctalia's screenshot commands over SSH. `noctalia msg
screenshot-region` waits for an interactive selection. All of them leave a
notification and save under `~/Pictures/Screenshots`.

Windows matched by a `block_capture` window rule are left out of every capture,
grim's included.

## Launching a GUI app into the session

Wayland apps need `WAYLAND_DISPLAY`. Umbriel starts XWayland on demand, and its
`DISPLAY` is in the systemd user environment
(`systemctl --user show-environment | grep DISPLAY`). `setsid` + redirects
detach the app from the SSH connection so it survives logout:

```bash
ssh dovahkiin "$ENV
  export DISPLAY=\$(systemctl --user show-environment | sed -n 's/^DISPLAY=//p')
  setsid <app> > /tmp/<app>.log 2>&1 < /dev/null &"
```

Place and size the window with `umbriel msg <action>`:

```bash
umbriel windows                        # find it by app id; gives the window id
umbriel msg window-focus <window-id>
umbriel msg window-move-to-output-next
umbriel msg window-toggle-fullscreen   # toggles
```

## Clicking and typing (dotool)

Use **`dotool`**. It creates a virtual input device through `/dev/uinput`, so
Umbriel sees ordinary hardware input. This needs no compositor support. It
isn't installed; fetch it on the target host without touching the config:

```bash
DT=$(nix build --no-link --print-out-paths nixpkgs#dotool)/bin
```

`/dev/uinput` access comes from a logind `uaccess` ACL for the user logged in
at the seat. The ACL applies to the user, so it covers that user over SSH too,
and no sudo is needed. Check with `getfacl /dev/uinput`; you want a
`user:ngarvey:rw-` line. If it's missing, nobody is logged in at the seat.

Run the daemon once and send commands through `dotoolc`. The daemon keeps a
single virtual device alive. Running bare `dotool` creates a new device on each
call, and events sent before libinput picks up the device can be lost.

```bash
setsid $DT/dotoold > /tmp/dotoold.log 2>&1 < /dev/null &
sleep 1
echo "mouseto 0.78 0.55" | $DT/dotoolc   # absolute, as fractions 0..1 of the screen
echo "click left"        | $DT/dotoolc   # also: right, middle
echo "key ctrl+s"        | $DT/dotoolc   # also: enter, esc, tab, ...
echo "type hello world"  | $DT/dotoolc
echo "wheel -3"          | $DT/dotoolc   # scroll
```

**Coordinates:** `mouseto` takes fractions of the screen, so convert straight
from the screenshot: `x / image_width`, `y / image_height`. HiDPI scaling and
the downscaled size you see in `Read` don't matter, as long as you measure
against the size you viewed. A wrapper saves a lot of repetition:

```bash
click() { echo "mouseto $(awk "BEGIN{print $1/$3, $2/$4}")" | $DT/dotoolc
          sleep 0.3; echo "click left" | $DT/dotoolc; }
click 1838 41 2000 1125     # x y width height, in the image you looked at
```

The loop is screenshot → read → click → wait for the app → screenshot again.
grim leaves the cursor out unless you pass `-c`, so check that a click landed by
its effect, or take the shot with `-c`.

**Keys go to the focused window.** Before sending keys to a particular window,
focus it with `umbriel msg window-focus <window-id>`, taking the ID from
`umbriel windows`. Fullscreening the target (`window-toggle-fullscreen`) gives
you large, stable click targets and keeps other windows from taking clicks.

**When you're done, stop the daemon by PID** (`pgrep -a dotool`, then
`kill <pid>`). Don't use `pkill -f dotoold` from a shell command whose own
text contains "dotoold": it matches and kills your own shell (exit 144) and
leaves the daemon running.

Don't use **`ydotool`**. Its `mousemove --absolute` only fakes an absolute move
by jumping to the 0,0 corner and then moving relatively. Pointer acceleration
scales that relative motion, so clicks land in the wrong place. Its daemon also
needs root.

With several outputs, the fractions span the whole layout. Do a test click on
something harmless before trusting the coordinates.

## Gotchas

- Output config in `hosts/*/configuration.nix` names monitors by their
  "<make> <model> <serial>" identity; grim's `-o` and Umbriel's output actions
  want the connector name (`DP-1`, `eDP-1`). `umbriel outputs` shows both.
- To catch a GUI app crashing, run it under gdb in the session:
  `setsid gdb -batch -x script.gdb --args <app> > log 2>&1 &`. Write the script
  to `run`, then print state after the signal stops it. You can call GL
  functions from the script (for example `glad_glIsBuffer`), which shows live
  GL state at the moment of the crash.
