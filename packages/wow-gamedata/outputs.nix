# The wow-gamedata package and its container image.
# Imported by packages/outputs.nix.
{ nixpkgs, system }:
let
  pkgs = import nixpkgs { inherit system; };
  package = pkgs.callPackage ./. { };
  root = pkgs.buildEnv {
    name = "wow-gamedata-root";
    paths = [ package pkgs.cacert ];
    pathsToLink = [ "/bin" "/etc" ];
  };
in
{
  inherit package;

  # Pushed as oci.garvey.sh/wow-gamedata:<tag>, the tag being the store hash
  # of everything in the image.
  image = pkgs.dockerTools.buildLayeredImage {
    name = "wow-gamedata";
    tag = builtins.substring 11 32 root.outPath;
    contents = root;
    config = {
      Entrypoint = [ "/bin/wow-gamedata" ];
      User = "65532:65532";
      Env = [ "SSL_CERT_FILE=/etc/ssl/certs/ca-bundle.crt" ];
      ExposedPorts."8080/tcp" = { };
    };
  };
}
