# AxonOps Workbench, Go + Wails shell

The Go module behind the Wails build (epic #1104). The renderer is the existing web UI
in `renderer/`, served to the system webview; the Go services replace the Electron
main process. Build orchestration notes are in `GO_MIGRATION.md`, packaging and CI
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
instead of dropping them with a warning. Signing, installers and the release workflow
are not done: see `docs/go-packaging.md`.
