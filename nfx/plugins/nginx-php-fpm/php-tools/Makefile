# php-tools - downstream go helpers for nfrastack php images
#
# make [build]     Build the static binary for the host arch.
# make build-all   Cross-compile linux/amd64+arm64
# make test        Run the unit tests.
# make vet         go vet
# make clean       Remove build outputs.
# make docker-build
#                  Build via tools/Containerfile

MODULE   := github.com/nfrastack/container-nginx-php-fpm/nfx/plugins/nginx-php-fpm/php-tools
BINARY   := php-tools
BINDIR   := bin
VERSION  ?= dev
BUILDTIME := $(shell date -u +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || echo unknown)
LDFLAGS  := -s -w -X main.version=$(VERSION) -X main.buildTime=$(BUILDTIME)

GO      ?= go
CGO_ENABLED ?= 0

.PHONY: all build build-all test vet clean docker-build

all: build

build:
	CGO_ENABLED=$(CGO_ENABLED) $(GO) build -trimpath -mod=mod \
		-ldflags "$(LDFLAGS)" -o $(BINDIR)/$(BINARY) .

build-all:
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 $(GO) build -trimpath -mod=mod \
		-ldflags "$(LDFLAGS)" -o $(BINDIR)/$(BINARY)-linux-amd64 .
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 $(GO) build -trimpath -mod=mod \
		-ldflags "$(LDFLAGS)" -o $(BINDIR)/$(BINARY)-linux-arm64 .

test:
	$(GO) test -count=1 ./...

vet:
	$(GO) vet ./...

clean:
	rm -rf $(BINDIR)

docker-build:
	docker build -f Containerfile --output type=local,dest=bin/ .
