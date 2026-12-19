# Sandbox image for the browser agent (browse tasks): pi, a small
# shell toolset, and its config under /sandbox/.pi/agent, mcp.json included,
# which points pi at the browser-sessions MCP. The sandbox policy is not in the
# image: it is passed at sandbox creation (agents/declaration.nix).
# pi is agents/outputs.nix's, the one whose node the provider profiles name.
{ pkgs, pi }:
let
  # The k8s driver runs sandboxes as uid/gid 10001, ignoring the image's User,
  # and seeds the sandbox's volume from the image's /sandbox, re-owned to it.
  uid = "10001";

  root = pkgs.buildEnv {
    name = "browser-agent-root";
    paths = with pkgs; [
      pi
      bashInteractive
      coreutils
      findutils
      diffutils
      gnugrep
      gnused
      gawk
      gnutar # openshell sandbox upload/download and --upload extract with tar
      gzip
      less
      cacert
    ];
    pathsToLink = [ "/bin" "/etc" "/share" ];
  };
in
pkgs.dockerTools.buildLayeredImage {
  name = "browser-agent";
  tag = "latest";
  contents = [ root ];
  fakeRootCommands = ''
    mkdir -p usr tmp sandbox/.pi/agent sandbox/outbox
    ln -s /bin usr/bin
    chmod 1777 tmp

    echo 'root:x:0:0::/root:/bin/bash' > etc/passwd
    echo 'sandbox:x:${uid}:${uid}::/sandbox:/bin/bash' >> etc/passwd
    echo 'root:x:0:' > etc/group
    echo 'sandbox:x:${uid}:' >> etc/group

    cp ${./models.json} sandbox/.pi/agent/models.json
    cp ${./settings.json} sandbox/.pi/agent/settings.json
    cp ${./instructions.md} sandbox/.pi/agent/AGENTS.md
    cp ${./mcp.json} sandbox/.pi/agent/mcp.json
    chown -R ${uid}:${uid} sandbox
    chmod -R u+w sandbox
  '';
  enableFakechroot = true;
  config = {
    User = "${uid}:${uid}";
    WorkingDir = "/sandbox";
    # The sandbox's main process only has to keep running: the work arrives
    # through exec: one `pi -p` per task.
    Cmd = [ "/bin/sleep" "infinity" ];
    Env = [
      "HOME=/sandbox"
      "PATH=/bin"
      "PI_CODING_AGENT_DIR=/sandbox/.pi/agent"
      "SSL_CERT_FILE=/etc/ssl/certs/ca-bundle.crt"
    ];
  };
}
