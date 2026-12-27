{
  description = "container-nginx-php-fpm";

  nixConfig = {
    extra-substituters = [ "https://nfrastack.cachix.org" ];
    extra-trusted-public-keys = [ "nfrastack.cachix.org-1:1Hj88sUMULFpRdmJOQ8tk/N/THHL/lvMwluFib4TrXU=" ];
  };

  inputs.nixpkgs.url = "nixpkgs/nixos-unstable";

  outputs = { self, nixpkgs }:
    let
      goVersion = "1.27.5";
      goMajorMinor = nixpkgs.lib.versions.majorMinor goVersion;
      goAttr = "go_${nixpkgs.lib.replaceStrings ["."] ["_"] goMajorMinor}";
      goOverrideHash = "sha256-cri6xmlmaxpycG8HA7q/iTbzFhg6/UzcR5rbKlmzR3k=";

      supportedSystems = [ "x86_64-linux" "aarch64-linux" ];
      forAllSystems = nixpkgs.lib.genAttrs supportedSystems;

      nixpkgsFor = forAllSystems (system: import nixpkgs {
        inherit system;
        overlays = [
          (final: prev:
            let stock = prev.${goAttr}; in
            {
              ${goAttr} =
                if nixpkgs.lib.versionOlder stock.version goVersion then
                  stock.overrideAttrs (old: {
                    version = goVersion;
                    src = final.fetchurl {
                      url = "https://go.dev/dl/go${goVersion}.src.tar.gz";
                      hash = goOverrideHash;
                    };
                  })
                else
                  stock;
              go = final.${goAttr};
            })
        ];
      });
    in {
      devShells = forAllSystems (system:
        let pkgs = nixpkgsFor.${system}; in {
          default = pkgs.mkShell {
            buildInputs = with pkgs; [
              gnumake
              go
              git
              govulncheck
              yq-go
            ];
            GOFLAGS = "-mod=mod";
          };
        });

      devShell = forAllSystems (system: self.devShells.${system}.default);
    };
}
