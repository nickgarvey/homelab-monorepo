# wow outputs: the update-wow-addons app, which flake-bot's WowAddonUpdate runs on dev daily to re-pin outdated addons in ./addons.json. Imported by the root flake.nix.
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
  # commit subject then its body, exit 0 (done), 1 (done, but something needs
  # a person: an addon failing to update for a week) or anything else
  # (failed). The subject names what changed in the lock: updates, addons
  # that started failing, addons that recovered.
  update = pkgs.writeShellApplication {
    name = "update-wow-addons";
    runtimeInputs = [ wow-addon-pin pkgs.coreutils pkgs.gnused ];
    text = ''
      log=$(mktemp)
      trap 'rm -f "$log"' EXIT
      rc=0
      wow-addon-pin update >"$log" || rc=$?
      list() { paste -sd, | sed 's/,/, /g'; }
      parts=()
      updated=$(sed -n 's/^updated \([^:]*\): .* -> \(.*\)$/\1 \2/p' "$log" | list)
      failing=$(sed -n 's/^failing \([^ ]*\) since .*/\1/p' "$log" | list)
      recovered=$(sed -n 's/^recovered \([^ ]*\) .*/\1/p' "$log" | list)
      [[ -z "$updated" ]] || parts+=("update $updated")
      [[ -z "$failing" ]] || parts+=("$failing failing")
      [[ -z "$recovered" ]] || parts+=("$recovered recovered")
      if (( ''${#parts[@]} )); then
        (IFS=';'; echo "wow: ''${parts[*]}" | sed 's/;/; /g')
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
