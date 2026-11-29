# Eye tracker monitor mount

**Status: designed 2026-11-26, not yet printed.**

Replaces the desk stand (`3dprints/eye-tracker-stand/`) for the eye tracker (ait epic
nix-c9wua). One piece: two clips either side of the ROG logo tab of the monitor (ASUS XG27UQDMS), each a
30 x 30 mm plate taped to the flat back of the 19 mm bottom edge with a ledge under the edge,
joined by a bar below the tab carrying:
- two OV9281 camera boards, 200 mm apart, tilted up 18° and turned in 9.5° (eyes at ~60 cm);
- a quarter-size Perma-Proto board in the middle, tilted up 18°: four 850 nm IR LEDs and the
  transistors that switch them (two pairs);
- a Raspberry Pi Pico flat on the back of the middle block, USB port down, driving the LEDs over
  four wires (VBUS 5 V, GND, one control line per pair).

`eye-tracker-mount.scad` -> `eye-tracker-mount.3mf`. 242 x 107 x 50 mm as printed.

- Print on the back plates (as exported); no supports. `print = false` shows it in use position.
- Attach: 3M VHB 5952 (1.1 mm; the plates sit that far off the back) on both plates. The 4 mm ledges
  under the edge carry the weight if the mount is pushed up against the edge before the plates
  are pressed on; the tape keeps it from tipping. Clean the back with isopropyl
  alcohol, press 30 s, wait a day before loading it.
- Measured: bottom edge 19 mm thick, flat back from 2 mm above the edge. Tab from a ruler photo:
  ~53 mm wide at the top, ~12 mm drop at the front, ~20 mm at the back. Clips 80 mm apart, bar
  top 26 mm below the edge.
- Cameras: 4x M2*H4 inserts each (3.4 mm holes), M2 x 5-6 screws. Mount each board with its USB
  connector edge at the bottom: the cable slot covers the bottom of the board and runs straight
  back, under the bar.
- Perma-Proto quarter-size (43 x 50.8 mm): 2x M3 inserts (4.0 mm holes, 5 mm deep; check against
  the inserts), holes 35.56 mm apart across the 43 mm width. 6 mm standoffs clear the solder
  joints.
- Pico: 4x M2*H4 inserts straight into the back face, on its 11.4 x 47 mm hole pattern; the
  Pico's underside is flat, so it sits directly on the face.
- The middle block is hollow: a tunnel through it side to side (45° roof, prints without
  supports). Run the Pico's four wires around the side, through the tunnel and out of the 8 mm
  hole behind the LED board.
- Weight: print with 2-3 walls and 10-15% infill; the loads are small.
- Unverified until printed: tab clearance, pad depth, the M3 insert hole size, aim angles.

## Camera tilt shims (`camera-shim.scad`)
- With the 6 mm lenses (about 23° vertical field of view) the mount's 18° tilt aimed the cameras
  at the chin and neck. A ruler held at the eye (2026-11-28, eye ~53 cm from the monitor) put the
  eye ~29° above the camera axis, and the axis close to level rather than 18° up. A shim screwed
  onto each camera block adds tilt; the plate has a labelled pair at 25°, 30° and 35°.
- The shim drops onto the block's four standoffs (pockets on its underside). Two M2 x 6 (or x 8)
  screws go into the block's inserts at the bottom-right and top-left corners (seen from the
  front), each on a 3 mm floor in a corner notch open to the top and sides; drive them before
  the camera goes on. The camera screws into two new M2*H4 inserts in the shim's standoffs at
  the other diagonal, with the same screws as before, and rests on two pads.
- The bottom-right corner is where the camera's USB connector sits (it was tight against the
  block's slot edge and standoff); the shim leaves that whole corner open above the floor.
- The thick end goes at the cable end (bottom); the cable slot continues through the shim.
- Prints as laid out, flat side down, no supports.
