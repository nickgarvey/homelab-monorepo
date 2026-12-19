# Temporary collector that records which X11 client floods Umbriel's Xwayland window manager when the desktop hangs.

# During the hang Umbriel's main loop falls minutes behind on X11 work
# (thousands of "Failed to get window property" errors and clipboard transfers
# a second, each transfer holding a pipe), so input stops reaching anything.
# The floods so far began right after an alt-tab. This watches Umbriel's fd
# count, its failed property reads (repeat-folded counts added back) and its
# input lag, and the number of top-level X windows (floods have reached tens
# of thousands of short-lived ones, against about 70 normally); when one spikes
# it records first which X clients own the top-level windows, then, for about
# 3 minutes, those owners again, which top-level windows change which properties and their owning processes, stack samples
# of the busiest one and of Umbriel, X client sizes, pipe holders and the
# journal, to /var/lib/umbriel-hang-watch/<time>/. A once-a-minute baseline
# of the same is kept for what led up to it. It records only.

{ lib, pkgs, inputs, ... }:

let
  watch = pkgs.writeShellApplication {
    name = "umbriel-hang-watch";
    runtimeInputs = with pkgs; [
      coreutils
      findutils
      gawk
      gnugrep
      gnused
      procps
      systemd
      gdb
      xrestop
      xwininfo
      xlsclients
      xprop
    ];
    text = builtins.readFile ./umbriel-hang-watch.sh;
  };
in
{
  assertions = [{
    # 2026-12-27 UTC. By then the collector has either caught the client
    # behind the Umbriel hang or it has not recurred: remove this module and
    # its import in hosts/talos/configuration.nix, or move the date out
    # deliberately.
    assertion = lib.max inputs.self.lastModified inputs.nixpkgs.lastModified < 1798329600;
    message = "talos: the umbriel-hang-watch collector (modules/desktop/umbriel-hang-watch.nix) is past its 2026-12-27 removal date; read /var/lib/umbriel-hang-watch, then remove the module or extend the deadline.";
  }];

  systemd.services.umbriel-hang-watch = {
    description = "Record the X11 client behind Umbriel Xwayland floods";
    wantedBy = [ "multi-user.target" ];
    environment.DISPLAY = ":0";
    serviceConfig = {
      # Xwayland admits only the session user (root is refused); ptrace of
      # Umbriel for stack samples comes from the capability instead of root.
      User = "ngarvey";
      AmbientCapabilities = [ "CAP_SYS_PTRACE" ];
      CapabilityBoundingSet = [ "CAP_SYS_PTRACE" ];
      ExecStart = lib.getExe watch;
      StateDirectory = "umbriel-hang-watch";
      StateDirectoryMode = "0755";
      UMask = "0022";
      Restart = "always";
      RestartSec = 10;
    };
  };
}
