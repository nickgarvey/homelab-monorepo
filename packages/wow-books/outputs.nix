# The wow-books package and its container image, which
# k8s/manifests/wow-books runs. Imported by packages/outputs.nix.
{ nixpkgs, system }:
let
  pkgs = import nixpkgs { inherit system; };
  package = pkgs.callPackage ./. { };
  root = pkgs.buildEnv {
    name = "wow-books-root";
    paths = [ package pkgs.beancount pkgs.beanquery pkgs.cacert ];
    pathsToLink = [ "/bin" "/etc" ];
  };
in
{
  inherit package;

  # Pushed as oci.garvey.sh/wow-books:<tag>, the tag being the store hash of
  # everything in the image.
  image = pkgs.dockerTools.buildLayeredImage {
    name = "wow-books";
    tag = builtins.substring 11 32 root.outPath;
    contents = root;
    # bean-check writes temporary files and a cache beside them.
    extraCommands = "mkdir -m 1777 tmp";
    config = {
      Entrypoint = [ "/bin/wow-books" "--bean-check" "/bin/bean-check" "--bean-query" "/bin/bean-query" ];
      User = "65532:65532";
      Env = [ "SSL_CERT_FILE=/etc/ssl/certs/ca-bundle.crt" "TMPDIR=/tmp" "HOME=/tmp" ];
      ExposedPorts."8080/tcp" = { };
    };
  };
}
