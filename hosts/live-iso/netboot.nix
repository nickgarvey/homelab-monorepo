# The live environment as PXE netboot artifacts, served by modules/services/netboot-server.nix.
{ lib, modulesPath, ... }:

{
  imports = [
    "${modulesPath}/installer/netboot/netboot-minimal.nix"
    ./common.nix
  ];

  # netboot-minimal strips redistributable firmware to keep the image small, but
  # Intel's xe driver needs GuC firmware to initialise: without it the driver
  # oopses in drm_connector_cleanup and the netbooted machine has no console —
  # exactly what you need when a netboot goes wrong. mkForce because
  # netboot-minimal sets this at mkOverride 70.
  hardware.enableRedistributableFirmware = lib.mkForce true;

  # nixpkgs' callPackage fills makeInitrdNG's optional `symlinks` argument with
  # the package of that name, and the upstream netboot module does not set it,
  # so the ramdisk fails to build. Evaluation fails here once upstream gets it
  # right, in either the builder or the module: delete this overlay then.
  nixpkgs.overlays = [
    (_: prev: {
      makeInitrdNG =
        args:
        let
          upstream = prev.makeInitrdNG args;
          upstreamJSON = builtins.fromJSON (builtins.unsafeDiscardStringContext upstream.contentsJSON);
          isNetbootRamdisk = lib.any (c: (c.target or null) == "/nix-store.squashfs") args.contents;
        in
        if !isNetbootRamdisk then
          upstream
        else
          lib.throwIf (lib.isAttrs (upstreamJSON.symlinks or { }))
            "nixpkgs fixed the netboot ramdisk's `symlinks` argument: delete the makeInitrdNG overlay in hosts/live-iso/netboot.nix"
            (prev.makeInitrdNG (args // { symlinks = { }; }));
    })
  ];
}
