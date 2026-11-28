# OpenSCAD with BOSL2, plus a Claude Code skill for writing, rendering and checking printable parts.

{ pkgs, ... }:

let
  bosl2 = pkgs.callPackage ../../packages/bosl2 { };
in
{
  # openscad-unstable, not openscad: the latter is the 2021.01 release, without
  # the Manifold backend that renders in seconds what CGAL takes minutes over.
  #
  # Its test suite is skipped: this snapshot segfaults in OpenCSG preview PNG
  # exports of difference()/intersection() under llvmpipe (no --render), which
  # fails ~150 image tests in the build sandbox. Exports with --render, which
  # the skill uses, work.
  environment.systemPackages = [
    (pkgs.openscad-unstable.overrideAttrs { doCheck = false; })
  ];

  environment.variables.OPENSCADPATH = "${bosl2}/share/openscad/libraries";

  home-manager.users.ngarvey.home.file.".claude/skills/openscad/SKILL.md".source = ./openscad-skill.md;
}
