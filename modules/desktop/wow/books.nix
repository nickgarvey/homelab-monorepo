# Upload of the bank alt's books (a Beancount ledger), hourly and after each /reload or logout, to the RGW bucket wow-books, where the wow-books service (k8s/manifests/wow-books) reads them for its financial statements.
# Imported by ./addons.nix.
#
# `wow-trade books --upload` builds the ledger from what is in the bucket (the
# newest game save with the Journalator logs and the holdings snapshot, the
# plans, the estimates and the gaps; packages/wow-trade/bucket.go) and the
# collector's floors in ~/wow-ah (which wow-advice syncs at :40), and puts
# it in the bucket as the RGW user wow-books-upload (profile wow-books in
# ~/.aws/credentials, write access to that bucket only), then asks the
# server to load it at once (POST /refresh); the server also polls every
# 2 minutes, so a failed request only delays the statements.
#
# wow-books-on-save starts the upload 5 s after the game saves
# Journalator.lua (at /reload or logout), so a reload shows on the
# statements within seconds instead of at the next :50. It watches every
# account's SavedVariables directory, so no account name is written here.
#
# wow-saves uploads the saved data the books are built from (the Journalator
# logs and our addon's) to s3://wow-books/saves/, named by the save's UTC time
# and never expired: the game keeps only one earlier version. Every wow-books
# start runs it first, so the hourly one retries a failed upload; the same
# save gets the same name. Once a day it also uploads the whole WTF directory
# (every addon's data, Auctionator's scans among them) to daily/.
{ lib, pkgs, inputs, ... }:
let
  wow-trade = inputs.self.packages.${pkgs.stdenv.hostPlatform.system}.wow-trade;
  # Under $HOME.
  wtf = ".local/share/Steam/steamapps/compatdata/2762441279/pfx/drive_c/Program Files (x86)/World of Warcraft/_forever_/WTF";
in
{
  systemd.user.services.wow-books = {
    description = "Upload the WoW bank alt's books for the wow-books statements";
    unitConfig.ConditionUser = "ngarvey";
    wants = [ "wow-saves.service" ];
    after = [ "wow-saves.service" ];
    serviceConfig.Type = "oneshot";
    script = ''
      ${lib.getExe wow-trade} books --upload > /dev/null
      ${lib.getExe pkgs.curl} -fsS --max-time 150 -X POST https://wow-books.home.garvey.sh/refresh ||
        echo "wow-books did not load the new books now; it will at its next poll" >&2
    '';
  };
  systemd.user.services.wow-saves = {
    description = "Upload the latest WoW game save";
    unitConfig.ConditionUser = "ngarvey";
    serviceConfig.Type = "oneshot";
    path = [ pkgs.awscli2 pkgs.coreutils pkgs.findutils pkgs.gnutar pkgs.zstd ];
    environment = {
      AWS_PROFILE = "wow-books";
      AWS_DEFAULT_REGION = "default";
      AWS_REQUEST_CHECKSUM_CALCULATION = "when_required";
    };
    script = ''
      set -o pipefail
      cd "$HOME/${wtf}/Account"
      logs=(*/SavedVariables/Journalator.lua)
      [ -e "''${logs[0]}" ] || exit 0
      newest=$(stat -c %Y "''${logs[@]}" | sort -n | tail -1)
      name=$(date -u -d "@$newest" +%Y/%m/%Y%m%dT%H%M%SZ).tar.zst
      tmp=$(mktemp -d)
      trap 'rm -rf "$tmp"' EXIT
      find . -path '*/SavedVariables/*' \( -name Journalator.lua -o -name AuctionatorNeutralHouse.lua \) -print0 |
        tar --null -T - -cf - | zstd -q -o "$tmp/save"
      s3() { aws --endpoint-url https://rgw.home.garvey.sh s3 "$@"; }
      s3 cp --only-show-errors --content-type application/zstd "$tmp/save" "s3://wow-books/saves/$name"
      day=daily/$(date -u +%Y-%m-%d).tar.zst
      if [ -z "$(s3 ls "s3://wow-books/$day" || true)" ]; then
        tar -C ../.. --exclude='*.bak' --exclude='*.old' -cf - WTF | zstd -q -o "$tmp/day"
        s3 cp --only-show-errors --content-type application/zstd "$tmp/day" "s3://wow-books/$day"
      fi
    '';
  };
  systemd.user.timers.wow-books = {
    wantedBy = [ "timers.target" ];
    unitConfig.ConditionUser = "ngarvey";
    timerConfig = {
      OnCalendar = "*:50";
      OnStartupSec = "5min";
      Persistent = true;
    };
  };
  systemd.user.services.wow-books-on-save = {
    description = "Upload the WoW bank alt's books after each game save";
    wantedBy = [ "default.target" ];
    unitConfig.ConditionUser = "ngarvey";
    serviceConfig = {
      Restart = "always";
      RestartSec = "10s";
    };
    path = [ pkgs.inotify-tools pkgs.systemd pkgs.coreutils ];
    script = ''
      wtf="$HOME/${wtf}"
      # The game makes these directories at its first save; wait for them.
      while :; do
        dirs=("$wtf"/Account/*/SavedVariables)
        [ -d "''${dirs[0]}" ] && break
        sleep 60
      done
      inotifywait -m -q -e close_write,moved_to --format %f "''${dirs[@]}" |
        while read -r f; do
          [ "$f" = Journalator.lua ] || continue
          # Let the rest of the save finish, then drop its events.
          sleep 5
          while read -r -t 0.5 _; do :; done
          systemctl --user start --no-block wow-books
        done
    '';
  };
}
