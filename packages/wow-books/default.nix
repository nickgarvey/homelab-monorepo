# The wow-books Go module: the bank alt's financial statements from its
# Beancount ledger (ait epic nix-AM1s1). buildGoModule runs `go test ./...`
# with Beancount's bean-check and bean-query on PATH, so the tests check
# real ledgers. Built by ./outputs.nix.
{ buildGoModule, beancount, beanquery }:
buildGoModule {
  pname = "wow-books";
  version = "0.1.0";
  src = ./.;
  vendorHash = "sha256-r4KAEGD8XrVU4jptv+9hizKyRfkNgE7jDQYrT/hq8gA=";
  env.CGO_ENABLED = "0";
  nativeCheckInputs = [ beancount beanquery ];
  meta.mainProgram = "wow-books";
}
