# Build and run the Go/Wails shell by hand. Run from this folder, or use
# `make -C go <target>`. GOFLAGS and the rest of the Go environment are passed
# through untouched.

GO       ?= go
GOFMT    ?= gofmt
HOST_OS  := $(shell $(GO) env GOOS)
REPO     := $(abspath $(CURDIR)/..)

# Build tags. Linux needs gtk3 (webkit2gtk-4.1); macOS and Windows use the
# native webview and have no gtk3 tag. "dev" lets the binary read
# AXONOPS_WORKBENCH_ROOT and serve the renderer from the source tree.
ifeq ($(HOST_OS),linux)
NATIVE_TAGS ?= gtk3
else
NATIVE_TAGS ?=
endif
# A packaged build must also be made with "production": without it Wails runs
# in debug mode and opens the web inspector whatever the window options say
# (the app refuses to start a non-dev build like that).
TAGS      ?= $(strip $(NATIVE_TAGS) dev)
BDD_TAGS  ?= $(strip bdd $(NATIVE_TAGS))
CQLAI_TAG ?= cqlai_public

# ARGS: flags for the app (run targets). TESTARGS: extra flags for go test.
ARGS     ?=
TESTARGS ?=

# Packages that vet without cgo for each foreign OS (checked with GOOS set).
VET_CROSS_TAGS ?= dev
VET_WINDOWS    ?= ./...
VET_DARWIN     ?= ./internal/...

PROBE_OUT ?=
NODE ?= node

EXE :=
ifeq ($(HOST_OS),windows)
EXE := .exe
endif
BIN       := bin/workbench$(EXE)
BIN_CQLAI := bin/workbench-cqlai$(EXE)

.DEFAULT_GOAL := help
.PHONY: help bundle build run run-clean build-cqlai run-cqlai test bdd probe vet \
        fmt-check deps-linux clean

help: ## List the targets
	@echo "Usage: make [target] [GO=go] [TAGS='$(TAGS)'] [ARGS='app flags']"
	@echo
	@awk -F':.*## ' '/^[a-z][a-z-]*:.*## /{printf "  %-12s %s\n", $$1, $$2}' $(MAKEFILE_LIST)
	@echo
	@echo "Environment read by a dev build (-tags dev):"
	@echo "  AXONOPS_WORKBENCH_ROOT    app root: config/, data/, internal_data/ and logs live"
	@echo "                            below it. run sets it to $(REPO)."
	@echo "  AXONOPS_WORKBENCH_ASSETS  where renderer/, custom_modules/, localization/ and"
	@echo "                            node_modules/ are served from (default: the root)."
	@echo "The renderer needs node_modules: run 'npm ci --ignore-scripts' in $(REPO)."

# esbuild writes one IIFE per page to cmd/workbench/bundles/, which the build
# embeds. A page with a bundle runs it without the node-compat loader; run this
# before build for that. Needs node and esbuild (npm ci --ignore-scripts in the
# repo root, or BUNDLE_NODE_MODULES=<folder with esbuild and path-browserify>).
bundle: ## Bundle the renderer pages (esbuild) into cmd/workbench/bundles
	$(NODE) $(REPO)/tools/bundle/build.mjs

build: ## Build bin/workbench (tags: gtk3 dev on Linux, dev elsewhere)
	@mkdir -p bin
	$(GO) build -tags '$(TAGS)' -o $(BIN) ./cmd/workbench

# The app reads and writes config/, data/ and internal_data/ in the root, and
# in a dev build the root is the source tree: this edits the repo's own
# config/app-config.cfg. Use run-clean to keep the tree and your data intact.
run: build ## Build, then launch with the repo root as app root and renderer
	AXONOPS_WORKBENCH_ROOT="$${AXONOPS_WORKBENCH_ROOT:-$(REPO)}" ./$(BIN) $(ARGS)

