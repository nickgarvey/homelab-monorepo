# Declares the RGW STS roles that let workloads (k3s pods, NixOS host services) reach their S3 buckets with their SPIFFE identity, and reconciles them with radosgw-admin.
#
# Each app gets one role in the RGW account `k8s`. The role trusts exactly one
# JWT-SVID subject: spiffe://home.garvey.sh/ns/<namespace>/sa/<serviceAccount>
# for a pod, or spiffeID for anything else, such as a NixOS host service
# (spiffe://home.garvey.sh/host/<host>/<service>, from
# k8s/manifests/spire/host-entries.yaml). The audience, rgw.home.garvey.sh, is
# enforced by the OIDC provider registered for spiffe-oidc.home.garvey.sh. The
# role allows s3:* on buckets named <bucketPrefix>*, nothing else; the app
# creates its own buckets. A read-only role (access = "readonly") may only read
# and list, on its prefix or, with no prefix, on every bucket of the account
# (the Ceph backup worker); with keyPrefix, only one bucket's objects under
# that key prefix. A create-only role (access = "create") may read,
# list and add objects but not delete them; PutObject can still overwrite, so
# refusing that is up to the app. A client gets credentials with
# AWS_WEB_IDENTITY_TOKEN_FILE + AWS_ROLE_ARN; see "S3 on Ceph RGW" in
# k8s/manifests/spire/README.md.
#
# RGW has no IAM permissions boundaries, so whatever can create roles is admin
# of the account. Roles are therefore only made here, by radosgw-admin on a
# Ceph node, never by anything in the cluster. The reconciler owns every role
# under the path /nix-managed/: it creates and updates the ones listed and
# deletes the rest. Roles outside that path are left alone.
#
# Every Ceph node (joor, zah, frul) imports this and reconciles, so roles can
# change with any one of them down. The role set is baked into each node's
# generation, so a node on an older generation would delete or revert newer
# roles. To prevent that, the set carries a version number, bumped by hand with
# every change (two branches bumping it conflict in git, which orders them). A
# run takes an exclusive RADOS lock on the object rgw-roles-state (pool
# .rgw.root, namespace rgw-roles), whose xattrs hold the version and hash last
# applied, and then:
#   stored version higher           -> this node is stale; skip
#   same version, different hash    -> forgotten bump or diverged branches; fail
#   otherwise                       -> reconcile and record its version and hash
# Rolling roles back means a new commit with a higher version, not deploying an
# older generation.
{ config, lib, pkgs, ... }:

