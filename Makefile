# php-tools - compiled nfx plugin for the nfrastack nginx-php-fpm image
#
# make build [VERSION=x]      Build the plugin binary for the host arch (./php-tools)
# make build-all              Cross-compile linux/amd64 + linux/arm64 into bin/
# make test                   Run unit tests
# make vet                    go vet
# make vuln                   govulncheck
# make check                  vet + vuln
# make fmt                    gofmt -w
# make tidy                   go mod tidy
# make container-build        Build the container image
# make clean                  Remove build outputs
# make version                Print the resolved version
# make go-version [V=x.y.z]   Set Go version pins (go.mod + flake + Containerfile + GHA + README)
# make go-version-check       Verify all Go pins agree (flake hash checked against go.dev)

BINARY_NAME := php-tools
IMAGE_NAME  := nginx-php-fpm
SRC_DIR     := nfx/plugins/nginx-php-fpm/php-tools
BUILD_DIR   := .
GO          ?= go
CGO_ENABLED ?= 0
LDFLAGS     := -s -w

VERSION := $(shell [ -n "$$NGINX_PHP_FPM_VERSION" ] && echo "$$NGINX_PHP_FPM_VERSION" || (git describe --tags --exact-match 2>/dev/null || git describe --always --dirty 2>/dev/null || echo "dev"))
GIT_COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
BUILD_TIME := $(shell date -u +%Y-%m-%dT%H:%M:%SZ)

BUILD_FLAGS := -X main.version=$(VERSION) -X main.buildTime=$(BUILD_TIME)

BASE_IMAGE ?= docker.io/nfrastack/base:alpine_3.24
CONTAINERFILE := Containerfile

.PHONY: all build build-all test vet vuln check fmt tidy container-build clean version go-version go-version-check help

all: build

build:
	cd $(SRC_DIR) && CGO_ENABLED=$(CGO_ENABLED) $(GO) build -trimpath -mod=mod \
		-ldflags "$(LDFLAGS) $(BUILD_FLAGS)" -o $(CURDIR)/$(BINARY_NAME) $(BUILD_DIR)

build-all:
	@mkdir -p bin
	cd $(SRC_DIR) && for p in linux/amd64 linux/arm64; do \
		os=$${p%/*}; arch=$${p#*/}; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GO) build -trimpath -mod=mod \
			-ldflags "$(LDFLAGS) $(BUILD_FLAGS)" -o $(CURDIR)/bin/$(BINARY_NAME)-$$os-$$arch $(BUILD_DIR); \
	done

test:
	cd $(SRC_DIR) && $(GO) test -count=1 ./...

vet:
	cd $(SRC_DIR) && $(GO) vet ./...

vuln:
	cd $(SRC_DIR) && govulncheck ./...

check: vet vuln

fmt:
	cd $(SRC_DIR) && $(GO) fmt ./...

tidy:
	cd $(SRC_DIR) && $(GO) mod tidy

container-build:
	docker build --build-arg BASE_IMAGE=$(BASE_IMAGE) -t nfrastack/$(IMAGE_NAME):$(VERSION) -f $(CONTAINERFILE) .
	docker tag nfrastack/$(IMAGE_NAME):$(VERSION) nfrastack/$(IMAGE_NAME):latest

clean:
	rm -rf $(BINARY_NAME) bin

version:
	@echo "$(VERSION)"

go-version-check:
	@want="$(V)"; \
	if [ -z "$$want" ]; then want=$$(sed -n 's/^go \([0-9][0-9.]*\).*/\1/p' $(SRC_DIR)/go.mod | head -1); fi; \
	[ -n "$$want" ] || { echo "error: cannot determine Go version (set V=x.y.z or fix $(SRC_DIR)/go.mod)"; exit 1; }; \
	fail=0; \
	got=$$(sed -n 's/^go \([0-9][0-9.]*\).*/\1/p' $(SRC_DIR)/go.mod | head -1); \
	[ "$$got" = "$$want" ] || { echo "mismatch: $(SRC_DIR)/go.mod go=$$got, want $$want"; fail=1; }; \
	got=$$(sed -n 's/.*goVersion = "\([^"]*\)".*/\1/p' flake.nix | head -1); \
	[ "$$got" = "$$want" ] || { echo "mismatch: flake.nix goVersion=$$got, want $$want"; fail=1; }; \
	if [ -f $(CONTAINERFILE) ]; then \
		got=$$(sed -n 's/.*GOLANG_VERSION="\([^"]*\)".*/\1/p' $(CONTAINERFILE) | head -1); \
		[ -z "$$got" ] || [ "$$got" = "$$want" ] || { echo "mismatch: $(CONTAINERFILE) GOLANG_VERSION=$$got, want $$want"; fail=1; }; \
	fi; \
	for f in .github/workflows/*.yml .github/workflows/*.yaml; do \
		[ -f "$$f" ] || continue; \
		got=$$(sed -n "s/.*GO_VERSION: '\([^']*\)'.*/\1/p" "$$f" | head -1); \
		[ -z "$$got" ] || [ "$$got" = "$$want" ] || { echo "mismatch: $$f GO_VERSION=$$got, want $$want"; fail=1; }; \
	done; \
	if [ "$$fail" != "0" ]; then echo "error: Go version pins disagree - run 'make go-version V=<x.y.z>'"; exit 1; fi; \
	echo "pins agree on $$want - verifying flake hash against go.dev..."; \
	have=$$(sed -n 's/.*goOverrideHash = "\([^"]*\)".*/\1/p' flake.nix | head -1); \
	case "$$have" in "sha256-"*) :;; *) echo "mismatch: flake.nix goOverrideHash missing or malformed"; exit 1;; esac; \
	want_hash=$$(nix store prefetch-file --json "https://go.dev/dl/go$$want.src.tar.gz" 2>/dev/null | sed -n 's/.*"hash": *"\([^"]*\)".*/\1/p' | head -1); \
	[ -n "$$want_hash" ] || { echo "error: could not prefetch go$$want tarball to verify hash (network?)"; exit 1; }; \
	if [ "$$have" != "$$want_hash" ]; then echo "mismatch: flake.nix goOverrideHash does not match go.dev tarball for $$want"; echo "  flake: $$have"; echo "  go.dev: $$want_hash"; exit 1; fi; \
	echo "go $$want verified: pins agree, hash matches go.dev"

