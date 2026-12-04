# Go + Wails packaging and CI (issue #1109)

Status of each piece. "Verified" means it was run in the dev container (Debian 13,
linux/arm64, Go 1.27.4, WebKitGTK 2.54.3, Xvfb). Everything else is a TODO and has
not been run.

## What exists

| Piece | State |
|-------|-------|
| `make -C go release` (npm ci, bundle, stage, build, checksums) | Verified on linux/arm64 except `npm ci` (no network) |
| Packaged binary starts and serves the embedded renderer | Verified under Xvfb (intro window rendered) |
| dev/probe tag guard (compile time, Makefile, script, tests) | Verified |
| `.github/workflows/go-ci.yml` | Parsed as YAML only; never run on GitHub |
| Windows and macOS cross-compile (`go build`/`go vet`) | Verified from Linux (windows with cgo off, darwin with `-tags purego` and cgo off). The native macOS/cgo build and any run are not verified |
| Linux deb/rpm (nfpm), AppImage | Not written: `nfpm` is not installed here, so a config could not be validated |
| macOS `.app`, signing, notarisation | Not written |
| Windows NSIS/MSI, WebView2 bootstrapper | Not written |

## Release build

```
make -C go release                  # npm ci --ignore-scripts, bundle, stage-assets, build
make -C go release SKIP_NPM=1       # node_modules already installed
make -C go repro-check              # build twice, compare bytes (after release has staged)
make -C go release-build REQUIRE_CQLAI=1 REQUIRE_SQLITE=1   # fail rather than drop either
```

Output: `go/dist/workbench-<os>-<arch>/` with `workbench[.exe]`, `data/credits.db`
(the About credits; the app looks for it next to the executable), `go-modules.txt`
(`go version -m` of the binary: every module with its version and hash, the
SBOM for now), `BUILD-INFO.txt` and `SHA256SUMS` (sha256sum, or `shasum -a 256` on macOS).

What the recipe does and refuses:

- Tags: `production`, plus `gtk3` on Linux. `dev` and `probe` are refused by the
  Makefile (`RELEASE_EXTRA_TAGS`, `TAGS`, `GOFLAGS=-tags`), by `scripts/release.sh`,
  and at compile time by `cmd/workbench/production_guard.go`. After the build the
  binary's own tag list (`go version -m`) is read back and must contain
  `production` and neither of the others. Tests: `production_guard_test.go`.
- `-ldflags '-s -w'` (plus `-H windowsgui` on Windows) and `-trimpath`.
- The renderer is embedded: `tools/bundle/stage.mjs` copies the served set into
  `go/cmd/workbench/embedded/` (git-ignored), `assets_embed.go` embeds it. A binary
  built without staging refuses to start and says so. The packaged binary reads no
  `AXONOPS_WORKBENCH_ROOT` and extracts nothing to disk.
- `cqlai_public` (the real CQL driver) and `modernc_sqlite` (the credits database
  driver, `cmd/workbench/sqlite_modernc.go`) are added only when their modules
  resolve (`go list -deps`). If not, the recipe prints a `WARNING ... OFF` line
  and records `missing:` in `BUILD-INFO.txt`; `REQUIRE_*=1` makes it an error.
  **`modernc.org/sqlite` is not in `go.mod` yet**: until `go get modernc.org/sqlite`
  and `go mod tidy` are run with network, a release has no About credits
  (`ErrUnavailable`). A release without `cqlai_public` cannot connect to a cluster,
  so the release workflow must set `REQUIRE_CQLAI=1`.
- Size: the binary is about 79 MB on linux/arm64: 51 MB of staged renderer plus 14 MB of
  bundles, uncompressed. The 20-40 MB goal of the epic is not met; compression of the
  embedded tree or dropping the files the bundles make redundant is a follow-up.

Embedded `node_modules`: only the packages the renderer loads by path
(`packages` in `tools/bundle/stage.mjs`, from `renderer/js/init.js` and `intro.js`).
`ldrs` is imported by `intro.js` but is not in `package.json`; it is copied when
present. A package the renderer starts to load later must be added to that list.
The list was checked against a source search, not by exercising every window.

### Reproducible builds

Same source tree, same Go toolchain (`go.mod` `go 1.27.4`, CI uses `GOTOOLCHAIN=local`
with `setup-go`) and same tags give the same bytes: `-trimpath` removes build paths,
no timestamps or version strings are injected, and the second build in
`make repro-check` is compared with `cmp` (verified: identical). Not bytes-identical across
different hosts or Go patch levels, nor if `node_modules` differs (the bundles and
staged files come from it): `npm ci` from the lock file is the pin. The Go VCS stamp
records the commit and whether the tree was dirty; build from a clean checkout.
cgo links the system webkit/gtk headers, so a Linux build is only reproducible on the
same distribution image. Not yet verified: reproducibility across two machines.

## CI (`.github/workflows/go-ci.yml`)

Jobs: `lint` (gofmt, vet for linux gtk3, linux production, windows, darwin purego),
`test` (`-race -tags 'bdd gtk3'`, and the packaged variant of `cmd/workbench`),
`nodescan` (baseline), `release-build` (bundle, `make release`, `make repro-check`,
checksum check, unsigned artifact), `compile` (linux-arm64, windows-amd64,
macos-arm64, macos-amd64, compile only), `security` (govulncheck blocking,
staticcheck and gosec informational). Workflow-level `permissions: contents: read`,
no secrets, no hosted-action secrets, `persist-credentials: false`,
`timeout-minutes` on every job, concurrency cancel.