let
  cfg = config.services.rgwRoles;
  ceph = config.services.ceph.mon.package;

  account = "RGW77873637642885287";
  issuer = "spiffe-oidc.home.garvey.sh";
  trustDomain = "home.garvey.sh";
  managedPath = "/nix-managed/";

  trust = app: builtins.toJSON {
    Version = "2012-10-17";
    Statement = [{
      Effect = "Allow";
      Principal.Federated = [ "arn:aws:iam::${account}:oidc-provider/${issuer}" ];
      Action = [ "sts:AssumeRoleWithWebIdentity" ];
      Condition.StringEquals."${issuer}:sub" = app.spiffeID;
    }];
  };
  # A read-only role with keyPrefix reaches one bucket (bucketPrefix, as an
  # exact name) and in it only the objects under keyPrefix: it may read them
  # and list keys under that prefix, nothing else.
  permissions = app: if app.keyPrefix != null then builtins.toJSON {
    Version = "2012-10-17";
    Statement = [
      {
        Effect = "Allow";
        Action = [ "s3:GetObject" "s3:GetObjectVersion" ];
        Resource = [ "arn:aws:s3:::${app.bucketPrefix}/${app.keyPrefix}*" ];
      }
      {
        Effect = "Allow";
        Action = [ "s3:ListBucket" ];
        Resource = [ "arn:aws:s3:::${app.bucketPrefix}" ];
        Condition.StringLike."s3:prefix" = [ "${app.keyPrefix}*" ];
      }
    ];
  } else let p = if app.bucketPrefix == null then "" else app.bucketPrefix; in builtins.toJSON {
    Version = "2012-10-17";
    Statement = [{
      Effect = "Allow";
      Action = let read = [
        "s3:GetObject" "s3:GetObjectVersion" "s3:ListBucket" "s3:ListBucketVersions" "s3:GetBucketLocation"
      ]; in if app.access == "readonly" then read
        else if app.access == "create" then read ++ [ "s3:PutObject" ]
        else [ "s3:*" ];
      Resource = [
        "arn:aws:s3:::${p}*"
        "arn:aws:s3:::${p}*/*"
      ];
    }];
  };

  desiredJSON = builtins.toJSON
    (lib.mapAttrsToList (name: app: {
      inherit name;
      trust = trust app;
      policy = permissions app;
    }) cfg.apps);
  desired = pkgs.writeText "rgw-roles.json" desiredJSON;
  hash = builtins.hashString "sha256" desiredJSON;

  prefixes = lib.mapAttrsToList (name: app: { inherit name; p = app.bucketPrefix; })
    (lib.filterAttrs (_: app: app.access != "readonly") cfg.apps);
  # One app's prefix may not start another's: role "cache" (cache*) would
  # otherwise reach every bucket of an app with prefix "cache-x". Read-only
  # roles are exempt: reading is not owning.
  overlaps = lib.concatMap (a: map (b: "${a.name} (${a.p}) and ${b.name} (${b.p})")
    (lib.filter (b: b.name != a.name && lib.hasPrefix a.p b.p) prefixes)) prefixes;

  reconcile = pkgs.writeShellApplication {
    name = "rgw-roles-reconcile";
    runtimeInputs = [ ceph pkgs.jq pkgs.coreutils ];
    text = ''
      A=${account}
      MANAGED=${managedPath}
      DESIRED=${desired}
      VERSION=${toString cfg.version}
      HASH=${hash}
      same() { [ "$(jq -cS . <<<"$1")" = "$(jq -cS . <<<"$2")" ]; }

      state() { rados -p .rgw.root -N rgw-roles "$@"; }
      OBJ=rgw-roles-state
      COOKIE="$(uname -n)-$$-$(date +%s%N)"
      # A lock outlives the rados process that took it, so release it by
      # breaking our own locker (found by cookie). It also expires after 10 min.
      release() {
        locker=$(state lock info "$OBJ" reconcile 2>/dev/null |
          jq -r --arg c "$COOKIE" '.lockers[]? | select(.cookie == $c) | .name') || true
        [ -n "$locker" ] && state lock break "$OBJ" reconcile "$locker" --lock-cookie "$COOKIE" || true
      }
      got=""
      for _ in $(seq 60); do
        if state lock get "$OBJ" reconcile --lock-cookie "$COOKIE" --lock-duration 600 2>/dev/null; then
          got=1; break
        fi
        sleep 5
      done
      [ -n "$got" ] || { echo "could not take the rgw-roles lock in 5 min" >&2; exit 1; }
      trap release EXIT

      # Taking the lock creates the object, so an object without the xattrs is
      # the first run ever.
      # Read in full first: grep -q stopping early would fail the pipeline
      # (pipefail) and look like a first run.
      attrs=$(state listxattr "$OBJ")
      if grep -qx version <<<"$attrs"; then
        stored=$(state getxattr "$OBJ" version)
        stored_hash=$(state getxattr "$OBJ" hash)
        if [ "$stored" -gt "$VERSION" ]; then
          echo "roles at v$stored were applied by a newer generation; this node has v$VERSION; skipping"
          exit 0
        fi
        if [ "$stored" -eq "$VERSION" ] && [ "$stored_hash" != "$HASH" ]; then
          echo "v$VERSION was applied with a different role set; bump services.rgwRoles.version (modules/services/rgw-roles.nix)" >&2
          exit 1
        fi
      fi

      while read -r role; do
        name=$(jq -r .name <<<"$role")
        trust=$(jq -r .trust <<<"$role")
        policy=$(jq -r .policy <<<"$role")
        if ! cur=$(radosgw-admin role get --account-id="$A" --role-name="$name" 2>/dev/null); then
          radosgw-admin role create --account-id="$A" --role-name="$name" \
            --path="$MANAGED" --assume-role-policy-doc="$trust" >/dev/null
          echo "$name: created"
          cur=$(radosgw-admin role get --account-id="$A" --role-name="$name")
        fi
        if [ "$(jq -r .Path <<<"$cur")" != "$MANAGED" ]; then
          echo "$name: a role with this name exists outside $MANAGED; not touching it" >&2
          exit 1
        fi
        if ! same "$(jq -r .AssumeRolePolicyDocument <<<"$cur")" "$trust"; then
          radosgw-admin role-trust-policy modify --account-id="$A" --role-name="$name" \
            --assume-role-policy-doc="$trust" >/dev/null
          echo "$name: trust policy updated"
        fi
        if ! same "$(jq -r '.PermissionPolicies[]? | select(.PolicyName == "bucket") | .PolicyValue' <<<"$cur")" "$policy"; then
          radosgw-admin role-policy put --account-id="$A" --role-name="$name" \
            --policy-name=bucket --policy-doc="$policy" >/dev/null
          echo "$name: permission policy updated"
        fi
        for extra in $(jq -r '.PermissionPolicies[]? | select(.PolicyName != "bucket") | .PolicyName' <<<"$cur"); do
          radosgw-admin role-policy delete --account-id="$A" --role-name="$name" --policy-name="$extra" >/dev/null
          echo "$name: removed unmanaged policy $extra"
        done
      done < <(jq -c '.[]' "$DESIRED")

      for name in $(radosgw-admin role list --account-id="$A" --path-prefix="$MANAGED" | jq -r '.[].RoleName'); do
        jq -e --arg n "$name" 'any(.[]; .name == $n)' "$DESIRED" >/dev/null && continue
        for p in $(radosgw-admin role-policy list --account-id="$A" --role-name="$name" | jq -r '.[]'); do
          radosgw-admin role-policy delete --account-id="$A" --role-name="$name" --policy-name="$p" >/dev/null
        done
        radosgw-admin role delete --account-id="$A" --role-name="$name" >/dev/null
        echo "$name: deleted (no longer declared)"
      done

      # Hash before version: a run that dies in between leaves an older
      # version with the new hash, which only lets a newer generation through.
      state setxattr "$OBJ" hash "$HASH"
      state setxattr "$OBJ" version "$VERSION"
    '';
  };

  unit = {
    description = "Reconcile RGW STS roles";
    wants = [ "ceph-mon.target" ];
    after = [ "ceph-mon.target" "network-online.target" ];
    serviceConfig = {
      Type = "oneshot";
      ExecStart = lib.getExe reconcile;
    };
  };
