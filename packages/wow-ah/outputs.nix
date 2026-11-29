# The wow-ah Go module (WoW Forever auction collector, its MCP server, the
# auction HTTP API, the WoW Forever MCP front end and the shared Battle.net
# rate limiter) and the images of the collector, the MCP server and the API,
# which k8s/manifests/mcp-wow-ah runs, and of the front end
# (k8s/manifests/mcp-wow-forever). Imported by packages/outputs.nix.
{ nixpkgs, system }:
let
  pkgs = import nixpkgs { inherit system; };
  package = pkgs.callPackage ./. { };
  root = pkgs.buildEnv {
    name = "wow-ah-root";
    paths = [ package pkgs.cacert ];
    pathsToLink = [ "/bin" "/etc" ];
  };
in
{
  inherit package;

  # The same package with the API as its main program (`nix run .#wow-ah-api`).
  # meta is not part of the derivation, so this builds nothing new.
  api = package // { meta = package.meta // { mainProgram = "wow-ah-api"; }; };

  # The WoW Forever MCP front end (`nix run .#wow-forever-mcp`).
  forever-mcp = package // { meta = package.meta // { mainProgram = "wow-forever-mcp"; }; };

  # Pushed as oci.garvey.sh/wow-ah-collector:<tag>, the tag being the store
  # hash of everything in the image.
  image = pkgs.dockerTools.buildLayeredImage {
    name = "wow-ah-collector";
    tag = builtins.substring 11 32 root.outPath;
    contents = root;
    config = {
      Entrypoint = [ "/bin/wow-ah-collector" ];
      User = "65532:65532";
      Env = [ "SSL_CERT_FILE=/etc/ssl/certs/ca-bundle.crt" ];
      ExposedPorts."8080/tcp" = { };
    };
  };

  # The MCP server (k8s/manifests/mcp-wow-ah), pushed as
  # oci.garvey.sh/wow-ah-mcp:<tag>. Same package, its other binary.
  mcp-image = pkgs.dockerTools.buildLayeredImage {
    name = "wow-ah-mcp";
    tag = builtins.substring 11 32 root.outPath;
    contents = root;
    config = {
      Entrypoint = [ "/bin/wow-ah-mcp" ];
      User = "65532:65532";
      Env = [ "SSL_CERT_FILE=/etc/ssl/certs/ca-bundle.crt" ];
      ExposedPorts."8000/tcp" = { };
    };
  };

  # The auction HTTP API (k8s/manifests/mcp-wow-ah, api-*.yaml), pushed as
  # oci.garvey.sh/wow-ah-api:<tag>. Same package, its third binary.
  api-image = pkgs.dockerTools.buildLayeredImage {
    name = "wow-ah-api";
    tag = builtins.substring 11 32 root.outPath;
    contents = root;
    config = {
      Entrypoint = [ "/bin/wow-ah-api" ];
      User = "65532:65532";
      Env = [ "SSL_CERT_FILE=/etc/ssl/certs/ca-bundle.crt" ];
      ExposedPorts."8080/tcp" = { };
    };
  };

  # The WoW Forever MCP front end (k8s/manifests/mcp-wow-forever), pushed as
  # oci.garvey.sh/wow-forever-mcp:<tag>. Same package, its fourth binary.
  forever-mcp-image = pkgs.dockerTools.buildLayeredImage {
    name = "wow-forever-mcp";
    tag = builtins.substring 11 32 root.outPath;
    contents = root;
    config = {
      Entrypoint = [ "/bin/wow-forever-mcp" ];
      User = "65532:65532";
      Env = [ "SSL_CERT_FILE=/etc/ssl/certs/ca-bundle.crt" ];
      ExposedPorts."8000/tcp" = { };
    };
  };
}
