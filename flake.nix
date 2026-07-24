{
  description = "Development environment for git-everref";

  inputs = {
    # The package collection, pinned to the current stable release
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-25.11";

    # The same release on the darwin channel, where macOS packages are
    # tested and cached — used by the macOS shell below
    nixpkgs-darwin.url = "github:NixOS/nixpkgs/nixpkgs-25.11-darwin";
  };

  outputs = { nixpkgs, nixpkgs-darwin, ... }:
    let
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
    };
}
