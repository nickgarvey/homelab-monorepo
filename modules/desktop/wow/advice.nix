# Hourly refresh of the AuctionatorNeutralHouse_Advice WoW addon: what to do with each item the bank alt holds (list on which house at what price, or stop), for the bag rings, tooltips and post check (packages/wow-trade advice).
# Imported by ./addons.nix.
#
# `wow-trade sync` copies the collector's data to ~/wow-ah with the read-only
# wow-ah profile in ~/.aws/credentials; `wow-trade advice --write` reads it
# with the bank alt's holdings and Journalator logs (saved by the game at
# /reload or logout) and the plan records, and writes the addon. wow-trade
# plan and flags write it too. WoW reads it at login or /reload. Runs after
# the collector publishes (around :26) and after wow-addon-data (:35).
{ lib, pkgs, inputs, ... }:
let
  wow-trade = inputs.self.packages.${pkgs.stdenv.hostPlatform.system}.wow-trade;
in
{
  systemd.user.services.wow-advice = {
    description = "Write the WoW trading advice (bag rings, tooltips, post check) as an addon";
    unitConfig.ConditionUser = "ngarvey";
    serviceConfig.Type = "oneshot";
    script = ''
      ${lib.getExe wow-trade} sync
      ${lib.getExe wow-trade} advice --write > /dev/null
    '';
  };
  systemd.user.timers.wow-advice = {
    wantedBy = [ "timers.target" ];
    unitConfig.ConditionUser = "ngarvey";
    timerConfig = {
      OnCalendar = "*:40";
      OnStartupSec = "3min";
      Persistent = true;
    };
  };
}
