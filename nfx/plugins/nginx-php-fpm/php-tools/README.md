# php-tools - downstream go helpers for nfrastack php images

Multicall binary (`php-tools <command>`, or `php-<command>` via symlink).

## Layout

- `src/` - the Go module (`go.mod`, multicall `main.go`, subcommands as files, `php/` registry package)
- `Makefile` - `make` builds the static binary
  `make build-all` cross-compiles linux/amd64+arm64
  `make test|vet|clean` self explanatory
  `make docker-build` needs (uses `Containerfile`)
- `Containerfile` standalone golang build producing static binaries
- `flake.nix` / `.envrc` - Nix dev shell

## Commands

- `plan` -  resolve the PHP extension registry (`--registry`, `--modules`, `--php-version`, `--format`).
- `ext` - PHP extension lifecycle:
    - `enable|disable <all|core|optional|module>`
    - `install <modules...>` resolves the registry (bundled/PECL build+run deps), compiles bundled extensions from the PHP source tarball, installs pecl packages, writes the module ini and enables it.
  `list <all|core|optional>`
  `info <base|base_alt|modules_path|prefix|version>`
  `prepare` Alpine uses  `conf.available` + priority symlinks in `conf.d`, Debian links/unlinks per-SAPI (`cli`, `fpm`, ...) `conf.d` entries.

  Invoke as `php-tools ext ...` or via the `php-ext` symlink
