{
  description = "php-tools: downstream php helper nfrastack image tools";

  inputs = { nixpkgs.url = "nixpkgs/nixos-unstable"; };

  outputs = { self, nixpkgs }:
    let
      supportedSystems = [ "x86_64-linux" "aarch64-linux" ];
      forAllSystems = nixpkgs.lib.genAttrs supportedSystems;
      nixpkgsFor = forAllSystems (system: import nixpkgs {
        inherit system;
        overlays = [ (final: prev: { go = final.go_1_27; }) ];
      });
    in {
      devShells = forAllSystems (system:
        let pkgs = nixpkgsFor.${system};
        in pkgs.mkShell {
          packages = [ pkgs.go pkgs.gotools ];
          shellHook = ''
            echo "php-tools dev shell (go $(go version | cut -d' ' -f3))"
          '';
        });
      packages = forAllSystems (system:
        let pkgs = nixpkgsFor.${system};
        in {
          default = pkgs.buildGoModule {
            pname = "php-tools";
            version = "dev";
            src = ./.;
            vendorHash = null;
            CGO_ENABLED = "0";
            ldflags = [ "-s" "-w" ];
          };
        });
    };
}
