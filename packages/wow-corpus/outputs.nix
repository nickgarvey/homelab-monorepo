# The wow-corpus package and its container image, which
# k8s/manifests/wow-corpus runs. Imported by packages/outputs.nix.
{ nixpkgs, system }:
let
  pkgs = import nixpkgs { inherit system; };
  package = pkgs.callPackage ./. { };
  root = pkgs.buildEnv {
    name = "wow-corpus-root";
    paths = [ package pkgs.cacert ];
    pathsToLink = [ "/bin" "/etc" ];
  };
in
{
  inherit package;

  # Pushed as oci.garvey.sh/wow-corpus:<tag>, the tag being the store hash
  # of everything in the image.
  image = pkgs.dockerTools.buildLayeredImage {
    name = "wow-corpus";
    tag = builtins.substring 11 32 root.outPath;
    contents = root;
    config = {
      Entrypoint = [ "/bin/wow-corpus" ];
      User = "65532:65532";
      Env = [ "SSL_CERT_FILE=/etc/ssl/certs/ca-bundle.crt" ];
      ExposedPorts."9090/tcp" = { };
    };
  };
}
