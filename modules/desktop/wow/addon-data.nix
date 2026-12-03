# Hourly refresh of the AuctionatorNeutralHouse_Data WoW addon: the homelab collector's latest Alliance and Booty Bay prices for the item tooltips (packages/wow-addons).
# Imported by ./addons.nix.
#
# `wow-addons collector-data` reads the newest snapshots of houses 110 and 116
# from s3://wow-ah with the read-only wow-ah profile in ~/.aws/credentials,
# and rewrites the addon's Data.lua only when a snapshot changed. WoW reads it
# at login or /reload. The collector publishes around :26 past the hour.
{ lib, pkgs, inputs, ... }:
let
  wow-addons = inputs.self.packages.${pkgs.stdenv.hostPlatform.system}.wow-addons;
in
{
  systemd.user.services.wow-addon-data = {
    description = "Write the collector's latest WoW auction prices as an addon";
    unitConfig.ConditionUser = "ngarvey";
    serviceConfig = {
      Type = "oneshot";
      ExecStart = "${lib.getExe wow-addons} collector-data";
    };
  };
  systemd.user.timers.wow-addon-data = {
    wantedBy = [ "timers.target" ];
    unitConfig.ConditionUser = "ngarvey";
    timerConfig = {
      OnCalendar = "*:35";
      OnStartupSec = "2min";
      Persistent = true;
    };
  };
}
