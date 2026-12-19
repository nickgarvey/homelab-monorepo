# Forgejo, the git forge, from nixpkgs (the current release, not forgejo-lts)
# with patches/forgejo-minio-sts-endpoint.patch, and the image
# k8s/manifests/forgejo runs. Imported by packages/outputs.nix.
{ nixpkgs, system }:
let
  pkgs = import nixpkgs { inherit system; };

  # The patch lets the S3 storage trade the pod's JWT-SVID for RGW role
  # credentials (AWS_ENDPOINT_URL_STS).
  package = pkgs.forgejo.overrideAttrs (old: {
    patches = (old.patches or [ ]) ++ [ ../../patches/forgejo-minio-sts-endpoint.patch ];
  });

  # Forgejo checks that it runs as RUN_USER (git, in the app.ini of
  # k8s/manifests/forgejo/configmap.yaml), and the image's uid 1000 must have
  # that name.
  nss = pkgs.dockerTools.fakeNss.override {
    extraPasswdLines = [ "git:x:1000:1000:Forgejo:/var/lib/forgejo:/bin/false" ];
    extraGroupLines = [ "git:x:1000:" ];
  };
  # The image root. The forgejo wrapper puts git, openssh, bash and coreutils
  # on its own PATH. cacert: RGW, SPIRE's OIDC discovery and push mirrors are
  # public TLS. Forgejo's git hooks start with "#!/usr/bin/env bash" and run
  # cat, basename and dirname, which the wrapper's PATH lacks: coreutils is in
  # /bin, on the image's PATH, and env is also at /usr/bin/env.
  usrBinEnv = pkgs.runCommand "usr-bin-env" { } ''
    mkdir -p $out/usr/bin
    ln -s ${pkgs.coreutils}/bin/env $out/usr/bin/env
  '';
  root = pkgs.buildEnv {
    name = "image-root";
    paths = [ package pkgs.cacert nss pkgs.coreutils usrBinEnv ];
    pathsToLink = [ "/bin" "/etc" "/usr/bin" ];
  };
in
{
  inherit package;

  # Pushed as oci.garvey.sh/forgejo:<tag>. The tag is Forgejo's version plus
  # the image root's store hash, so any change here changes the tag in
  # k8s/manifests/forgejo too.
  image = pkgs.dockerTools.buildLayeredImage {
    name = "forgejo";
    tag = "${package.version}-${builtins.substring 11 7 root.outPath}";
    contents = root;

    config = {
      Entrypoint = [ "/bin/forgejo" ];
      # The app.ini is FORGEJO_CUSTOM/conf/app.ini, so `kubectl exec ... forgejo
      # admin ...` finds it with no flags too.
      Cmd = [ "web" ];
      User = "1000:1000";
      ExposedPorts = { "22/tcp" = { }; "443/tcp" = { }; };
      Env = [
        "PATH=/bin:/usr/bin"
        "SSL_CERT_FILE=${pkgs.cacert}/etc/ssl/certs/ca-bundle.crt"
        "USER=git"
        "HOME=/var/lib/forgejo"
        "FORGEJO_WORK_DIR=/var/lib/forgejo"
        "FORGEJO_CUSTOM=/etc/forgejo"
      ];
    };
  };
}
