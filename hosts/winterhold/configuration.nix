# winterhold: GPD Win Max 2 (HX 370) small gaming laptop, a workstation like dovahkiin plus Handheld Daemon.
{ config, lib, pkgs, inputs, ... }:

{
  imports = [
    ./hardware-configuration.nix
    ../../modules/desktop/common-workstation.nix
    ../../modules/desktop/umbriel.nix
    ../../modules/networking/network-manager.nix
    ../../modules/desktop/upower-overlay.nix
  ];

  boot.loader.systemd-boot.enable = true;
  boot.loader.efi.canTouchEfiVariables = true;

  # The (systemd) initrd unlocks the LUKS root (passphrase or TPM2+PIN) and
  # resumes from hibernation via the HibernateLocation EFI variable that
  # systemd-hibernate writes, so no resume_offset is needed for the swapfile.
  boot.initrd.systemd.tpm2.enable = true;
  boot.initrd.luks.devices.cryptroot.crypttabExtraOpts = [ "tpm2-device=auto" ];

  networking.hostName = "winterhold";

  # Built-in gamepad, back buttons and TDP control (as hhd on CachyOS).
  services.handheld-daemon = {
    enable = true;
    user = "ngarvey";
    ui.enable = true;
    adjustor.enable = true;
  };

  # 8" 2560x1600 panel. Scale 2.0, as KWin used on CachyOS.
  homelab.umbriel.outputs = ''
    [output.eDP-1]
    scale = 2.0
  '';

  # noctalia dock, always shown. No pinned apps: it shows running ones, with a
  # dot under each.
  homelab.noctalia.hostConfig = ''
    [dock]
    enabled = true
    auto_hide = false
    show_dots = true
  '';

  services.fwupd.enable = true;

  hardware.bluetooth = {
    enable = true;
    powerOnBoot = true;
  };

  systemd.sleep.settings.Sleep = {
    AllowSuspend = "yes";
    AllowHibernation = "yes";
    AllowHybridSleep = "no";
    AllowSuspendThenHibernate = "yes";
  };

  system.stateVersion = "27.05";
}
