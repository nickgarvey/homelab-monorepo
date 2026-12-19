# Sandbox image for the factory's light runner (factory/runners/light.yaml):
# one image for every light worker (foreman, cold reader, judge), with the
# tools their stages use baked in from Nix, since packages added during a
# stage are lost when its sandbox stops. Alpine underneath, set up as in
# agents/pi-box/image.nix (which explains the /alpine layout and the apk
# wrapper), so `apk add` still works within a stage.
# `pi` is the pi package; agents/outputs.nix builds the factory-litellm
# profile from the same one, so the profile names the node this pi runs.
{ pkgs, pi }:
let
  inherit (pkgs) lib;

  uid = "10001";

  alpine = pkgs.fetchurl {
    url = "https://dl-cdn.alpinelinux.org/alpine/v3.25/releases/x86_64/alpine-minirootfs-3.25.0-x86_64.tar.gz";
    hash = "sha256-LKVmreyB2eAALCpQNmw6E5I2v8m1djFl/QKAlhO6tWg=";
  };

  linkedDirs = [ "bin" "sbin" "lib" "usr" "etc" "var" "opt" ];

  apk = pkgs.writeTextFile {
    name = "factory-light-apk";
    executable = true;
    destination = "/bin/apk";
    text = ''
      #!/bin/sh
      for arg in "$@"; do
        case "$arg" in
          -*) ;;
          add|del|fix|upgrade) exec /alpine/sbin/apk --root /alpine --no-scripts "$@" ;;
          *) break ;;
        esac
      done
      exec /alpine/sbin/apk --root /alpine "$@"
    '';
  };

  # Linked into /usr/local/bin, ahead of Alpine's busybox on PATH. GNU tar
  # for `openshell sandbox upload/download`; git for the workspace (a clone
  # of the bundle the machinery hands in).
  tools = pkgs.buildEnv {
    name = "factory-light-tools";
    paths = [
      pi
      apk
      pkgs.bashInteractive
      pkgs.git
      pkgs.gnutar
      pkgs.gzip
      pkgs.coreutils
      pkgs.findutils
      pkgs.diffutils
      pkgs.gnugrep
      pkgs.gnused
      pkgs.gawk
      pkgs.patch
      pkgs.less
      pkgs.file
      pkgs.tree
      pkgs.which
      pkgs.ripgrep
      pkgs.fd
      pkgs.jq
      pkgs.yq-go
    ];
    pathsToLink = [ "/bin" ];
  };
in
pkgs.dockerTools.buildLayeredImage {
  name = "factory-light";
  tag = "latest";
  fakeRootCommands = ''
    mkdir alpine
    tar -xzf ${alpine} -C alpine
    ${lib.concatMapStrings (d: "ln -s alpine/${d} ${d}\n") linkedDirs}
    mkdir -p tmp alpine/usr/local/bin sandbox/.pi/agent sandbox/work sandbox/outbox
    for f in ${tools}/bin/*; do
      ln -s "$f" alpine/usr/local/bin/
    done

    echo 'sandbox:x:${uid}:${uid}::/sandbox:/usr/local/bin/bash' >> alpine/etc/passwd
    echo 'sandbox:x:${uid}:' >> alpine/etc/group

    cp ${./instructions.md} sandbox/.pi/agent/AGENTS.md
    cp ${./models.json} sandbox/.pi/agent/models.json
    cp ${./settings.json} sandbox/.pi/agent/settings.json

    chmod 1777 tmp
    chmod -R u+w sandbox
    chown -R ${uid}:${uid} alpine sandbox
  '';
  config = {
    User = "${uid}:${uid}";
    WorkingDir = "/sandbox/work";
    # The main process only has to keep running: each stage execs pi in it.
    Cmd = [ "/bin/sleep" "infinity" ];
    Env = [
      "HOME=/sandbox"
      "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
      "PI_CODING_AGENT_DIR=/sandbox/.pi/agent"
      "SSL_CERT_FILE=/etc/ssl/certs/ca-certificates.crt"
    ];
  };
}