# Config, data and logs go to a scratch root seeded with the shipped config;
# the renderer is still served from the source tree. KEEP=1 keeps the folder.
# Not isolated: the OS keychain and the single-instance lock. The app has no
# data-dir flag; the root variable above is its only mechanism.
run-clean: build ## Build, then launch with a throwaway data root (KEEP=1 to keep it)
	@set -e; \
	d=$$(mktemp -d "$${TMPDIR:-/tmp}/workbench-run.XXXXXX"); \
	if [ -z "$(KEEP)" ]; then trap 'rm -rf "$$d"' EXIT INT TERM; fi; \
	mkdir -p "$$d/config" "$$d/xdg/config" "$$d/xdg/data" "$$d/xdg/cache"; \
	cp "$(REPO)/config/app-config.cfg" "$$d/config/app-config.cfg"; \
	echo "data root: $$d"; \
	AXONOPS_WORKBENCH_ROOT="$$d" AXONOPS_WORKBENCH_ASSETS="$(REPO)" \
	XDG_CONFIG_HOME="$$d/xdg/config" XDG_DATA_HOME="$$d/xdg/data" XDG_CACHE_HOME="$$d/xdg/cache" \
	./$(BIN) $(ARGS)

# Needs the cqlai module graph: run 'go mod download' first, with network.
build-cqlai: ## Build bin/workbench-cqlai with the real CQL driver (needs network once)
	@mkdir -p bin
	$(GO) build -tags '$(TAGS) $(CQLAI_TAG)' -o $(BIN_CQLAI) ./cmd/workbench

run-cqlai: build-cqlai ## Build with the real CQL driver, then launch like run
	AXONOPS_WORKBENCH_ROOT="$${AXONOPS_WORKBENCH_ROOT:-$(REPO)}" ./$(BIN_CQLAI) $(ARGS)

test: ## go test -race ./... (BDD excluded), plus the packaged-build variant of cmd/workbench
	$(GO) test -race -tags '$(TAGS)' $(TESTARGS) ./...
	$(GO) test -race -tags '$(NATIVE_TAGS)' $(TESTARGS) ./cmd/workbench

bdd: ## Run the Gherkin suite (tags: bdd, plus gtk3 on Linux)
	$(GO) test -race -tags '$(BDD_TAGS)' $(TESTARGS) ./tests/bdd/...

# smoke-probe.sh builds its own -tags 'gtk3 dev probe' binary, starts xvfb-run
# and dbus-run-session itself, and needs bash. SCENARIOS and PROBE_* variables
# pass through. Output must lie outside the repo (default: $$TMPDIR/workbench-probe).
probe: ## Run the Xvfb smoke probe (PROBE_OUT=dir for the results)
	@command -v xvfb-run >/dev/null 2>&1 || { echo "xvfb-run not found; see 'make deps-linux'" >&2; exit 1; }
	bash scripts/smoke-probe.sh "$${PROBE_OUT:-$${TMPDIR:-/tmp}/workbench-probe}"

vet: ## go vet here, then for GOOS=windows and GOOS=darwin (portable packages)
	$(GO) vet -tags '$(TAGS)' ./...
	GOOS=windows $(GO) vet -tags '$(VET_CROSS_TAGS)' $(VET_WINDOWS)
	GOOS=darwin $(GO) vet -tags '$(VET_CROSS_TAGS)' $(VET_DARWIN)

fmt-check: ## Fail if any file is not gofmt-clean
	@out=$$($(GOFMT) -l .); \
	if [ -n "$$out" ]; then echo "not gofmt-formatted:"; echo "$$out"; exit 1; fi

deps-linux: ## Print the packages needed for gtk3, webkit2gtk-4.1 and the probe
	@echo "Debian/Ubuntu (checked on Ubuntu 24.04):"
	@echo "  sudo apt install build-essential pkg-config libgtk-3-dev libwebkit2gtk-4.1-dev \\"
	@echo "       xvfb dbus-daemon imagemagick python3 nodejs npm"
	@echo "Fedora/RHEL (not checked):"
	@echo "  sudo dnf install gcc gcc-c++ pkgconf-pkg-config gtk3-devel webkit2gtk4.1-devel \\"
	@echo "       xorg-x11-server-Xvfb dbus-daemon ImageMagick python3 nodejs npm"
	@echo "xvfb, dbus, imagemagick, python3 and node are only for 'make probe'."

clean: ## Remove bin/ and the page bundles
	rm -rf bin
	find cmd/workbench/bundles -type f ! -name .gitkeep -delete 2>/dev/null || true
