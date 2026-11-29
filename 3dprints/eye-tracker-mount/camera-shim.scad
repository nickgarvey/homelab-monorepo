// Camera tilt shim: a wedge screwed onto a camera block of eye-tracker-mount.scad that tilts the
// camera board further up. Two M2 screws go through the shim into two diagonal inserts of the
// block (heads in open corner notches, driven before the camera goes on); the camera screws
// into two new M2 inserts in the shim at the other diagonal. The USB cable slot carries on
// through the shim, and the bottom-right corner (seen from the front), where the camera's USB
// connector sits, is open above the floor. One shim fits either camera block.
//
// Modelled with the block's face frame: z is the block face normal, y up the face, and z = 0 is
// the top of the block's standoffs. The thick end is at -y (the cable end). Prints flat side
// down, as modelled; plate() lays out labelled pairs of several angles.
include <BOSL2/std.scad>
$fa = 2; $fs = 0.4;

// --- Shim ---
delta      = 30;     // extra tilt up, added to the camera block's own
size       = 37;     // footprint (square), covers the block's 7 mm standoffs on a 28 mm square
t_min      = 3;      // thickness at the thin (top) edge
under      = 1;      // underside pockets that locate the shim on the block's standoffs

// --- From eye-tracker-mount.scad ---
cam_pitch  = 28;     // M2 holes on a 28 mm square, on both the block and the camera board
cam_board  = 32;
standoff_d = 7;
standoff_h = 6;      // gap behind the camera board for solder joints and the USB plug
slot_w     = 20;     // cable slot width
slot_top   = -3;     // slot runs from below the board's bottom edge up to this local y
m2_d = 3.4; m2_l = 4; hole_extra = 1.5;   // M2*H4 heat-set inserts

// --- Screws through the shim into the block ---
screw_d    = 2.4;    // M2 clearance
notch_in   = 9;      // open corner notches over the block screws reach in to |x|, |y| = this
usb_top    = -3;     // the bottom-right notch (USB connector corner) runs up to this y
floor_t    = 3;      // shim under the screw heads: M2x6 gives 3 mm of thread in the insert
pad_d      = 6;      // camera rest pads beside the notches
// Rest pads in the tilted face frame, clear of the notches and the cable slot.
pad_pts    = [[14, 0], [-5, 13.5]];
pocket_d   = standoff_d + 0.6;

h = size / 2;
// Diagonals: block screws at (+, -) and (-, +); camera inserts at (-, -) and (+, +). The camera's
// USB connector is at its bottom edge towards +x (x ~8.5..14.5, from a photo), so that corner
// gets a screw notch rather than a standoff.
screw_pts  = [[1, -1], [-1, 1]] * cam_pitch / 2;
insert_pts = [[-1, -1], [1, 1]] * cam_pitch / 2;

// Frame of the tilted face (the shim's top): z is its normal, y up it. Its origin is above the
// shim centre, so the camera sits centred on the shim.
function top_z(d) = t_min + h * tan(d);
module on_top(d) translate([0, 0, top_z(d)]) rotate([-d, 0, 0]) children();

module shim(d = delta, label = true) {
    L = size / cos(d);
    difference() {
        union() {
            hull() {
                translate([-h, -h, -under]) cube([size, size, 0.01]);
                on_top(d) translate([-h, -L / 2, -0.01]) cube([size, L, 0.01]);
            }
            // camera standoffs at the insert corners, square to the tilted face
            on_top(d) for (p = insert_pts) translate([p[0], p[1], -2]) cylinder(d = standoff_d, h = standoff_h + 2);
            // rest pads for the camera beside the notches
            on_top(d) for (p = pad_pts) translate([p[0], p[1], -2]) cylinder(d = pad_d, h = standoff_h + 2);
        }
        // inserts for the camera
        on_top(d) for (p = insert_pts)
            translate([p[0], p[1], standoff_h - m2_l - hole_extra]) cylinder(d = m2_d, h = m2_l + hole_extra + 0.01);
        // screws into the block: a clearance hole through the floor, and above it a notch open to
        // the top and both outer sides, so the screw goes in by hand with an ordinary driver
        for (p = screw_pts) {
            translate([p[0], p[1], -under - 1]) cylinder(d = screw_d, h = floor_t + under + 2);
            y1 = p[1] < 0 && p[0] > 0 ? usb_top : -notch_in;   // top of a bottom notch
            if (p[1] < 0) translate([notch_in, -h - 1, floor_t]) cube([h + 1 - notch_in, h + 1 + y1, 60]);
            else translate([-h - 1, notch_in, floor_t]) cube([h + 1 - notch_in, h + 1 - notch_in, 60]);
        }
        // pockets for all four block standoffs
        for (x = [-1, 1], y = [-1, 1]) translate([x * cam_pitch / 2, y * cam_pitch / 2, -under - 1])
            cylinder(d = pocket_d, h = under + 1);
        // cable slot: square to the camera (the plug) and square to the block (into its slot)
        on_top(d) translate([-slot_w / 2, -60, -60]) cube([slot_w, 60 + slot_top, 60 + standoff_h + 1]);
        translate([-slot_w / 2, -h - 1, -under - 1]) cube([slot_w, h + 1 + slot_top, 60]);
        // angle label on the -x side, at the thick end
        if (label) translate([-h + 0.6, -h + 14, -under + 1.5]) rotate([90, 0, -90])
            linear_extrude(1) text(str(d), size = 4.5, font = "Liberation Sans:style=Bold");
    }
}

// A pair of each angle, flat side down (z = 0 is the bed).
angles = [25, 30, 35];
module plate() {
    for (i = [0 : len(angles) - 1], j = [0, 1])
        translate([j * (size + 6), i * (size + 6), under]) shim(angles[i]);
}

part = "plate";   // "plate", or "shim" for one shim at delta
if (part == "plate") plate();
else translate([0, 0, under]) shim(delta);

for (d = angles) echo(angle = d, thick_end = top_z(d) + h * tan(d) + under, thin_end = t_min + under,
    notch = h - notch_in);
