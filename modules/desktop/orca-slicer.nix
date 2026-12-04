# OrcaSlicer, patched for a sidebar that shrinks to a sliver, with GStreamer's plugin scanner in its wrapper.

{ config, lib, pkgs, ... }:

{
  environment.systemPackages = with pkgs; [
    (orca-slicer.overrideAttrs (old: {
      patches = (old.patches or []) ++ [
        ../../patches/orca-slicer-sidebar-min-width.patch
      ];
      # nixpkgs' wrapper sets GST_PLUGIN_SYSTEM_PATH_1_0 but not GST_PLUGIN_SCANNER
      # (wrapGAppsHook3 does not add it). Without gst-plugin-scanner, GStreamer
      # builds a near-empty registry (~7 KB instead of ~1 MB) with no playbin, and
      # wxMediaCtrl's GStreamer backend, which the Monitor (printer camera) tab
      # uses, has nothing to play with. To reproduce, delete
      # ~/.cache/gstreamer-1.0/registry.x86_64.bin and start orca-slicer.
      preFixup = (old.preFixup or "") + ''
        gappsWrapperArgs+=(
          --set GST_PLUGIN_SCANNER "${gst_all_1.gstreamer}/libexec/gstreamer-1.0/gst-plugin-scanner"
        )
      '';
    }))
  ];
}
