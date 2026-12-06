# AxonOps Workbench, Go + Wails shell

The Go module behind AxonOps Workbench (epic #1104). The renderer is the web UI
in `renderer/`, served to the system webview; the Go services are the main process.
The Electron app is retired: see `docs/migration-from-electron.md`. Build orchestration notes are in `GO_MIGRATION.md`, packaging and CI
status in `docs/go-packaging.md`.

## Build and run (development)

Linux needs `libgtk-3-dev libwebkit2gtk-4.1-dev` and a C toolchain (`make -C go deps-linux`).
macOS and Windows need nothing extra. From the repository root:

```
npm ci --ignore-scripts          # esbuild and the renderer's packages
make -C go bundle                # page bundles (embedded by the build)
make -C go run-clean             # dev build (-tags dev), throwaway data root
make -C go run                   # dev build on the repo's own config/ and data/
```

A dev build (`-tags dev`) reads `AXONOPS_WORKBENCH_ROOT` and serves the renderer from the
source tree, and has the web inspector on. It is never shipped.

## Test

```
make -C go test                  # go test -race (dev tags), plus the packaged variant
make -C go bdd                   # the godog suite (-tags bdd)
make -C go vet                   # vet for this OS, windows and darwin
make -C go fmt-check
make -C go probe                 # Xvfb smoke probe (-tags 'dev probe')
go test ./internal/nodescan -run TestBaseline    # Node-use baseline of the renderer
```

The CI equivalent is `.github/workflows/go-ci.yml`.

## Release build

```
make -C go release               # npm ci, bundle, stage, build -tags production, checksums
```

Writes `go/dist/workbench-<os>-<arch>/` (binary, `data/credits.db`, `go-modules.txt`,
`BUILD-INFO.txt`, `SHA256SUMS`). The binary is made with `-tags production` (never `dev` or
`probe`; refused at several levels), `-trimpath`, `-ldflags '-s -w'`, and embeds the renderer.
It ignores `AXONOPS_WORKBENCH_ROOT` and refuses to run with the web inspector on.
`REQUIRE_CQLAI=1 REQUIRE_SQLITE=1` fail the build when the CQL driver or the SQLite driver
(`modernc.org/sqlite`, for the About credits; add it to `go.mod`) cannot be linked,
instead of dropping them with a warning. Installers, signing and the release workflow
(`.github/workflows/go-release.yml`) are described in `docs/go-packaging.md`.

## Upgrading from the Electron build

Workspaces, connections, settings and saved credentials are files and keychain entries
the Go build reads as before. What the Electron renderer kept in the browser's
localStorage is not carried over: the query history of each connection, custom keyboard
shortcuts, the zoom level, the AxonOps-integration toggles, the fullscreen-modal choices
and a dismissed update. They start empty and are kept again from the first run. Reading
Electron's `Local Storage` (a Chromium LevelDB under the old user data folder) was
considered and left out: it needs a LevelDB reader the module does not have, and the old
files cannot be checked against a real profile here.

The Go build's own localStorage is persistent: on Linux it is under
`$XDG_DATA_HOME/axonops-workbench/localstorage` (the Wayland app id and program name, see
`docs/go-packaging.md`), on macOS in the WebKit data of the app's bundle, on Windows in the
WebView2 profile under `%APPDATA%`. `scripts/smoke-probe.sh` with
`SCENARIOS="storage-write storage-read"` writes keys, restarts the app on the same folders
and reads them back (checked on Linux only).

## Proxy and CA bundle

The update check and the Vault/OpenBao calls follow `HTTP_PROXY`, `HTTPS_PROXY` and
`NO_PROXY`, and trust the system roots plus `SSL_CERT_FILE` / `SSL_CERT_DIR`. Set them in
the environment the app is started from; the app has no setting of its own for them, and
the Electron build had none either. Every such client is made by `internal/httpclient`
(verification is never switched off); a test fails the build if one is made another way.