in
{
  options.services.rgwRoles.version = lib.mkOption {
    type = lib.types.ints.positive;
    description = "Version of the role set in apps. Bump it with every change to apps.";
  };
  options.services.rgwRoles.apps = lib.mkOption {
    description = "RGW STS roles, keyed by role name.";
    default = { };
    type = lib.types.attrsOf (lib.types.submodule ({ config, ... }: {
      options = {
        namespace = lib.mkOption { type = lib.types.nullOr lib.types.str; default = null; };
        serviceAccount = lib.mkOption { type = lib.types.nullOr lib.types.str; default = null; };
        spiffeID = lib.mkOption {
          type = lib.types.strMatching "spiffe://${lib.escapeRegex trustDomain}/.+";
          default = "spiffe://${trustDomain}/ns/${config.namespace}/sa/${config.serviceAccount}";
          defaultText = "spiffe://home.garvey.sh/ns/<namespace>/sa/<serviceAccount>";
          description = "The JWT-SVID subject the role trusts. Set it, or namespace and serviceAccount for a pod.";
        };
        bucketPrefix = lib.mkOption {
          type = lib.types.nullOr (lib.types.strMatching "[a-z0-9][a-z0-9.-]{2,}");
          description = "The app may create and use every bucket whose name starts with this. null (read-only roles only): every bucket.";
        };
        access = lib.mkOption {
          type = lib.types.enum [ "readwrite" "create" "readonly" ];
          default = "readwrite";
          description = "readonly: get and list objects only, no writes, no bucket creation. create: readonly plus PutObject (no delete).";
        };
        keyPrefix = lib.mkOption {
          type = lib.types.nullOr (lib.types.strMatching "[A-Za-z0-9][A-Za-z0-9._/-]*/");
          default = null;
          description = "Read-only roles only: bucketPrefix is then one bucket's exact name, and the role reaches only its objects under this key prefix (ending in /).";
        };
      };
    }));
  };

  config = {
    # The apps. Adding one: an entry here, bump the version, deploy a Ceph node
    # (joor, zah or frul; the others pick it up on their deploy), then give the
    # app the role's ARN,
    # arn:aws:iam::RGW77873637642885287:role/nix-managed/<name> (the path is
    # part of the ARN). Bump the version with every change to apps, or the
    # reconciler refuses it.
    services.rgwRoles.version = 8;
    services.rgwRoles.apps = {
      # The celler Nix binary cache (k8s/manifests/celler).
      celler = { namespace = "celler"; serviceAccount = "celler"; bucketPrefix = "celler"; };
      # Forgejo (k8s/manifests/forgejo) keeps attachments, LFS objects, archives
      # and avatars in the bucket `forgejo`, which it creates at its first start.
      forgejo = { namespace = "forgejo"; serviceAccount = "forgejo"; bucketPrefix = "forgejo"; };
      # The agents worker's archive of pi's session files (k8s/manifests/agents).
      agents-worker = { namespace = "agents"; serviceAccount = "agents-worker"; bucketPrefix = "agent-sessions"; };
      # The Ceph backup worker (k8s/manifests/ceph-backup) reads every bucket.
      ceph-backup = { namespace = "ceph-backup"; serviceAccount = "ceph-backup-worker"; access = "readonly"; bucketPrefix = null; };
      # The static pages server (k8s/manifests/pages) reads the bucket `pages`;
      # uploads use the RGW user pages-upload, not a role.
      pages = { namespace = "pages"; serviceAccount = "pages"; bucketPrefix = "pages"; access = "readonly"; };
      # The WoW books statements (k8s/manifests/wow-books) read the ledger in
      # the bucket `wow-books`; uploads use the RGW user wow-books-upload.
      wow-books = { namespace = "wow-books"; serviceAccount = "wow-books"; bucketPrefix = "wow-books"; access = "readonly"; };
      # The pages MCP server (k8s/manifests/mcp-pages) lists, reads and adds
      # pages; it may not delete them.
      pages-mcp = { namespace = "mcp-pages"; serviceAccount = "mcp-pages"; bucketPrefix = "pages"; access = "create"; };
      # The WoW Forever auction collector (k8s/manifests/mcp-wow-ah) adds
      # snapshots to the bucket `wow-ah`, kept forever, so it may not delete.
      wow-ah-collector = { namespace = "mcp-wow-ah"; serviceAccount = "wow-ah-collector"; bucketPrefix = "wow-ah"; access = "create"; };
      # The auction API (k8s/manifests/mcp-wow-ah) reads them, as
      # ServiceAccount mcp-wow-ah.
      wow-ah-mcp = { namespace = "mcp-wow-ah"; serviceAccount = "mcp-wow-ah"; bucketPrefix = "wow-ah"; access = "readonly"; };
      # The WoW Forever game data service (k8s/manifests/wow-gamedata) adds
      # forever-db releases and their Parquet tables to the bucket
      # `wow-gamedata`, kept forever, and overwrites current.json and
      # status.json there.
      wow-gamedata = { namespace = "wow-gamedata"; serviceAccount = "wow-gamedata"; bucketPrefix = "wow-gamedata"; access = "create"; };
      # The same pod reads the collector's recipes in `wow-ah`. A role has one
      # prefix, so this is a second role trusting the same identity; the pod
      # assumes each with its own role ARN.
      wow-gamedata-wow-ah = { namespace = "wow-gamedata"; serviceAccount = "wow-gamedata"; bucketPrefix = "wow-ah"; access = "readonly"; };
      # The WoW Forever knowledge corpus worker (k8s/manifests/wow-corpus) adds
      # client snapshots, documents and claims to the bucket `wow-corpus`, kept
      # forever, and overwrites only its state/ files there.
      wow-corpus = { namespace = "wow-corpus"; serviceAccount = "wow-corpus"; bucketPrefix = "wow-corpus"; access = "create"; };
      # The browser-sessions MCP (k8s/manifests/mcp-browser) keeps each session's
      # downloads in the bucket `browser-downloads` when the session ends, and
      # sets the bucket's 30-day expiry.
      browser-sessions = { namespace = "mcp-browser"; serviceAccount = "browser-sessions"; bucketPrefix = "browser-downloads"; };
      # equipment-business (that repo's deploy/k8s): create-only access to the
      # bucket `equipment-business`, kept forever. The bucket was made by hand
      # (k8s/manifests/mcp-wow-ah/README.md shows how): a create-only role
      # cannot make it.
      eqb-collector = { namespace = "equipment-business"; serviceAccount = "eqb-collector"; bucketPrefix = "equipment-business"; access = "create"; };
      # The same service account reads the browser sessions' downloads, and
      # the outbox files of browse tasks only.
      eqb-collector-downloads = { namespace = "equipment-business"; serviceAccount = "eqb-collector"; bucketPrefix = "browser-downloads"; access = "readonly"; };
      eqb-collector-outbox = { namespace = "equipment-business"; serviceAccount = "eqb-collector"; bucketPrefix = "agent-sessions"; keyPrefix = "browser/"; access = "readonly"; };
      # lydia's daily Home Assistant backup (modules/services/home-assistant-backup.nix).
      homeassistant-backup = { spiffeID = "spiffe://home.garvey.sh/host/lydia/homeassistant-backup"; bucketPrefix = "homeassistant-backup"; };
      # The flake-bot worker on wabbajack (ait nix-b77Zn) owns the bucket
      # `flake-bot`, whose manifest.json names each host's latest prebuilt dev
      # system. The worker creates the bucket and gives it a policy letting
      # anyone read manifest.json, so hosts fetch it without credentials; the
      # repo is public and the systems come from celler, signature-checked.
      flake-bot = { spiffeID = "spiffe://home.garvey.sh/host/wabbajack/flake-bot"; bucketPrefix = "flake-bot"; };
    };

    assertions = [{
      assertion = overlaps == [ ];
      message = "rgw-roles.nix: bucket prefixes overlap: ${lib.concatStringsSep "; " overlaps}";
    }] ++ lib.mapAttrsToList (name: app: {
      assertion = app.bucketPrefix != null || app.access == "readonly";
      message = "rgw-roles.nix: ${name} has no bucketPrefix; only a readonly role may reach every bucket.";
    }) cfg.apps ++ lib.mapAttrsToList (name: app: {
      assertion = app.keyPrefix == null || (app.access == "readonly" && app.bucketPrefix != null);
      message = "rgw-roles.nix: ${name} has a keyPrefix; that needs access = \"readonly\" and a bucket in bucketPrefix.";
    }) cfg.apps;

    environment.systemPackages = [ reconcile ];

    # rgw-roles runs on every switch that changes the declared roles (its
    # ExecStart embeds them, so the unit changes and is restarted).
    # rgw-roles-drift runs the same daily, to undo hand edits; it is separate
    # because a timer cannot re-run a oneshot that RemainAfterExit keeps active.
    systemd.services.rgw-roles = unit // {
      wantedBy = [ "multi-user.target" ];
      serviceConfig = unit.serviceConfig // { RemainAfterExit = true; };
    };
    systemd.services.rgw-roles-drift = unit;
    systemd.timers.rgw-roles-drift = {
      wantedBy = [ "timers.target" ];
      timerConfig = { OnCalendar = "daily"; RandomizedDelaySec = "1h"; Persistent = true; };
    };
  };
}
