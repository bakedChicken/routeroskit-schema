{
  description = "routeros-schema: RouterOS command schema read from the firmware packages";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    flake-parts.url = "github:hercules-ci/flake-parts";
    flake-parts.inputs.nixpkgs-lib.follows = "nixpkgs";
    treefmt-nix.url = "github:numtide/treefmt-nix";
    treefmt-nix.inputs.nixpkgs.follows = "nixpkgs";
  };

  outputs = inputs @ {flake-parts, ...}:
    flake-parts.lib.mkFlake {inherit inputs;} {
      systems = ["aarch64-darwin" "x86_64-linux" "aarch64-linux"];

      imports = [inputs.treefmt-nix.flakeModule];

      perSystem = {
        config,
        pkgs,
        ...
      }: {
        packages.default = pkgs.buildGoModule {
          pname = "routeros-schema";
          version = "0.1.0";
          src = pkgs.lib.fileset.toSource {
            root = ./.;
            fileset = pkgs.lib.fileset.unions [./go.mod ./go.sum ./main.go ./cmd ./internal];
          };
          vendorHash = "sha256-QZaepMcREnT1J7JlOlfEJKvLrrol/OxVlBuTLqE89hc=";
          env.CGO_ENABLED = 0;
          ldflags = ["-s" "-w"];
          meta.license = pkgs.lib.licenses.mit;
        };

        packages.schema-archive =
          pkgs.runCommand "routeros-schemas.json.zst" {
            nativeBuildInputs = [pkgs.jq pkgs.zstd];
          } ''
            set -o pipefail
            jq -Rnj '
              "{",
              (foreach inputs as $json (
                null;
                {previous: .version} +
                  (input_filename | split("/")[-1] | rtrimstr(".json")
                   | split("-") | {version: .[0], arch: .[1]});
                (if .previous == .version then ","
                 else (if .previous == null then "" else "}," end)
                      + (.version | tojson) + ":{"
                 end),
                (.arch | tojson), ":", $json
              )),
              "}}"
            ' ${./schemas}/*.json | zstd --single-thread -6 --long=25 -qc > "$out"
          '';

        apps.regenerate = let
          regenerate = pkgs.writeShellApplication {
            name = "routeros-schema-regenerate";
            runtimeInputs = [config.packages.default pkgs.coreutils pkgs.diffutils];
            text = ''
              if [[ $# != 1 || ! -d schemas ]]; then
                echo "From the checkout: nix run .#regenerate -- <firmware-directory>" >&2
                exit 2
              fi

              tmp="$(mktemp -d .regenerate.XXXXXXXX)"
              trap 'rm -rf -- "$tmp"' EXIT
              for schema in schemas/*.json; do
                name="''${schema##*/}"
                build="''${name%.json}"
                version="''${build%-*}"
                arch="''${build##*-}"
                case "$arch" in
                  i386) arch="" ;;
                  mips) arch="mipsbe" ;;
                  powerpc) arch="ppc" ;;
                esac
                suffix="-$version''${arch:+-$arch}.npk"
                base="$1/$build.npk"
                if [[ ! -f "$base" ]]; then
                  base="$1/routeros$suffix"
                fi
                packages=("$base")
                for addon in "$1/"*"$suffix"; do
                  if [[ -f "$addon" && "$addon" != "$1/routeros$suffix" ]]; then
                    packages+=("$addon")
                  fi
                done
                if [[ -f "$1/$build.zip" ]]; then
                  packages+=("$1/$build.zip")
                fi
                routeros-schema extract -o "$tmp" "''${packages[@]}" >/dev/null
                test -s "$tmp/$name"
              done

              for schema in schemas/*.json; do
                candidate="$tmp/''${schema##*/}"
                cmp -s -- "$schema" "$candidate" || mv -- "$candidate" "$schema"
              done
            '';
          };
        in {
          type = "app";
          program = "${regenerate}/bin/routeros-schema-regenerate";
        };

        checks.build = config.packages.default;

        treefmt = {
          projectRootFile = "flake.nix";
          programs.gofumpt.enable = true;
          programs.alejandra.enable = true;
        };

        devShells.default = pkgs.mkShell {
          packages = [
            pkgs.go
            pkgs.gopls
            pkgs.zstd
            config.treefmt.build.wrapper
          ];
        };
      };
    };
}
