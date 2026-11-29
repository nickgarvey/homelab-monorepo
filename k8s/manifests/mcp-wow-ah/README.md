# mcp-wow-ah

Our own copy of the WoW Forever auction house data: a collector that saves
every listing of every US auction house from the Battle.net API, about hourly,
into the Ceph RGW bucket `wow-ah`, kept forever, and an MCP server that reads
it. Design and task list: ait epic nix-kgIKT.

## The bucket

`wow-ah` is in the RGW account `k8s` (`RGW77873637642885287`), which owns it,
so the Ceph backup copies it off Ceph with the account's other buckets
(`docs/ceph-backup.md`). It has no lifecycle rule: nothing expires.

Access:

| Who | How | May |
|---|---|---|
| The collector | STS role `wow-ah-collector` (`modules/services/rgw-roles.nix`), ServiceAccount `wow-ah-collector` | read, list, add objects; never delete |
| The MCP server | STS role `wow-ah-mcp`, ServiceAccount `mcp-wow-ah` | read, list |
| talos, for bulk analysis | RGW user `wow-ah-read`, key in `~/.aws/credentials` as profile `wow-ah`, nowhere else | read, list |

`wow-ah-read`'s only permission is the inline IAM policy `wow-ah-read-bucket`
(GetObject, GetObjectVersion, ListBucket, ListBucketVersions,
GetBucketLocation on `wow-ah` and `wow-ah/*`).

```sh
export AWS_PROFILE=wow-ah AWS_DEFAULT_REGION=default AWS_REQUEST_CHECKSUM_CALCULATION=when_required
aws --endpoint-url https://rgw.home.garvey.sh s3 ls s3://wow-ah/
```

### How they were made (2026-11-29, by hand; redo the same way)

`radosgw-admin` cannot create buckets or set inline user policies, so both ran
as a temporary account-root user, removed afterwards. On joor (zah and frul
work too), the user and the read-only user, with no key yet:

```sh
sudo radosgw-admin user create --uid=wow-ah-setup --display-name=wow-ah-setup \
  --account-id=RGW77873637642885287 --account-root --gen-access-key --gen-secret
sudo radosgw-admin user create --uid=wow-ah-read --display-name=wow-ah-read \
  --account-id=RGW77873637642885287
```

Account users' display names are their IAM user names: no spaces. With the
temporary user's key in `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY` (never
printed), from talos:

```sh
aws --endpoint-url https://rgw.home.garvey.sh s3 mb s3://wow-ah
aws --endpoint-url https://rgw.home.garvey.sh iam put-user-policy --user-name wow-ah-read \
  --policy-name wow-ah-read-bucket --policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow",
  "Action":["s3:GetObject","s3:GetObjectVersion","s3:ListBucket","s3:ListBucketVersions","s3:GetBucketLocation"],
  "Resource":["arn:aws:s3:::wow-ah","arn:aws:s3:::wow-ah/*"]}]}'
```

Then `sudo radosgw-admin user rm --uid=wow-ah-setup`.

A new key for `wow-ah-read`, if the old one is lost (write it into
`~/.aws/credentials` without printing it):

```sh
sudo radosgw-admin key create --uid=wow-ah-read --key-type=s3 --gen-access-key --gen-secret
sudo radosgw-admin key rm --uid=wow-ah-read --key-type=s3 --access-key=<old access key>
```

With this key, awscli2 2.x reports a refused write as
`argument of type 'NoneType' is not a container or iterable`; `--debug` shows
the real `403 AccessDenied`.
