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
          src = ./.;
          vendorHash = "sha256-1QiqPYRYDQLn8+HcAlhqK0jTtbZOCjgSngmWwjkpTNg=";
          env.CGO_ENABLED = 0;
          ldflags = ["-s" "-w"];
          meta.license = pkgs.lib.licenses.mit;
        };

        packages.schema-archive =
          pkgs.runCommand "routeros-schemas.json.zst" {
            nativeBuildInputs = [pkgs.jq pkgs.zstd];
          } ''
            set -o pipefail
            export LC_ALL=C

            jq -nj '
              def unresolved:
                first(
                  .menus | to_entries[] | .key as $menu
                  | .value.commands | to_entries[] | .key as $command
                  | .value | to_entries[] | .key as $arg
                  | .value | .. | objects | select(.type == "unknown")
                  | {menu: $menu, command: $command, arg: $arg, class}
                ) // null;
              def checked:
                . as $s | unresolved as $bad
                | if $bad == null then $s
                  else error("unresolved type in \($s.version)-\($s.arch): \($bad.menu) \($bad.command) \($bad.arg) (class \($bad.class // "unreadable"))")
                  end;
              "{",
              (foreach (inputs | checked) as $s (null;
                {previous: .version, version: $s.version};
                (if .previous == .version then ","
                 else (if .previous == null then "" else "}," end) + (.version | tojson) + ":{"
                 end),
                ($s.arch | tojson), ":", ($s | tojson)
              )),
              "}}"
            ' ${./schemas}/*.json \
              | zstd --single-thread -6 --long=25 -qc > "$out"
          '';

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
            pkgs.golangci-lint
            pkgs.zstd
            config.treefmt.build.wrapper
          ];
        };
      };
    };
}
