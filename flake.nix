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
          meta.license = pkgs.lib.licenses.mpl20;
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
            pkgs.golangci-lint
            config.treefmt.build.wrapper
          ];
        };
      };
    };
}
