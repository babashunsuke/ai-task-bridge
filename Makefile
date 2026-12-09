BINARY      := bin/ai-task-bridge
CLI_BINARY  := bin/ai-task-bridge-cli
GO          := go
VERSION     ?= 0.4.0
LDFLAGS     := -s -w -X main.version=$(VERSION)
DIST_DIR    := dist
PKG_NAME    := ai-task-bridge

# Package metadata used by nfpm.yaml (override with environment variables)
MAINTAINER  ?= AI Task Bridge Maintainers <babashunsuke@users.noreply.github.com>
VENDOR      ?= AI Task Bridge Project
HOMEPAGE    ?= https://github.com/babashunsuke/ai-task-bridge
export VERSION MAINTAINER VENDOR HOMEPAGE

.PHONY: all build cli test test-race vet fmt lint tidy clean install-config \
        run check gitea-check docs deb deb-verify

all: build cli

build:
	@mkdir -p bin
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o $(BINARY) ./cmd/ai-task-bridge

cli:
	@mkdir -p bin
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o $(CLI_BINARY) ./cmd/ai-task-bridge-cli

test:
	$(GO) test ./...

test-race:
	$(GO) test -race ./...

vet:
	$(GO) vet ./...

fmt:
	$(GO) fmt ./...

tidy:
	$(GO) mod tidy

lint: vet
	@echo "vet passed"

check: build cli vet test-race
	@echo "check passed"

clean:
	rm -rf bin $(DIST_DIR)

# Build the Debian package (requires nfpm and dpkg-deb)
deb: build cli
	@command -v nfpm >/dev/null 2>&1 || { echo "nfpm not found: https://nfpm.goreleaser.com" >&2; exit 1; }
	@mkdir -p $(DIST_DIR)
	nfpm package --config nfpm.yaml --packager deb --target $(DIST_DIR)/
	@echo "built:"; ls -l $(DIST_DIR)/*.deb

# Inspect the built DEB and verify that ExecStart exists inside it
deb-verify:
	@f=$$(ls $(DIST_DIR)/*.deb 2>/dev/null | head -1); \
	test -n "$$f" || { echo "no DEB found; run make deb first" >&2; exit 1; }; \
	dpkg-deb --info "$$f"; \
	echo "==== Contents ===="; \
	dpkg-deb --contents "$$f"; \
	echo "==== ExecStart / Documentation consistency ===="; \
	tmp=$$(mktemp -d); dpkg-deb -x "$$f" "$$tmp"; \
	exec_path=$$(grep -oP '^ExecStart=\K\S+' deploy/systemd/ai-task-bridge.service); \
	doc_path=$$(grep -oP '^Documentation=file://\K\S+' deploy/systemd/ai-task-bridge.service); \
	rc=0; \
	if [ -x "$$tmp$$exec_path" ]; then echo "OK  ExecStart      $$exec_path"; \
	  else echo "NG  ExecStart      $$exec_path (not present in the package)"; rc=1; fi; \
	if [ -f "$$tmp$$doc_path" ]; then echo "OK  Documentation  $$doc_path"; \
	  else echo "NG  Documentation  $$doc_path (not present in the package)"; rc=1; fi; \
	rm -rf "$$tmp"; exit $$rc

# Development: run the server locally (set CONFIG to a config file)
CONFIG ?= /tmp/ai-task-bridge-dev/config.yaml
run: build
	$(BINARY) --config $(CONFIG)

# Validate the configuration file
validate: cli
	$(CLI_BINARY) --config $(CONFIG) config validate

# Check Gitea connectivity (needs configuration)
gitea-check: cli
	$(CLI_BINARY) --config $(CONFIG) gitea ping

# Save test results to files
test-report:
	@mkdir -p tests/results
	$(GO) test -race -v ./... 2>&1 | tee tests/results/test-$(shell date +%Y%m%d-%H%M%S).log
	$(GO) vet ./... 2>&1 | tee tests/results/vet-$(shell date +%Y%m%d-%H%M%S).log
