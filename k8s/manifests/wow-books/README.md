# wow-books

The WoW Forever bank alt's financial statements at
`https://wow-books.home.garvey.sh`: the income statement, balance sheet and
statement of cash flows by day, week or month, with drill-down to the
transactions behind each amount. Public: anyone may read it, from the LAN or
the internet, with no login; it asks search engines not to index it
(`X-Robots-Tag: noindex, nofollow` from Caddy). The transaction pages
(`/detail`) need an Authelia login with two factors, `ngarvey` only: their
items and prices would show where things are bought and sold, which the public
pages leave out (no house names; the cut and lost deposits together as one
"Auction house fees" line). Ait epic nix-AM1s1; the accounting is
in docs/wow-forever-auction-house.md, "The books".

- **The ledger.** A Beancount ledger, `s3://wow-books/books.beancount` on
  RGW (`rgw.home.garvey.sh`). talos writes and uploads it hourly at :50,
  and 5 s after the game saves its Journalator log (each /reload or
  logout), with `wow-trade books --upload` (`modules/desktop/wow/books.nix`),
  as the RGW user `wow-books-upload`.
- **Copies of every game save**, `s3://wow-books/saves/YYYY/MM/<UTC time>.tar.zst`
  (about 0.5 MB each, no expiry): the Journalator and AuctionatorNeutralHouse
  saved variables, uploaded by `wow-saves` on talos. The books are built from
  the newest. To get one back, on talos:
  `AWS_PROFILE=wow-books aws --endpoint-url https://rgw.home.garvey.sh s3 cp s3://wow-books/saves/<name> - | zstd -d | tar -x`
  (paths are relative to the game's `WTF/Account`; restore with the game closed).
- **The rest of what the books need** is in the bucket too, and the copies in
  `~/.local/share/wow-trade` on talos are a cache of it: `plans/` (every plan
  and buy list, uploaded as written), `estimated.jsonl` and `book-gaps.json`
  (each books run overwrites the local copies: change the bucket's).
  `daily/<date>.tar.zst` is the game's whole `WTF` directory once a day (about
  18 MB), for the other addons' data.
- **Lost log entries.** When the logs can't be read, or no longer start at the
  event the opening gold is pinned to, `wow-trade books --upload` stops with a
  desktop notification and the last good books stay up.
- **Serving.** `packages/wow-books` loads the object when the upload asks
  (`POST /refresh`, no login: it takes no input and only reads the bucket),
  and polls it every 2 minutes besides. A new one is checked with
  `bean-check`, then read with `bean-query` (every posting as Beancount
  booked it, and every price); the server adds the
  postings up into the statements. A ledger that fails the check is
  refused: the last good books stay up, with a notice saying why. It
  listens on the pod's loopback only (`[::1]:8080`), probes on `:8090`.
- **TLS.** A Caddy sidecar (the `pages-server` image, used as plain Caddy)
  terminates TLS on 443 and proxies to the server.
  The `reload` container reloads Caddy when cert-manager renews
  `wow-books-tls`.
- **Credentials:** none stored. spiffe-helper keeps the pod's JWT-SVID in a
  file, and the server's S3 client trades it with RGW's STS for temporary
  keys of the read-only role `wow-books` (`modules/services/rgw-roles.nix`).
- **Reachable from the internet** over IPv4, as pages is: WAN :443 goes
  through the HAProxy SNI router (`manifests/ipv4-gateway`), which lets this
  name through from any source. On the LAN the name resolves to the IPv4
  gateway and the LoadBalancer AAAA, `2001:470:482f:2::5006`
  (`garveyShOverrides` in `modules/networking/dns.nix`).

## The bucket and the upload user

Made like the buckets in `manifests/mcp-wow-ah/README.md` ("How they were
made"): with a temporary account-root user in the `k8s` account
(`RGW77873637642885287`), removed afterwards. The upload user
`wow-books-upload` has one inline policy, `wow-books-bucket`, allowing
`s3:PutObject`, `s3:GetObject` and `s3:ListBucket` on `wow-books` and
`wow-books/*`. Its key is in `~/.aws/credentials` on talos as profile
`wow-books`, and nowhere else. A new key:
`radosgw-admin key create --uid=wow-books-upload --key-type=s3 --gen-access-key --gen-secret`,
then `key rm` the old one.

## Apply

```sh
nix build .#wow-books-image
skopeo copy docker-archive:result docker://oci.garvey.sh/wow-books:$(nix eval --raw .#wow-books-image.imageTag)
# put the tag in deployment.yaml, then from k8s/:
kubectl apply -f manifests/wow-books/
```

Refresh the books at once (rather than at the next :50 or /reload), on talos:

```sh
systemctl --user start wow-books
```
