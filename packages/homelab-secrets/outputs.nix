# homelab-secrets: push sops secrets to OpenBao and k8s, log in to OpenBao, run
# OpenTofu on pki/openbao (docs/openbao.md). Imported by packages/outputs.nix;
# in the default dev shell. buildGoModule runs its tests.
{ nixpkgs, system }:
let
  pkgs = import nixpkgs { inherit system; };
in
{
  package = pkgs.buildGoModule {
    pname = "homelab-secrets";
    version = "0.1.0";
    src = ./.;
    vendorHash = null; # standard library only
    env.CGO_ENABLED = "0";
    nativeBuildInputs = [ pkgs.makeWrapper ];
    # The tools it runs: sops (decrypts with the user's age key), kubectl
    # (server-side apply of Secrets) and OpenTofu. Prefixed, so these pinned
    # versions are the ones used.
    postInstall = ''
      wrapProgram $out/bin/homelab-secrets \
        --prefix PATH : ${nixpkgs.lib.makeBinPath [ pkgs.sops pkgs.kubectl pkgs.opentofu ]}
    '';
    meta.mainProgram = "homelab-secrets";
  };
}
