# The browser-sessions package, the tools it forwards, and its container
# image. Imported by packages/outputs.nix.
{ nixpkgs, system }:
let
  pkgs = import nixpkgs { inherit system; };
  package = pkgs.callPackage ./. { };
  computerUseMcp = pkgs.callPackage ../computer-use-mcp { };

  # The tools of the two MCP servers in a session VM, recorded at build time
  # so the server lists them before any VM exists, and the certificate it
  # shows Incus (its key comes from OpenBao). The commands match
  # hosts/vms/browser/mcp.nix (the flags decide which tools Playwright
  # offers); listing starts no browser.
  data = pkgs.runCommand "browser-sessions-data" { } ''
    export HOME=$TMPDIR
    mkdir -p $out/share/browser-sessions
    ${package}/bin/list-tools \
      playwright=${pkgs.coreutils}/bin/env,PLAYWRIGHT_MCP_USER_DATA_DIR=$TMPDIR/profile,${pkgs.playwright-mcp}/bin/playwright-mcp,--cdp-endpoint,http://127.0.0.1:9222 \
      computer=${computerUseMcp}/bin/computer-use-mcp \
      > $out/share/browser-sessions/tools.json
    cp ${../../hosts/vms/browser-session/incus-client.crt} $out/share/browser-sessions/incus-client.crt
  '';

  root = pkgs.buildEnv {
    name = "browser-sessions-root";
    paths = [ package data pkgs.cacert ];
    pathsToLink = [ "/bin" "/etc" "/share/browser-sessions" ];
  };
in
{
  inherit package data;

  # Pushed as oci.garvey.sh/browser-sessions:<tag>, the tag being the store
  # hash of everything in the image.
  image = pkgs.dockerTools.buildLayeredImage {
    name = "browser-sessions";
    tag = builtins.substring 11 32 root.outPath;
    contents = root;
    config = {
      Entrypoint = [ "/bin/browser-sessions" ];
      User = "65532:65532";
      Env = [
        "SSL_CERT_FILE=/etc/ssl/certs/ca-bundle.crt"
        "TOOLS_FILE=/share/browser-sessions/tools.json"
        "INCUS_CERT_FILE=/share/browser-sessions/incus-client.crt"
      ];
      ExposedPorts."8000/tcp" = { };
    };
  };
}
