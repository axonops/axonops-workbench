# Build and run the Go/Wails app by hand, from the repository root. GOFLAGS and the rest of the Go environment are passed
# through untouched.

GO       ?= go
GOFMT    ?= gofmt
HOST_OS  := $(shell $(GO) env GOOS)
REPO     := $(CURDIR)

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
        fmt-check deps-linux clean deps-node stage-assets release-guard release-build \
        release repro-check package-linux package-windows package-macos sbom check-assets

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

build: bundle ## Bundle the renderer, then build bin/workbench (tags: gtk3 dev on Linux, dev elsewhere)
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

# Needs the cqlai module graph in the module cache (go mod download, with network, once).
build-cqlai: bundle ## Bundle the renderer, then build bin/workbench-cqlai with the real CQL driver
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

# Only the repository's own Go files: "gofmt -l ." would also walk node_modules.
# spike/ is a separate module.
fmt-check: ## Fail if any file is not gofmt-clean
	@out=$$(git ls-files -z --cached --others --exclude-standard '*.go' ':!spike' | xargs -0 $(GOFMT) -l); \
	if [ -n "$$out" ]; then echo "not gofmt-formatted:"; echo "$$out"; exit 1; fi

deps-linux: ## Print the packages needed for gtk3, webkit2gtk-4.1 and the probe
	@echo "Debian/Ubuntu (checked on Ubuntu 24.04):"
	@echo "  sudo apt install build-essential pkg-config libgtk-3-dev libwebkit2gtk-4.1-dev \\"
	@echo "       xvfb dbus-daemon imagemagick python3 nodejs npm"
	@echo "Fedora/RHEL (not checked):"
	@echo "  sudo dnf install gcc gcc-c++ pkgconf-pkg-config gtk3-devel webkit2gtk4.1-devel \\"
	@echo "       xorg-x11-server-Xvfb dbus-daemon ImageMagick python3 nodejs npm"
	@echo "xvfb, dbus, imagemagick, python3 and node are only for 'make probe'."

# --- release (packaged binary) ------------------------------------------------
# A packaged build is made with -tags production and neither dev nor probe: it
# serves the renderer embedded in the binary and ignores AXONOPS_WORKBENCH_ROOT.
# `make release` is the one recipe; it refuses TAGS and any dev or probe tag. Tools needed: node
# and npm (esbuild), the C toolchain and webkit2gtk-4.1 dev files on Linux.
DIST ?= dist
# Set SKIP_NPM=1 when node_modules is already installed (npm ci --ignore-scripts).
SKIP_NPM ?=

deps-node: ## npm ci --ignore-scripts in the repo root (esbuild and the renderer's packages)
	cd $(REPO) && npm ci --ignore-scripts --no-audit --no-fund

# Refuses a request for a dev or probe tag before anything is built; the same
# check is repeated on the finished binary's own build record (release.sh) and
# at compile time (production_guard.go).
release-guard:
	@if [ -n "$(filter dev probe,$(RELEASE_EXTRA_TAGS))" ]; then \
	  echo "release: refusing the dev/probe tag: $(filter dev probe,$(RELEASE_EXTRA_TAGS))" >&2; exit 1; fi
	@if [ "$(origin TAGS)" != "undefined" ] && [ "$(origin TAGS)" != "file" ]; then \
	  echo "release: TAGS is for dev builds and is ignored by release; unset it (use RELEASE_EXTRA_TAGS for extras)" >&2; exit 1; fi
	@case "$$GOFLAGS" in *-tags*) echo "release: GOFLAGS carries -tags; unset it" >&2; exit 1;; esac

# Copies the renderer tree go:embed serves into cmd/workbench/embedded.
stage-assets: ## Stage the renderer tree for embedding (needs node_modules)
	$(NODE) $(REPO)/tools/bundle/stage.mjs

release-build: release-guard
	NATIVE_TAGS='$(NATIVE_TAGS)' RELEASE_EXTRA_TAGS='$(RELEASE_EXTRA_TAGS)' GO='$(GO)' REPO='$(REPO)' \
	  bash scripts/release.sh '$(DIST)'

release: release-guard ## npm ci, bundle, stage, then build, checksum and record dist/workbench-<os>-<arch>/
	$(if $(SKIP_NPM),,$(MAKE) deps-node)
	$(MAKE) bundle stage-assets
	$(MAKE) release-build

repro-check: ## release with a second build compared byte for byte (needs the bundles and tree staged)
	REPRO=1 $(MAKE) release-build

clean: ## Remove bin/, dist/, the page bundles and the embedded tree
	rm -rf bin dist
	find cmd/workbench/embedded -mindepth 1 ! -name .gitkeep -delete 2>/dev/null || true
	find cmd/workbench/bundles -type f ! -name .gitkeep -delete 2>/dev/null || true

# --- packages -----------------------------------------------------------------
# Each takes the dist/workbench-<os>-<arch> folder `make release` made for the
# host (or GOOS/GOARCH for windows, which builds without cgo). VERSION defaults
# to the version in package.json; the release workflow sets it from the tag.
GOOS_T   := $(shell $(GO) env GOOS)
GOARCH_T := $(shell $(GO) env GOARCH)
RELDIR   ?= $(DIST)/workbench-$(GOOS_T)-$(GOARCH_T)
PKGDIR   ?= $(DIST)/packages

package-linux: ## deb, rpm and tar.gz of RELDIR into PKGDIR with nfpm (run release first)
	bash scripts/package-linux.sh '$(RELDIR)' '$(PKGDIR)'

package-windows: ## NSIS installer and MSI of RELDIR into PKGDIR (needs makensis and WiX 3; REQUIRE_MSI=1 fails without WiX)
	bash scripts/package-windows.sh '$(RELDIR)' '$(PKGDIR)'

package-macos: ## .app, zip, dmg and pkg of RELDIR into PKGDIR, signed when the APPLE_ variables are set (macOS only)
	bash scripts/package-macos.sh '$(RELDIR)' '$(PKGDIR)'

# macOS: one release folder and one set of packages per architecture, as the
# Electron release had (mac-arm64, mac-x64). On an Apple silicon Mac the x64 one
# is a cgo cross-build with the Xcode toolchain:
#   make release && make package-macos
#   make deps-node bundle stage-assets && GOARCH=amd64 CGO_ENABLED=1 make release-build package-macos

# SBOM (SPDX and CycloneDX) from the go-modules.txt of every release folder in DIST.
sbom: ## sbom.spdx.json and sbom.cyclonedx.json in PKGDIR (VERSION=x.y.z required)
	@test -n "$(VERSION)" || { echo "sbom: set VERSION" >&2; exit 1; }
	python3 scripts/gen-sbom.py '$(VERSION)' '$(PKGDIR)' $(wildcard $(DIST)/workbench-*/go-modules.txt)

# Compare the files in PKGDIR with packaging/assets.txt (names the update dialog relies on).
check-assets: ## fail if PKGDIR does not match packaging/assets.txt (VERSION=x.y.z required)
	@test -n "$(VERSION)" || { echo "check-assets: set VERSION" >&2; exit 1; }
	bash scripts/check-assets.sh '$(PKGDIR)' '$(VERSION)'
