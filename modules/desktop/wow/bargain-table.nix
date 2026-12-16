# Hourly refresh of the AuctionatorNeutralHouse_Values WoW addon, the bargain table that the addon compares every full Auctionator scan with to make a shopping list of underpriced gear (packages/wow-trade values), and of AuctionatorNeutralHouse_PriceNet, the gear price network behind the Estimate tooltip line.
# Imported by ./addons.nix.
#
# `wow-trade values --write` judges the gear model's values.csv (what every
# gear key sells for) by the gear rules and writes the most worth paying for
# each key. --refresh reruns the model every hour (1-3 minutes, on the GPU),
# so plan always reuses a recent output (GearReuseAge) and the auto-plan
# after a scan (./auto-plan.nix) never waits for it. It runs at idle CPU and
# IO priority beside the game.
# Each model run also trains the small network the addon runs in game
# (packages/wow-ah/gear-model/nn/addonnet.py) into addon_net.lua, which
# `wow-addons price-net` installs once its test vectors pass in our Lua, and
# only when it changed.
# Runs after wow-advice (:40), which syncs the collector's data.
{ lib, pkgs, inputs, ... }:
let
  packages = inputs.self.packages.${pkgs.stdenv.hostPlatform.system};
in
{
  systemd.user.services.wow-bargain-table = {
    description = "Write the WoW bargain table (the most worth paying per gear key) and the gear price network as addons";
    unitConfig.ConditionUser = "ngarvey";
    serviceConfig = {
      Type = "oneshot";
      Nice = 19;
      CPUSchedulingPolicy = "idle";
      IOSchedulingClass = "idle";
    };
    script = ''
      ${lib.getExe packages.wow-trade} values --write --refresh > /dev/null
      net="''${WOW_TRADE_GEAR_DIR:-$HOME/.cache/wow-trade/gear}/out/addon_net.lua"
      if [ -f "$net" ]; then
        ${lib.getExe packages.wow-addons} price-net "$net"
      fi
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
