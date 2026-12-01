---
name: pocket-dmg
description: Drive the AYANEO Pocket DMG handheld over adb — press its built-in controller buttons, D-pad, sticks and triggers, take screenshots, read logcat, and install, launch or stop apps. Use when asked to test, play, or debug a game or app on the Pocket DMG, press buttons on it, or see its screen.
---

# Driving the Pocket DMG

The Pocket DMG is an Android 13 handheld (arm64, Snapdragon). It is plugged
into talos by USB with USB debugging on, so plain `adb` reaches it (`adb devices`
lists `Pocket_DMG`). All control goes through `pocket-dmg`, built from
`packages/pocket-dmg`:

```bash
nix run .#pocket-dmg -- <command>      # or: nix build .#pocket-dmg; ./result/bin/pocket-dmg
```

`pocket-dmg help` lists every command.

## Buttons

Presses go into the **real built-in controller** ("AYANEO Controller", USB HID
4001:0428): `dmgpad` (pushed to `/data/local/tmp` on first use) writes evdev
events into its `/dev/input/eventN`. Games see the presses as player 1 on the
built-in pad, with Android's `KEYCODE_BUTTON_*` names:

```bash
pocket-dmg press A                 # tap, 80ms
pocket-dmg press A+B 200           # chord, held 200ms
pocket-dmg seq RIGHT:400 A wait:500 START   # timed on the device, not over USB
pocket-dmg hold L1                 # stays held until: pocket-dmg release L1 (or: release all)
pocket-dmg stick l 1 0             # full right; "stick l 0 0" centres
pocket-dmg trigger r 0.7           # analog R2 (AXIS_GAS); l is AXIS_BRAKE
pocket-dmg reset                   # release everything
pocket-dmg pad "down A" "wait 1000" "seq UP UP" "up A"   # raw commands, one dmgpad run
```

Buttons: `A B C X Y Z L1 R1 L2 R2 SELECT START HOME L3 R3 UP DOWN LEFT RIGHT`
(aliases `L R MODE BACK`). The D-pad is the hat axis, which apps receive as
AXIS_HAT_X/Y motion and Android turns into DPAD key events.

Things to know:
- **The controller exists only while the screen is on.** When the screen is
  off it powers down and its node disappears. dmgpad then wakes the device,
  dismisses the swipe lock, and waits (about 1.5s) for the node to return. The
  screen times out after 60s of no input. Injected presses count as input, but
  a single `hold` with nothing else for a minute ends when the screen sleeps.
- If someone touches the physical controls, the hardware's next report
  overwrites the injected state for those inputs. Stick jitter can also reset an
  injected stick position.
- The gamepad tester (`ru.elron.gamepadtester`) ignores the first event
  after launch because it uses that event to identify the device. Other apps get
  every event. To check delivery at the Android level, run
  `adb shell dumpsys input | grep -A10 RecentQueue`.

## Screen, system keys, touch

```bash
pocket-dmg shot                    # prints e.g. /tmp/pocket-dmg/shot-134929.998.png; view it with Read
pocket-dmg shot out.png
pocket-dmg wake
pocket-dmg key BACK                # any KEYCODE_*: HOME, BACK, VOLUME_UP...
pocket-dmg touch 620 540           # touchscreen tap, in screenshot coordinates
```

Screenshots are **1240x1080 landscape** (the panel is 1080x1240 portrait,
rotated).

## Apps and logs

```bash
pocket-dmg install game.apk        # adb install -r -d
pocket-dmg launch com.example.game # wakes, then starts the launcher activity
pocket-dmg top                     # focused window
pocket-dmg log -n 100 com.example.game   # logcat for that process only
pocket-dmg stop com.example.game
```

For a crash, run `adb logcat -d -b crash`.