go-version:
	@if [ -n "$(V)" ]; then \
		echo "$(V)" | grep -qE '^[0-9]+\.[0-9]+\.[0-9]+$$' || { echo "error: V must be full X.Y.Z (got '$(V)')"; exit 1; }; \
		MAJMIN=$$(echo "$(V)" | cut -d. -f1,2); \
		HASH=$$(nix store prefetch-file --json "https://go.dev/dl/go$(V).src.tar.gz" 2>/dev/null | sed -n 's/.*"hash": *"\([^"]*\)".*/\1/p' | head -1); \
		if [ -z "$$HASH" ]; then echo "error: auto-prefetch failed - refusing to leave flake.nix with a stale goOverrideHash"; exit 1; fi; \
		(cd $(SRC_DIR) && $(GO) mod edit -go=$(V)); \
		sed -i 's/\(goVersion = "\)[^"]*"/\1$(V)"/' flake.nix; \
		sed -i "s|\(goOverrideHash = \"\)[^\"]*\"|\1$$HASH\"|" flake.nix; \
		[ -f $(CONTAINERFILE) ] && sed -i 's/GOLANG_VERSION="[^"]*"/GOLANG_VERSION="$(V)"/' $(CONTAINERFILE) || true; \
		for f in .github/workflows/*.yml .github/workflows/*.yaml; do \
			[ -f "$$f" ] && sed -i "s/GO_VERSION: '[^']*'/GO_VERSION: '$(V)'/" "$$f" || true; \
		done; \
		if grep -q 'GoLang [0-9][0-9]*\.[0-9][0-9]*' README.md 2>/dev/null; then \
			sed -i "s/GoLang [0-9][0-9]*\.[0-9][0-9]*/GoLang $$MAJMIN/" README.md; \
		fi; \
		echo "go $(V): go.mod + flake + Containerfile + gha + README"; \
		$(MAKE) -f $(CURDIR)/Makefile --no-print-directory go-version-check V=$(V); \
	else \
		echo "go.mod:     $$(sed -n 's/^go \([0-9.]*\).*/\1/p' $(SRC_DIR)/go.mod | head -1)"; \
		echo "flake:      $$(sed -n 's/.*goVersion = "\([^"]*\)".*/\1/p' flake.nix | head -1)"; \
		[ -f $(CONTAINERFILE) ] && echo "container:  $$(sed -n 's/.*GOLANG_VERSION="\([^"]*\)".*/\1/p' $(CONTAINERFILE) | head -1)" || true; \
		for f in .github/workflows/*.yml .github/workflows/*.yaml; do \
			[ -f "$$f" ] && echo "$$f: $$(sed -n "s/.*GO_VERSION: '\([^']*\)'.*/\1/p" "$$f" | head -1)" || true; \
		done; \
	fi

help:
	@echo "make build                  Build the plugin binary for the host arch"
	@echo "make build-all              Cross-compile linux/amd64 + linux/arm64"
	@echo "make test                   Run unit tests"
	@echo "make vet                    Run go vet"
	@echo "make vuln                   Run govulncheck"
	@echo "make check                  Run go vet + govulncheck"
	@echo "make fmt                    Run gofmt"
	@echo "make tidy                   Run go mod tidy"
	@echo "make container-build        Build the container image"
	@echo "make clean                  Remove build outputs"
	@echo "make version                Print the resolved version"
	@echo "make go-version [V=x.y.z]   Set Go version pins across go.mod, flake, Containerfile, GHA"
	@echo "make go-version-check       Verify all Go pins agree and flake hash matches go.dev"
	@echo "make help                   Show this message"
