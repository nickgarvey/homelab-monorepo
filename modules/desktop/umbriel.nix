# The Umbriel Wayland compositor session, with the noctalia shell (bar, launcher, notifications, clipboard history).

{ config, lib, pkgs, ... }:

let
  # Puts kanata on the layer without home-row mods while a gamescope window
  # has focus, and back on the home-row layer when anything else does. It
  # follows Umbriel's window events (`active` marks the one focused window)
  # and only sends a layer change when that choice flips, so the manual
  # layer toggle key still works in between.
  kanata-gamescope-layer = pkgs.writeShellApplication {
    name = "kanata-gamescope-layer";
    runtimeInputs = [ config.programs.umbriel.package pkgs.jq ];
    text = ''
      last=""
      umbriel subscribe windows \
        | jq --unbuffered -r '[.data[]? | select(.active)][0].app_id // ""' \
        | while read -r app; do
            if [ "$app" = gamescope ]; then want=qwerty-nohomerow; else want=qwerty-homerow; fi
            [ "$want" = "$last" ] && continue
            if exec 3<>/dev/tcp/127.0.0.1/${toString config.services.kanata.keyboards.keyboard.port}; then
              printf '{"ChangeLayer":{"new":"%s"}}\n' "$want" >&3
              exec 3>&-
              last=$want
            fi
          done
    '';
  };
in
{
  options.homelab.umbriel.outputs = lib.mkOption {
    type = lib.types.lines;
    default = "";
    description = ''
      Host-specific Umbriel `[output."..."]` tables in TOML, appended to the
      shared modules/home/dotfiles/umbriel/config.toml at build time, so each
      workstation pins its own monitor mode and scale. Name outputs by
      connector (`eDP-1`) or by the "<make> <model> <serial>" identity that
      `umbriel outputs` prints.
    '';
  };

  config = {
    # Umbriel brings its session units (start-umbriel -> umbriel.service ->
    # umbriel-session.target -> graphical-session.target), its portal, and
    # XWayland (the package puts Xwayland on its PATH).
    programs.umbriel.enable = true;

    # noctalia runs as a user service bound to graphical-session.target, so
    # systemd restarts it if it crashes. recommendedServices stays off:
    # NetworkManager comes from modules/networking/network-manager.nix, and
    # bluetooth is enabled per host.
    programs.noctalia = {
      enable = true;
      systemd.enable = true;
    };

    systemd.user.services.kanata-gamescope-layer = {
      description = "Switch kanata layers when a gamescope window has focus";
      wantedBy = [ "graphical-session.target" ];
      partOf = [ "graphical-session.target" ];
      after = [ "graphical-session.target" ];
      serviceConfig = {
        ExecStart = lib.getExe kanata-gamescope-layer;
        Restart = "always";
        RestartSec = 2;
      };
    };

    # Battery and charging state for noctalia's battery widget.
    services.upower.enable = true;

    # Secret Service for helium's saved passwords and noctalia's clipboard
    # history key (storage.key_source = "secret-service").
    services.gnome.gnome-keyring.enable = true;

    environment.systemPackages = with pkgs; [
      pavucontrol         # PulseAudio volume/mixer GUI
      gnome-themes-extra  # provides the Adwaita-dark GTK theme (dark mode)
    ];

    # Dark mode. Chromium-based apps (helium) and libadwaita/GTK4 read the
    # color-scheme preference via the XDG portal (xdg-desktop-portal-gtk's
    # Settings interface), which is backed by this dconf key; gtk-theme +
    # GTK_THEME cover older GTK3 apps.
    programs.dconf = {
      enable = true;
      profiles.user.databases = [{
        settings."org/gnome/desktop/interface" = {
          color-scheme = "prefer-dark";
          gtk-theme = "Adwaita-dark";
          cursor-theme = "Adwaita";
          cursor-size = lib.gvariant.mkInt32 24;
        };
      }];
    };
    environment.sessionVariables.GTK_THEME = "Adwaita:dark";

    # Cursor theme, the same one the greeter uses. Umbriel (wlroots) loads it
    # from XCURSOR_THEME and passes it on to X11 apps through XSETTINGS;
    # without it wlroots draws its built-in fallback arrow, upscaled on
    # scaled outputs. The dconf keys above cover GTK and portal apps.
    environment.sessionVariables.XCURSOR_THEME = "Adwaita";
    environment.sessionVariables.XCURSOR_SIZE = "24";

    # Noctalia Greeter: a graphical greetd greeter, running in its own bundled
    # wlroots compositor. It lists the sessions under XDG_DATA_DIRS
    # (services.displayManager.sessionData, which holds umbriel.desktop) and
    # starts the chosen one through greetd. The module enables greetd,
    # AccountsService (the user list) and polkit. Only one DM can own seat0.
    services.displayManager.noctalia-greeter = {
      enable = true;
      cursorTheme = {
        package = pkgs.adwaita-icon-theme;
        name = "Adwaita";
      };
      # Written to /var/lib/noctalia-greeter/greeter.toml on every activation.
      settings = {
        session.default = "umbriel";  # the .desktop file name
        user.default = "ngarvey";
        appearance.theme_mode = "dark";
      };
    };
  };
}
