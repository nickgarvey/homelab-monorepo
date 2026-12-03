# home-manager wiring for the ngarvey user, integrated as a NixOS module so it
# activates as part of nixos-rebuild (no standalone `home-manager switch`).
# Imported by modules/desktop/common-workstation.nix, so it is active on every
# workstation. All home-manager config lives here; desktop-environment-specific
# blocks are gated on the relevant NixOS option (e.g. programs.umbriel.enable) so
# a host that does not run Umbriel gets no Umbriel config.
#
# Convention: home-manager manages config files ONLY (via xdg.configFile, sourced
# verbatim from dotfiles/); the programs themselves are installed system-wide via
# environment.systemPackages, not by home-manager. One exception keeps its own
# home-manager config out of this file: modules/desktop/wow/addons.nix installs
# the WoW Forever addons on talos, so all of it can be removed as one directory.
{ config, lib, inputs, ... }:

{
  imports = [ inputs.home-manager.nixosModules.home-manager ];

  home-manager.useGlobalPkgs = true;
  home-manager.useUserPackages = true;
  home-manager.extraSpecialArgs = { inherit inputs; };
  # Rename pre-existing unmanaged dotfiles (e.g. ~/.config/umbriel/config.toml)
  # instead of aborting activation when HM first takes them over.
  home-manager.backupFileExtension = "hmbak";

  home-manager.users.ngarvey = { pkgs, lib, ... }: lib.mkMerge [
    {
      home.stateVersion = "25.11";

      xdg.configFile."nvim/init.lua".source = ./dotfiles/nvim/init.lua;
      xdg.configFile."ghostty/config".source = ./dotfiles/ghostty/config;
    }

    # Umbriel + noctalia home config, only on hosts that run Umbriel (talos,
    # dovahkiin). Both programs watch their config directories and reload when
    # a deploy relinks these files, so no restart hook is needed.
    (lib.mkIf config.programs.umbriel.enable (let
      noctaliaHostConfig = config.homelab.noctalia.hostConfig;
      noctaliaConfig = pkgs.runCommandLocal "noctalia-config" { } ''
        mkdir "$out"
        cp ${./dotfiles/noctalia/config.toml} "$out/config.toml"
        ${lib.optionalString (noctaliaHostConfig != "") ''
          cp ${pkgs.writeText "noctalia-host.toml" noctaliaHostConfig} "$out/host.toml"
        ''}
        HOME=$TMPDIR ${lib.getExe config.programs.noctalia.package} \
          config validate "$out" 2>&1 | tee "$TMPDIR/log"
        if [ "''${PIPESTATUS[0]}" -ne 0 ] || grep -q WARN "$TMPDIR/log"; then exit 1; fi
      '';
    in {
      # Umbriel compositor config, with the host's output tables appended. It
      # must pass `umbriel config validate`, which also fails on warnings
      # (unknown keys or actions), so a bad config fails nixos-rebuild instead
      # of being deployed: at startup Umbriel would fall back to its default
      # config. The validation derivation is a dependency of the activated
      # system, so the check cannot be skipped on deploy.
      xdg.configFile."umbriel/config.toml".source =
        let outputs = pkgs.writeText "umbriel-outputs.toml" config.homelab.umbriel.outputs;
        in pkgs.runCommandLocal "umbriel-config.toml" { } ''
          cat ${./dotfiles/umbriel/config.toml} ${outputs} > "$out"
          HOME=$TMPDIR ${lib.getExe config.programs.umbriel.package} config validate -c "$out"
        '';

      # noctalia shell config: the shared config.toml plus, when the host sets
      # homelab.noctalia.hostConfig, a host.toml that noctalia merges with it.
      # Both are validated together as a directory. `noctalia config validate`
      # exits 0 on warnings such as an unknown setting, so any WARN line fails
      # the build too.
      xdg.configFile."noctalia/config.toml".source = "${noctaliaConfig}/config.toml";
      xdg.configFile."noctalia/host.toml" = lib.mkIf (noctaliaHostConfig != "") {
        source = "${noctaliaConfig}/host.toml";
      };
    }))
  ];
}