Actions are pinned to full SHAs resolved with the GitHub API (checkout v7.0.1, setup-go
v7.1.0, setup-node v7.2.0, upload-artifact v7.0.2). Tool versions for `go install`
(govulncheck v1.10.0, staticcheck 2026.2.2, gosec v2.30.0) are pinned by version, not
by hash. The existing Electron workflows still use tags (`@v4`, `@v6`) and are untouched.

## Linux (TODO)

- Packages: deb and rpm with nfpm (as in #1109), possibly AppImage. Not written; nfpm
  config must be validated with `nfpm package` before it is committed.
- Measured on the built binary (Debian 13 host): direct dependencies are
  `libwebkit2gtk-4.1.so.0`, `libjavascriptcoregtk-4.1.so.0`, `libgtk-3.so.0`,
  `libsoup-3.0.so.0`, `libgdk-3`, `libgdk_pixbuf-2.0`, `libglib-2.0`, `libgio-2.0`,
  `libgobject-2.0`, `libX11`, `libc`. Highest glibc symbol used: GLIBC_2.34, as built here
  (a build on an older image may need less; the baseline is whatever image CI builds on).
  Package names: Debian/Ubuntu `libwebkit2gtk-4.1-0` and `libgtk-3-0`; the Electron deb's
  list (`libnss3`, `libcups2`, `libgbm1` ...) is Chromium's and no longer applies.
  `libsecret-1-0` (keychain through the Secret Service) is still needed at run time.
- **RHEL/CentOS 9 is unresolved (#1105).** `webkit2gtk4.1` availability there is unverified
  and may block rpm support for those releases. Until the `dnf` check is done, the rpm target
  is limited to Fedora and distributions known to carry `webkit2gtk4.1`; document the change
  against the "existing distro support" criterion of #1109.
- GTK4/webkitgtk-6.0 is the Wails default; this build uses `-tags gtk3`. Revisit when
  those packages are the baseline.
- The Electron `.desktop` entry (name, keywords, icon `axonops-workbench`, category
  Development) and `--no-sandbox` do not carry over; the icon is
  `renderer/assets/images/axonops-icon-256x256.png`.
- Ship `config/app-config.cfg` as the seed config (Electron shipped `config` and `data`
  as extra resources); the packaged app currently takes `data/credits.db` next to the
  executable only.

## macOS (TODO, nothing signed here)

- Layout: `AxonOps Workbench.app/Contents/{MacOS/workbench, Resources/data/credits.db,
  Resources/*.icns, Info.plist}`. The credits path (`creditsPath`) expects `data/`
  next to the executable; the bundle layout needs that path decided.
- Sign with the hardened runtime and the existing entitlements
  (`resources/entitlements.mac.plist`, team ID in `package.json`), notarise, staple,
  then build the pkg/dmg. Placeholders (names only; values come from the CI secret
  store, never from files): `APPLE_SIGNING_IDENTITY`, `APPLE_ID`, `APPLE_APP_PASSWORD`,
  `APPLE_TEAM_ID`.

  ```
  codesign --force --options runtime --timestamp --entitlements resources/entitlements.mac.plist \
    --sign "$APPLE_SIGNING_IDENTITY" "AxonOps Workbench.app"
  xcrun notarytool submit app.zip --apple-id "$APPLE_ID" --password "$APPLE_APP_PASSWORD" \
    --team-id "$APPLE_TEAM_ID" --wait
  xcrun stapler staple "AxonOps Workbench.app"
  ```
  Not run; the commands are the standard ones, not tested against this binary.
- Whether the Electron provisioning profile and Keychain access groups still apply to a
  Wails binary is open (#1105 lists the Keychain and codesigning checks as manual).
- arm64 and x64: the compile matrix has both; universal binary (`lipo`) is a choice to make.

## Windows (TODO)

- Binary: `-H windowsgui`, no cgo (verified to build from Linux). Needs the WebView2 runtime:
  use Microsoft's Evergreen bootstrapper in the installer (download at install time) or the
  fixed-version runtime; neither is written.
- Installers: NSIS (as in #1109; reuse `resources/uninstaller.nsh` and the icon
  `axonops-icon-256x256.ico`) and MSI (Electron produced both). Sign with the code-signing
  certificate from the secret store (placeholders `WINDOWS_CERT`, `WINDOWS_CERT_PASSWORD`).
- arm64: the Electron matrix in `release.yml` builds Windows x64 only; the Go build can add arm64 (cgo off), decide before adding.
- The Windows WebView2 probe result is in #1105; the app itself has not been run on Windows.

## Release workflow (TODO)

A release workflow is not included: it needs secrets (signing, notarisation) and the
decisions above. It should call `make release` with `REQUIRE_CQLAI=1 REQUIRE_SQLITE=1`,
sign `SHA256SUMS`, and attach provenance (for example GitHub artifact attestations;
needs `id-token: write` and `attestations: write` on that job only). The SBOM is
`go-modules.txt` for now; a CycloneDX document (`cyclonedx-gomod`) is a follow-up.
