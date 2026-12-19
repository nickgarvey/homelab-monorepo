# winterhold: GPD Win Max 2 (HX 370) small gaming laptop, a workstation like dovahkiin plus Handheld Daemon.
{ config, lib, pkgs, inputs, ... }:

{
  imports = [
    ./hardware-configuration.nix
    ../../modules/desktop/common-workstation.nix
    ../../modules/desktop/umbriel.nix
    ../../modules/networking/network-manager.nix
    ../../modules/desktop/upower-overlay.nix
    ../../modules/services/pki-dns-cert.nix
    ../../modules/services/spire-agent.nix
  ];

  boot.loader.systemd-boot.enable = true;
  boot.loader.efi.canTouchEfiVariables = true;

  # The (systemd) initrd asks for the TPM2 PIN (or the LUKS passphrase) and
  # resumes from hibernation via the HibernateLocation EFI variable that
  # systemd-hibernate writes, so no resume_offset is needed for the swapfile.
  # The TPM2+PIN key slot (sealed to PCR 7, Secure Boot state) is enrolled by hand:
  #   sudo systemd-cryptenroll --tpm2-device=auto --tpm2-with-pin=yes \
  #     --tpm2-pcrs=7 /dev/disk/by-partlabel/disk-main-luks
  # Re-enroll (add --wipe-slot=tpm2) if a firmware or Secure Boot change
  # makes the PIN stop working; the passphrase in slot 0 always works.

  networking.hostName = "winterhold";

  # Built-in gamepad, back buttons and TDP control (as hhd on CachyOS).
  services.handheld-daemon = {
    enable = true;
    user = "ngarvey";
    ui.enable = true;
    adjustor.enable = true;
  };

  # Workaround for a nixpkgs packaging bug in handheld-daemon.
  #   Upstream: hhd starts its power-profiles-daemon bridge as
  #     `sys.executable -m adjustor.drivers.gpu.ppd`. The Nix wrapper adds hhd's
  #     site-packages only inside the hhd process, so the bare interpreter in the
  #     child cannot import `adjustor` (ModuleNotFoundError) and the bridge never
  #     starts: power-profile switches from the desktop do not reach hhd.
  #   Upstreamable: yes, in nixpkgs (pkgs/by-name/ha/handheld-daemon), e.g. by
  #     exporting PYTHONPATH from the wrapper.
  #     The package also does not install hhd's D-Bus policy, and that policy
  #     covers only the legacy name net.hadess.PowerProfiles, so clients such
  #     as powerprofilesctl get AccessDenied on org.freedesktop.UPower.PowerProfiles.
  #   How: give the service a PYTHONPATH with hhd's own site-packages (which
  #     makePythonPath leaves out, hhd being an application) and its
  #     dependencies, and install a policy for both bus names modelled on hhd's
  #     usr/share/dbus-1/system.d/hhd-net.hadess.PowerProfiles.conf.
  #   Written: 2026-11-29, handheld-daemon 4.1.12. Last checked: 2026-11-29.
  #   Remove when: without this, `journalctl -u handheld-daemon` shows no
  #     ModuleNotFoundError for adjustor.drivers.gpu.ppd and `powerprofilesctl`
  #     can read and set the profile.
  systemd.services.handheld-daemon.environment.PYTHONPATH =
    let
      hhd = config.services.handheld-daemon.package;
      py = pkgs.python3Packages;
    in
    "${hhd}/${py.python.sitePackages}:${py.makePythonPath hhd.dependencies}";

  services.dbus.packages = [
    (pkgs.writeTextDir "share/dbus-1/system.d/hhd-power-profiles.conf" ''
      <!DOCTYPE busconfig PUBLIC
       "-//freedesktop//DTD D-BUS Bus Configuration 1.0//EN"
       "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
      <busconfig>
        <policy user="root">
          <allow own="org.freedesktop.UPower.PowerProfiles"/>
          <allow own="net.hadess.PowerProfiles"/>
        </policy>
        <policy context="default">
          ${lib.concatMapStrings (name: lib.concatMapStrings (iface: ''
            <allow send_destination="${name}" send_interface="${iface}"/>
          '') [ name "org.freedesktop.DBus.Introspectable" "org.freedesktop.DBus.Properties" "org.freedesktop.DBus.Peer" ])
            [ "org.freedesktop.UPower.PowerProfiles" "net.hadess.PowerProfiles" ]}
        </policy>
      </busconfig>
    '')
  ];

  assertions = [{
    # 2027-03-01 UTC. Past it, re-check the nixpkgs package: delete the
    # PYTHONPATH workaround above if fixed, or move this date out deliberately.
    assertion = lib.max inputs.self.lastModified inputs.nixpkgs.lastModified < 1803859200;
    message = "winterhold: the handheld-daemon PYTHONPATH workaround is past its 2027-03-01 review date; check whether nixpkgs fixed the PPD bridge, then remove it or extend the deadline.";
  }];

  # 8" 2560x1600 panel. Scale 2.0, as KWin used on CachyOS.
  homelab.umbriel.outputs = ''
    [output.eDP-1]
    scale = 2.0
  '';

  # noctalia dock on the left edge, always shown. No pinned apps: it shows
  # running ones, with a dot under each. Night Light on a fixed schedule:
  # warm from 21:45 to 05:00.
  homelab.noctalia.hostConfig = ''
    [dock]
    enabled = true
    position = "left"
    auto_hide = false
    show_dots = true

    [nightlight]
    enabled = true

    [location]
    custom_schedule = true
    sunset = "21:45"
    sunrise = "05:00"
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
