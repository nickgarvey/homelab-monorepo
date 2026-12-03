# wow outputs: the update-wow-addons app, which flake-bot's UpdaterRun runs on dev daily to re-pin outdated addons in ./addons.json. Imported by the root flake.nix.
{ self, nixpkgs, ... }:
let
  system = "x86_64-linux";
  pkgs = nixpkgs.legacyPackages.${system};
  wow-addon-pin = import ./pin.nix {
    inherit pkgs;
    nix = pkgs.nix;
    inherit (self.packages.${system}) wow-addons;
  };

  # flake-bot's updater contract: run in the repo, edit files, print the
  # commit subject then its body, exit 0 (done), 1 (done, something held
  # back) or anything else (failed).
  update = pkgs.writeShellApplication {
    name = "update-wow-addons";
    runtimeInputs = [ wow-addon-pin pkgs.coreutils pkgs.gnused ];
    text = ''
      log=$(mktemp)
      trap 'rm -f "$log"' EXIT
      rc=0
      wow-addon-pin update >"$log" || rc=$?
      updated=$(sed -n 's/^updated \([^:]*\): .* -> \(.*\)$/\1 \2/p' "$log" | paste -sd, | sed 's/,/, /g')
      if [[ -n "$updated" ]]; then
        echo "wow: update $updated"
      else
        echo "wow: no addon updates"
      fi
      echo
      cat "$log"
      exit "$rc"
    '';
  };
in
{
  apps.${system}.update-wow-addons = {
    type = "app";
    program = pkgs.lib.getExe update;
    meta.description = "Re-pin outdated WoW addons in modules/desktop/wow/addons.json";
  };
}
