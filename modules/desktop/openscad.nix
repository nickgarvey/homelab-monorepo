# OpenSCAD with BOSL2, plus a Claude Code skill for writing, rendering and checking printable parts.

{ pkgs, ... }:

let
  bosl2 = pkgs.callPackage ../../packages/bosl2 { };

  # OpenCSG's bundled GLAD loader dlopens libGL.so.1, but nixpkgs' libopencsg
  # has no libglvnd on its RUNPATH. OpenSCAD's own GLAD opens and closes libGL
  # before OpenCSG renders; unless something else keeps libGL loaded, OpenCSG's
  # dlopen fails, it ignores the failure, and every preview (GUI or PNG export)
  # segfaults on a null glPushAttrib. Qt5Multimedia linked libGL and hid this;
  # the Qt6 build of openscad-unstable does not.
  #   Upstream:     nixpkgs pkgs/by-name/op/opencsg
  #   Upstreamable: yes, add libGL to the library's RUNPATH in nixpkgs
  #   Written:      2026-11-28, against opencsg 1.8.2, openscad-unstable 2026.11-RC1
  #   Remove when:  nixpkgs' libopencsg.so.1 has libglvnd on its RUNPATH, or
  #                 openscad-unstable's tests pass without this override
  opencsg = pkgs.opencsg.overrideAttrs (old: {
    postFixup = (old.postFixup or "") + ''
      patchelf --add-rpath ${pkgs.libGL}/lib $out/lib/libopencsg.so.1.*
    '';
  });
in
{
  # openscad-unstable, not openscad: the latter is the 2021.01 release, without
  # the Manifold backend that renders in seconds what CGAL takes minutes over.
  environment.systemPackages = [ (pkgs.openscad-unstable.override { inherit opencsg; }) ];

  environment.variables.OPENSCADPATH = "${bosl2}/share/openscad/libraries";

  home-manager.users.ngarvey.home.file.".claude/skills/openscad/SKILL.md".source = ./openscad-skill.md;
}
