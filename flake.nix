{
  description = "Development environment for git-everref";

  inputs = {
    # The package collection, pinned to the current stable release
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-25.11";

    # The same release on the darwin channel, where macOS packages are
    # tested and cached — used by the macOS shell below
    nixpkgs-darwin.url = "github:NixOS/nixpkgs/nixpkgs-25.11-darwin";
  };

  outputs = { self, nixpkgs, nixpkgs-darwin, ... }:
    let
      # The released binary, for consumers that take this flake as an
      # input (e.g. a home-manager configuration installing the tool).
      makePackage = pkgs:
        pkgs.buildGoModule {
          pname = "git-everref";
          version = "1.0.0";
          src = self;
          vendorHash = "sha256-7K17JaXFsjf163g5PXCb5ng2gYdotnZ2IDKk8KFjNj0=";
          # Mirror the Makefile's release flags, so --version reports the
          # release instead of "dev"
          ldflags = [ "-s" "-w" "-X main.version=1.0.0" ];
          meta.mainProgram = "git-everref";
        };

      # Everything `make ci` needs, and nothing personal: editors, pagers,
      # and the like belong to each contributor's own setup.
      makeShell = pkgs:
        pkgs.mkShell {
          packages = with pkgs; [
            go # build, test, vet, gofmt; >= 1.23 so the tidy -diff check runs
            git # the product's single runtime dependency; drives the integration suites
            gnumake # the Makefile is the development entry point
            bash # runs the integration suites
            shellcheck # shell lint (make lint-shell)
            shfmt # shell format check (make lint-shell)
            coreutils # the suites use GNU long options; on macOS this replaces Homebrew gnubin
          ];
        };
    in {
      devShells = {
        # Linux: development machine and CI
        x86_64-linux.default = makeShell nixpkgs.legacyPackages.x86_64-linux;

        # macOS: Apple Silicon and CI (for an Intel Mac, use x86_64-darwin)
        aarch64-darwin.default = makeShell nixpkgs-darwin.legacyPackages.aarch64-darwin;
      };

      packages = {
        x86_64-linux.default = makePackage nixpkgs.legacyPackages.x86_64-linux;
        aarch64-darwin.default = makePackage nixpkgs-darwin.legacyPackages.aarch64-darwin;
      };
    };
}
