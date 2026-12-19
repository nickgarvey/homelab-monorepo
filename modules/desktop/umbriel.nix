# The Umbriel Wayland compositor session, with the noctalia shell (bar, launcher, notifications, clipboard history) and the Luciole file manager.

{ config, lib, pkgs, inputs, ... }:

let
  # Puts kanata on the layer without home-row mods once a game window (a
  # gamescope window, or a Steam/Proton game, app_id steam_app_<id>) has
  # kept focus for 2s, and back on the home-row layer as soon as anything
  # else has focus, so passing through a game while switching windows leaves
  # home-row mods on. It follows Umbriel's window events (`active` marks the
  # one focused window) and only sends a layer change when that choice flips,
  # so the manual layer toggle key still works in between.
  kanata-gamescope-layer = pkgs.writeShellApplication {
    name = "kanata-gamescope-layer";
    runtimeInputs = [ config.programs.umbriel.package pkgs.jq ];
    text = ''
      port=${toString config.services.kanata.keyboards.keyboard.port}
      delay_us=2000000
      last=""
      deadline=""  # when the pending switch to the game layer fires, in µs

      set_layer() {
        if [ "$1" != "$last" ] && exec 3<>"/dev/tcp/127.0.0.1/$port"; then
          printf '{"ChangeLayer":{"new":"%s"}}\n' "$1" >&3
          exec 3>&-
          last=$1
        fi
      }

      umbriel subscribe windows \
        | jq --unbuffered -r '[.data[]? | select(.active)][0].app_id // ""' \
        | while :; do
            rc=0
            if [ -n "$deadline" ]; then
              left=$((deadline - ''${EPOCHREALTIME/./}))
              if [ "$left" -le 0 ]; then
                set_layer qwerty-nohomerow
                deadline=""
                continue
              fi
              printf -v timeout '%d.%06d' $((left / 1000000)) $((left % 1000000))
              read -r -t "$timeout" app || rc=$?
              if [ "$rc" -gt 128 ]; then continue; fi  # timed out: fire on the next pass
            else
              read -r app || rc=$?
            fi
            if [ "$rc" -ne 0 ]; then exit 1; fi  # the event stream ended; systemd restarts us

            if [ "$app" = gamescope ] || [[ "$app" == steam_app_* ]]; then
              if [ "$last" != qwerty-nohomerow ] && [ -z "$deadline" ]; then
                deadline=$((''${EPOCHREALTIME/./} + delay_us))
              fi
            else
              deadline=""
              set_layer qwerty-homerow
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

  options.homelab.noctalia.hostConfig = lib.mkOption {
    type = lib.types.lines;
    default = "";
    description = ''
      Host-specific noctalia settings in TOML, installed as
      ~/.config/noctalia/host.toml beside the shared
      modules/home/dotfiles/noctalia/config.toml. noctalia merges every *.toml
      in that directory, so a host sets only what it changes and must not
      repeat a table the shared file has.
    '';
  };

  imports = [ inputs.luciole.nixosModules.default ];

  config = {
    # Umbriel brings its session units (start-umbriel -> umbriel.service ->
    # umbriel-session.target -> graphical-session.target), its portal, and
    # XWayland (the package puts Xwayland on its PATH).
    programs.umbriel.enable = true;
    # Umbriel's wlroots refuses selection requests from its own Xwayland
    # transfer windows, which otherwise loop forever and hang the session.
    programs.umbriel.package = pkgs.umbriel.override {
      wlroots_0_20 = pkgs.wlroots_0_20.overrideAttrs (old: {
        patches = (old.patches or [ ]) ++ [
          ../../patches/wlroots-xwm-refuse-self-selection-request.patch
        ];
      });
    };

    # noctalia runs as a user service bound to graphical-session.target, so
    # systemd restarts it if it crashes. recommendedServices stays off:
    # NetworkManager comes from modules/networking/network-manager.nix, and
    # bluetooth is enabled per host.
    programs.noctalia = {
      enable = true;
      systemd.enable = true;
    };

    systemd.user.services.kanata-gamescope-layer = {
      description = "Switch kanata layers when a game window has focus";
      wantedBy = [ "graphical-session.target" ];
      partOf = [ "graphical-session.target" ];
      after = [ "graphical-session.target" ];
      serviceConfig = {
        ExecStart = lib.getExe kanata-gamescope-layer;
        Restart = "always";
        RestartSec = 2;
      };
    };

    # Luciole, noctalia's file manager. Its package registers
    # org.freedesktop.FileManager1, which noctalia's "Show in folder" calls,
    # and its desktop entry handles folders. GVfs gives it Trash and network
    # locations.
    programs.luciole.enable = true;
    services.gvfs.enable = true;
    xdg.mime.defaultApplications."inode/directory" = "dev.noctalia.luciole.desktop";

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
