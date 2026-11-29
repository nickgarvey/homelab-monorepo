# The wow-ah Go module: the WoW Forever auction collector and the Battle.net
# rate limiter shared through Valkey (ait epic nix-kgIKT). buildGoModule runs
# `go test ./...`; valkey-server is on PATH so the limiter's tests run against
# a real one. Built by ./outputs.nix.
{ buildGoModule, valkey }:
buildGoModule {
  pname = "wow-ah";
  version = "0.1.0";
  src = ./.;
  vendorHash = "sha256-LMzP8sqwZSKO0ASu9y3Xfqh+pppSgfRfMn7nQ7RQ8Xc=";
  env.CGO_ENABLED = "0";
  nativeCheckInputs = [ valkey ];
}
