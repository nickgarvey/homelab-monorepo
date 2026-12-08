# Sandbox image for pi-box, interactive pi sessions in OpenShell sandboxes:
# Alpine's minirootfs, owned by the sandbox user so `apk add` works without
# root, plus pi and the few tools pi-box itself relies on, from Nix.
{ pkgs }:
let
  inherit (pkgs) lib;

  # The k8s driver runs sandboxes as uid/gid 10001, ignoring the image's User,
  # and the gateway refuses a policy that asks for root. So the whole Alpine
  # tree belongs to 10001, the user apk runs as (the wrapper below).
  uid = "10001";

  alpine = pkgs.fetchurl {
    url = "https://dl-cdn.alpinelinux.org/alpine/v3.25/releases/x86_64/alpine-minirootfs-3.25.0-x86_64.tar.gz";
    hash = "sha256-LKVmreyB2eAALCpQNmw6E5I2v8m1djFl/QKAlhO6tWg=";
  };

  # Alpine's tree lives in /alpine, with these top-level directories symlinks
  # into it. The supervisor's own Landlock layer never grants reading / itself
  # (it covers each child of / except its private /.openshell), and apk opens
  # its root as a directory: --root /alpine gives it one it may open, while
  # what it installs still appears at the usual paths. The links point this
  # way, never out of /alpine, since apk resolves symlinks inside its root.
  # (/etc is a link too: the kubelet's mounts of /etc/hosts and resolv.conf
  # follow it. Docker's init layer does not, so a plain `docker run` of this
  # image gets an empty /etc.)
  linkedDirs = [ "bin" "sbin" "lib" "usr" "etc" "var" "opt" ];

  # apk as the sandbox user, rooted at /alpine. Run by the owner of the tree it
  # needs no other help, except --no-scripts on the commands that change
  # packages: apk runs package scripts in a chroot it cannot make without
  # root, and for most packages they only refresh busybox links. (Not
  # --usermode: that is an `add --initdb` option, refused by del, fix and
  # upgrade.) It execs Alpine's own apk, /alpine/sbin/apk, the binary the
  # alpine-packages profile names.
  apk = pkgs.writeTextFile {
    name = "pi-box-apk";
    executable = true;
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

  # In /usr/local/bin, ahead of Alpine's own on PATH: pi, the bash its bash
  # tool runs, git for `pi-box pull`, GNU tar for `openshell sandbox
  # upload/download`, and the apk wrapper.
  tools = {
    pi = "${pkgs.pi-coding-agent}/bin/pi";
    bash = "${pkgs.bashInteractive}/bin/bash";
    git = "${pkgs.git}/bin/git";
    tar = "${pkgs.gnutar}/bin/tar";
    apk = "${apk}";
  };
in
pkgs.dockerTools.buildLayeredImage {
  name = "pi-box";
  tag = "latest";
  fakeRootCommands = ''
    mkdir alpine
    tar -xzf ${alpine} -C alpine
    ${lib.concatMapStrings (d: "ln -s alpine/${d} ${d}\n") linkedDirs}
    mkdir -p tmp alpine/usr/local/bin sandbox/.pi/agent sandbox/work
    ${lib.concatStrings (lib.mapAttrsToList (name: path: ''
      ln -s ${path} alpine/usr/local/bin/${name}
    '') tools)}

    echo 'sandbox:x:${uid}:${uid}::/sandbox:/usr/local/bin/bash' >> alpine/etc/passwd
    echo 'sandbox:x:${uid}:' >> alpine/etc/group

    cp ${../pi/models.json} sandbox/.pi/agent/models.json
    cp ${../pi/settings.json} sandbox/.pi/agent/settings.json
    cp ${./instructions.md} sandbox/.pi/agent/AGENTS.md

    chmod 1777 tmp
    chmod -R u+w sandbox
    chown -R ${uid}:${uid} alpine sandbox
  '';
  config = {
    User = "${uid}:${uid}";
    WorkingDir = "/sandbox/work";
    # The main process only has to keep running: pi-box execs pi in it.
    Cmd = [ "/bin/sleep" "infinity" ];
    Env = [
      "HOME=/sandbox"
      "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
      "PI_CODING_AGENT_DIR=/sandbox/.pi/agent"
      "SSL_CERT_FILE=/etc/ssl/certs/ca-certificates.crt"
      "TERM=xterm-256color"
    ];
  };
}
