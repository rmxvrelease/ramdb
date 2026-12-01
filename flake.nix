{
  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
  outputs =
    { self, nixpkgs }:
      let
        pkgs = import nixpkgs { system = "x86_64-linux"; };
        docs = pkgs.python3.withPackages (ps: [
          ps.mkdocs
          ps.mkdocs-material
        ]);
      in {
        devShells.x86_64-linux.default = pkgs.mkShell {
          packages = [ pkgs.fish pkgs.go pkgs.gopls docs ];
        };
      };
}