# Hourly refresh of the AuctionatorNeutralHouse_Values WoW addon, the bargain table that the addon compares every full Auctionator scan with to make a shopping list of underpriced gear (packages/wow-trade values).
# Imported by ./addons.nix.
#
# `wow-trade values --write` judges the gear model's values.csv (what every
# gear key sells for) by the gear rules and writes the most worth paying for
# each key. It reruns the model (about 2 minutes, on the GPU) when its output
# is over 6 hours old; plan and flags rewrite the table from a newer output.
# Runs after wow-advice (:40), which syncs the collector's data.
{ lib, pkgs, inputs, ... }:
let
  wow-trade = inputs.self.packages.${pkgs.stdenv.hostPlatform.system}.wow-trade;
in
{
  systemd.user.services.wow-bargain-table = {
    description = "Write the WoW bargain table (the most worth paying per gear key) as an addon";
    unitConfig.ConditionUser = "ngarvey";
    serviceConfig.Type = "oneshot";
    script = ''
      ${lib.getExe wow-trade} values --write > /dev/null
    '';
  };
  systemd.user.timers.wow-bargain-table = {
    wantedBy = [ "timers.target" ];
    unitConfig.ConditionUser = "ngarvey";
    timerConfig = {
      OnCalendar = "*:45";
      OnStartupSec = "5min";
      Persistent = true;
    };
  };
}
