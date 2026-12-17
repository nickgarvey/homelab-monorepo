# The wow-ah Go module (WoW Forever auction collector, the auction HTTP API,
# the WoW Forever MCP front end and the shared Battle.net rate limiter) and
# the images of the collector and the API, which k8s/manifests/mcp-wow-ah
# runs, and of the front end (k8s/manifests/mcp-wow-forever). Imported by
# packages/outputs.nix.
{ nixpkgs, system }:
let
  pkgs = import nixpkgs { inherit system; };
  # CUDA (unfree) packages for the gear sell model; torch comes from
  # cache.nixos-cuda.org.
  cpkgs = import nixpkgs { inherit system; config = { allowUnfree = true; cudaSupport = true; }; };
  # XGBoost with CUDA for the RTX 5090 (sm_120) only. No binary cache has the
  # CUDA build: xgboost 3.0.5 does not compile against CUDA 13 (thrust::pair
  # and make_reverse_iterator are gone), so it is built with CUDA 12.9, and
  # for one architecture, about ten times faster than for nixpkgs' ten.
  # Without a usable GPU it trains on the CPU (gear-model/nn/bakeoff.py,
  # xgb_device).
  xgboostCuda = cpkgs.python3Packages.xgboost.override {
    xgboost = (cpkgs.xgboost.override { cudaPackages = cpkgs.cudaPackages_12_9; }).overrideAttrs (o: {
      cmakeFlags = o.cmakeFlags ++ [ "-DCMAKE_CUDA_ARCHITECTURES=120" ];
    });
  };
  package = pkgs.callPackage ./. { };
  root = pkgs.buildEnv {
    name = "wow-ah-root";
    paths = [ package pkgs.cacert ];
    pathsToLink = [ "/bin" "/etc" ];
  };

  # The gear demand model (gear-model/README.md) with its Python environment
  # (torch with CUDA for the deep sell model and the price network, nn/),
  # so it runs without nix-shell. Commands:
  #   gear-model --gear-dir G --out OUT ...   the model (gear_model.py)
  #   gear-model-inputs G                     inputs.sql: gear_items, gear_sources,
  #                                           gq_item_rolls Parquet in G (reads
  #                                           WOWAH_ROOT and WOWGD_ROOT)
  #   gear-model-cheapupgrades ADDON_DIR OUT  tools/cheapupgrades_extract.lua
  #   gear-model-gearquest DATA_LUA STATS ROLLS  tools/gearquest_dump.lua
  gear-model =
    let
      python = cpkgs.python3.withPackages (p: with p; [ duckdb numpy pandas scikit-learn pyarrow torch ] ++ [ xgboostCuda ]);
      src = pkgs.lib.fileset.toSource {
        root = ./.;
        fileset = pkgs.lib.fileset.unions [ ./gear-model ./duckdb ];
      };
    in
    pkgs.runCommand "gear-model"
      {
        nativeBuildInputs = [ pkgs.makeWrapper ];
        meta.mainProgram = "gear-model";
      }
      ''
        share=$out/share/wow-ah
        mkdir -p $share $out/bin
        cp -r ${src}/gear-model ${src}/duckdb $share/
        makeWrapper ${python}/bin/python3 $out/bin/gear-model \
          --add-flags $share/gear-model/gear_model.py
        cat > $out/bin/gear-model-inputs <<EOF
        #!${pkgs.runtimeShell}
        set -eu
        if [ \$# -ne 1 ]; then echo "usage: gear-model-inputs GEAR_DIR" >&2; exit 2; fi
        exec ${pkgs.duckdb}/bin/duckdb -bail -init $share/duckdb/wow-ah.sql \
          -cmd ".read $share/duckdb/wow-gamedata.sql" \
          -cmd "SET VARIABLE gear_dir = '\$1'" -c ".read $share/gear-model/inputs.sql"
        EOF
        chmod +x $out/bin/gear-model-inputs
        makeWrapper ${pkgs.lua}/bin/lua $out/bin/gear-model-cheapupgrades \
          --add-flags $share/gear-model/tools/cheapupgrades_extract.lua
        makeWrapper ${pkgs.lua}/bin/lua $out/bin/gear-model-gearquest \
          --add-flags $share/gear-model/tools/gearquest_dump.lua
      '';

  # Python with CUDA torch and XGBoost for the gear sell-model experiments
  # (gear-model/nn/).
  gear-model-nn =
    cpkgs.python3.withPackages (p: with p; [ duckdb numpy pandas scikit-learn pyarrow torch ]
      ++ [ xgboostCuda ]);
in
{
  inherit package gear-model gear-model-nn;

  # The same package with the API as its main program (`nix run .#wow-ah-api`).
  # meta is not part of the derivation, so this builds nothing new.
  api = package // { meta = package.meta // { mainProgram = "wow-ah-api"; }; };

  # The WoW Forever MCP front end (`nix run .#wow-forever-mcp`).
  forever-mcp = package // { meta = package.meta // { mainProgram = "wow-forever-mcp"; }; };

  # Pushed as oci.garvey.sh/wow-ah-collector:<tag>, the tag being the store
  # hash of everything in the image.
  image = pkgs.dockerTools.buildLayeredImage {
    name = "wow-ah-collector";
    tag = builtins.substring 11 32 root.outPath;
    contents = root;
    config = {
      Entrypoint = [ "/bin/wow-ah-collector" ];
      User = "65532:65532";
      Env = [ "SSL_CERT_FILE=/etc/ssl/certs/ca-bundle.crt" ];
      ExposedPorts."8080/tcp" = { };
    };
  };

  # The auction HTTP API (k8s/manifests/mcp-wow-ah, api-*.yaml), pushed as
  # oci.garvey.sh/wow-ah-api:<tag>. Same package, its second binary.
  api-image = pkgs.dockerTools.buildLayeredImage {
    name = "wow-ah-api";
    tag = builtins.substring 11 32 root.outPath;
    contents = root;
    config = {
      Entrypoint = [ "/bin/wow-ah-api" ];
      User = "65532:65532";
      Env = [ "SSL_CERT_FILE=/etc/ssl/certs/ca-bundle.crt" ];
      ExposedPorts."8080/tcp" = { };
    };
  };

  # The WoW Forever MCP front end (k8s/manifests/mcp-wow-forever), pushed as
  # oci.garvey.sh/wow-forever-mcp:<tag>. Same package, its third binary.
  forever-mcp-image = pkgs.dockerTools.buildLayeredImage {
    name = "wow-forever-mcp";
    tag = builtins.substring 11 32 root.outPath;
    contents = root;
    config = {
      Entrypoint = [ "/bin/wow-forever-mcp" ];
      User = "65532:65532";
      Env = [ "SSL_CERT_FILE=/etc/ssl/certs/ca-bundle.crt" ];
      ExposedPorts."8000/tcp" = { };
    };
  };
}
