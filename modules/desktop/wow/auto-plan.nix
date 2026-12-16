# Writes the WoW trading plan without a Claude session: after each game save, `wow-trade autoplan` plans at 110 when the bank alt has scanned the Alliance auction house since the last plan it wrote, and otherwise rewrites the advice so buys since the plan are priced (packages/wow-trade/autoplan.go).
# Imported by ./addons.nix.
#
# The user scans at the Stormwind auctioneer for the bargain list and
# /reloads; the plan is written while they buy the bargains, the "WoW plan
# written" notification says to /reload for the buy list (which also loads
# the advice for the bargains bought by then; any later save refreshes it
# again), and a failed
# freshness gate notifies what to refresh instead (the user's rules,
# 2026-12-14). Other characters' scans and Booty Bay scans start nothing.
#
# The plan runs beside the game, so it runs at idle CPU and IO priority. The
# gear model, its slow part, reruns hourly in wow-bargain-table instead.
# wow-auto-plan-on-save watches every account's SavedVariables directory, as
# wow-books-on-save does, so no account name is written here.
{ lib, pkgs, inputs, ... }:
let
  wow-trade = inputs.self.packages.${pkgs.stdenv.hostPlatform.system}.wow-trade;
in
{
  systemd.user.services.wow-auto-plan = {
    description = "Write the WoW trading plan after a new scan of the Alliance auction house";
    unitConfig.ConditionUser = "ngarvey";
    serviceConfig = {
      Type = "oneshot";
      Nice = 19;
      CPUSchedulingPolicy = "idle";
      IOSchedulingClass = "idle";
    };
    script = ''
      ${lib.getExe wow-trade} autoplan
    '';
  };
  systemd.user.services.wow-auto-plan-on-save = {
    description = "Start wow-auto-plan after each WoW game save";
    wantedBy = [ "default.target" ];
    unitConfig.ConditionUser = "ngarvey";
    serviceConfig = {
      Restart = "always";
      RestartSec = "10s";
    };
    path = [ pkgs.inotify-tools pkgs.systemd pkgs.coreutils ];
    script = ''
      wtf="$HOME/.local/share/Steam/steamapps/compatdata/2762441279/pfx/drive_c/Program Files (x86)/World of Warcraft/_forever_/WTF"
      # The game makes these directories at its first save; wait for them.
      while :; do
        dirs=("$wtf"/Account/*/SavedVariables)
        [ -d "''${dirs[0]}" ] && break
        sleep 60
      done
      inotifywait -m -q -e close_write,moved_to --format %f "''${dirs[@]}" |
        while read -r f; do
          [ "$f" = AuctionatorNeutralHouse.lua ] || continue
          # Let the rest of the save (Journalator, Auctionator) finish, then
          # drop its events.
          sleep 5
          while read -r -t 0.5 _; do :; done
          systemctl --user start --no-block wow-auto-plan
        done
    '';
  };
}
