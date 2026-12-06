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
| Linux deb, rpm, tar.gz (nfpm 2.43.1) | Built on linux/arm64; deb listed with `dpkg-deb -I/-c`, rpm headers and file list read; binary run from the extracted deb under Xvfb. x86_64 not built here |
| macOS `.app`, zip, dmg, pkg, signing, notarisation | Written (`scripts/package-macos.sh`); flow exercised only with stub tools on Linux. Never run on macOS |
| Windows NSIS installer | Built with makensis 3.11 from a cross-built exe (no warnings). Not run on Windows; signing not run |
| `.github/workflows/go-release.yml` | YAML parsed (js-yaml); actionlint not available offline; never run on GitHub |
| SBOM (`scripts/gen-sbom.py`), asset-name check (`scripts/check-assets.sh`, `packaging/assets.txt`) | Run here on the linux/arm64 and windows module lists; tests in `go/tests/release` and `go/internal/services/updater/assets_test.go` |
| Linux post-install and post-remove scripts | deb built, scripts listed with `dpkg-deb -I`; not installed |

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

## Packaging

Run `make -C go release` first, then the target for the platform you built on. All take
`RELDIR` (default `dist/workbench-<os>-<arch>`), `PKGDIR` (default `dist/packages`) and
`VERSION` (default: `package.json`, the workflow uses the tag).

| Target | Output in `dist/packages` | Needs |
|--------|---------------------------|-------|
| `make -C go package-linux` | `AxonOps.Workbench-<ver>-linux-{amd64,arm64}.deb`, `-{x86_64,aarch64}.rpm`, `-{x64,arm64}.tar.gz`, `.sha256sum` each | Go (nfpm runs through `go run`, or `NFPM=<path>`) |
| `make -C go package-windows` | `AxonOps.Workbench-<ver>-win-x64.exe` (NSIS) | `makensis`; a release built with `GOOS=windows` (cgo off works from Linux) |
| `make -C go package-macos` | `AxonOps.Workbench-<ver>-mac-{arm64,x64}.{zip,dmg,pkg}`, `.sha256sum` each | macOS; unsigned unless the variables below are set |
| `make -C go package-macos-universal` | `AxonOps.Workbench-<ver>-mac-universal.{zip,dmg,pkg}` | macOS; builds arm64 and amd64 (cgo cross-build), joins them with `scripts/lipo-macos.sh`; what the release workflow uses |
| `make -C go sbom VERSION=x.y.z` | `sbom.spdx.json`, `sbom.cyclonedx.json` in `dist/packages` | python3; reads every `dist/workbench-*/go-modules.txt` |
| `make -C go check-assets VERSION=x.y.z` | none; fails when `dist/packages` differs from `packaging/assets.txt` | bash |

Linux layout: `/opt/axonops-workbench/{workbench,data/credits.db}`, `/usr/bin/axonops-workbench`
symlink (the binary resolves its real path, so the data is found), `.desktop` file, hicolor
icons (16, 64, 128, 256, 512), licence and NOTICE under `/usr/share/doc/axonops-workbench`.
macOS layout: `AxonOps Workbench.app/Contents/{MacOS/workbench, Resources/data/credits.db,
Resources/axonops-icon-512x512.icns, Info.plist}`, bundle id `com.axonops.workbench.cassandra`;
`creditsPath` reads `Contents/Resources/data` inside a bundle so no data file sits in `MacOS`.

### Release workflow (`.github/workflows/go-release.yml`)

Runs on `v*` tag pushes and by `workflow_dispatch` (`tag`, `publish`). Jobs:

- `build` (linux amd64 and arm64, macOS universal on `macos-15`, windows amd64): `make release REQUIRE_CQLAI=1`
  (macOS: bundle and stage once, then `make package-macos-universal`), package, sign when the secrets exist,
  upload `packages-<name>` and `modules-<name>` (the `go-modules.txt` lists).
  The Wails CLI is not used: the shell is built with `go build` and the tags above.
- `assemble` (read-only): merges the module lists into `sbom.spdx.json` and `sbom.cyclonedx.json`, writes `SHA256SUMS`
  (over everything except the per-file `.sha256sum` and itself), and runs `scripts/check-assets.sh` against `packaging/assets.txt`.
  The per-file `.sha256sum` files stay because the Homebrew job reads them. Output artifact: `release-files`.
- `publish` (the only job with `contents: write`): runs only when `github.ref_type == 'tag'` and either a tag push with the
  repository variable `GO_RELEASE_PUBLISH=true`, or a manual run on that tag with `publish` ticked and `tag` equal to it.
  It waits (up to 10 minutes) for the release to exist, then `gh release upload --clobber`. Branch runs, pull
  requests and tag pushes without the variable never reach it.

`release.yml` (Electron) still runs on the same tags, creates the draft release and uses some of the same file names
(the Linux ones, `win-x64.exe`), so `GO_RELEASE_PUBLISH` stays unset until the cut-over. Actions are SHA-pinned (by full commit SHA, resolved earlier with the GitHub API; no new action was added offline); secrets are passed
through `env:` only; signing steps run only when the secrets exist, otherwise artifacts are unsigned.

### Asset names and the update dialog

The update dialog (`renderer/js/init.js`, "assetPlatform") lists release files whose lower-cased name contains `linux`, `mac` or `win`
and not `sha256`, then keeps those containing `x64`/`amd64` or `arm64`; if that leaves none it lists all of the platform's files.
Consequences, all covered by `go/internal/services/updater/assets_test.go`:

- Names stay `AxonOps.Workbench-<ver>-<linux|mac|win>-<arch>.<ext>` (`packaging/assets.txt` is the list; `check-assets.sh` enforces it in the workflow).
- `SHA256SUMS` and the SBOMs carry no platform word, so they are never offered.
- macOS files are `-mac-universal`: they match no architecture word, so the fallback lists them for both Intel and Apple silicon.
- The rpm names (`x86_64`, `aarch64`) match neither architecture word, as in the Electron release: Linux users see the deb and the tar.gz only.
  Fixing that means changing the shared renderer rule.
- The Go updater (`internal/services/updater`) lists release assets without choosing among them; it only checks that each name is safe.

Secret names (as in `release.yml`):

| Purpose | Secrets |
|---------|---------|
| macOS app certificate | `CSC_LINK` (base64 p12), `CSC_KEY_PASSWORD` |
| macOS installer certificate (pkg) | `CSC_INSTALLER_LINK`, `CSC_INSTALLER_KEY_PASSWORD` |
| Notarisation | `APPLE_ID`, `APPLE_APP_SPECIFIC_PASSWORD`, `APPLE_TEAM_ID` |
| Windows (Azure Key Vault, AzureSignTool) | `AZURE_CREDENTIALS`, `AZURE_TENANT_ID`, `AZURE_KEY_VAULT_URI`, `AZURE_KEYVAULT_CERT_NAME` |

The signing identity names (`Developer ID Application/Installer: AXONOPS Limited (UJ776LUP23)`)
are set in the workflow; the Installer one is copied from `release.yml`, the Application one
is inferred from it and must be checked.

## What needs secrets, a Mac or Windows (manual steps)

Nothing below was run. The workflow skips each signing step when its secrets are absent and ships unsigned files.

1. Add the secrets in the table above to the repository (Settings, Secrets and variables, Actions). The Apple ones are all-or-nothing per feature:
   `CSC_LINK` and `CSC_KEY_PASSWORD` sign the app and dmg; `CSC_INSTALLER_LINK` and `CSC_INSTALLER_KEY_PASSWORD` also make the pkg;
   `APPLE_ID`, `APPLE_APP_SPECIFIC_PASSWORD`, `APPLE_TEAM_ID` notarise and staple. The four `AZURE_*` secrets sign `workbench.exe` and the installer.
2. Check the signing identity names in the workflow (`Developer ID Application: AXONOPS Limited (UJ776LUP23)` is inferred).
3. On a Mac: `make -C go deps-node bundle stage-assets package-macos-universal REQUIRE_CQLAI=1 VERSION=x.y.z`, open the app, check
   `lipo -archs`, `codesign --verify --deep --strict`, `spctl -a -vv`, `xcrun stapler validate`, and the keychain access group with the provisioning profile.
4. On Windows: install the NSIS file on a clean machine, check WebView2 install, the Start menu entry, uninstall, and `signtool verify /pa`.
   Add the exe icon, version resource and manifest (`.syso`) first.
5. Push a test tag (for example `v0.0.1-test1`) with `GO_RELEASE_PUBLISH` unset; download the `release-files` artifact and check it.
   Delete the tag afterwards. Then set the variable only when the Electron `release.yml` tag trigger is removed.
6. Not done at all: apt/yum repository upload, Homebrew cask (needs the `mac-universal.zip` hash and a cask update), MSI, artifact attestations,
   third-party notices, `modernc.org/sqlite` in `go.mod` (needs network).

## Distro support and documented changes

| Target | Package | Depends on | Status |
|--------|---------|------------|--------|
| Debian 12/13, Ubuntu 22.04+ | deb | `libwebkit2gtk-4.1-0`, `libgtk-3-0`, `libsoup-3.0-0`, `libsecret-1-0`, `libx11-6`, `libc6 >= 2.34` | deb built and its binary ran on Debian 13 (arm64); other releases not tried |
| Fedora | rpm | `webkit2gtk4.1`, `gtk3`, `libsoup3`, `libsecret`, `libX11` | package metadata read; not installed |
| RHEL/CentOS/Rocky 9 | rpm | as above | Open (#1105): `webkit2gtk4.1` availability unchecked, so support may be lost |
| Any glibc >= 2.34 with webkit2gtk-4.1 | tar.gz | libraries as above | not run |

Direct libraries of the gtk3 build (`objdump -p`): `libwebkit2gtk-4.1`, `libjavascriptcoregtk-4.1`,
`libgtk-3`, `libsoup-3.0`, `libgdk-3`, `libgdk_pixbuf-2.0`, `libglib/gio/gobject-2.0`, `libX11`, `libc`
(highest symbol GLIBC_2.34 as built here). `libsecret` is loaded at run time for the keychain.
GTK4/webkitgtk-6.0 is the Wails default; revisit when those are the baseline.

Changes against the Electron release (issue acceptance criterion "document the changes"):

- No AppImage: electron-builder did not produce one (`linux` target was `tar.gz deb rpm`).
- The Windows MSI is dropped; only the NSIS installer is built.
- The runtime dependency list changes from Chromium's (`libnss3`, `libcups2`, `libgbm1`, ...) to
  webkit2gtk-4.1 and GTK3. Distributions without `webkit2gtk-4.1` (older than Debian 12 / Ubuntu
  22.04) are no longer supported. The CI runner image sets the glibc floor (now ubuntu-24.04).
- `--no-sandbox` is gone; the `.desktop` entry keeps name, keywords, icon and the Development category, and adds `StartupWMClass=axonops-workbench`, the program name the app sets, so the window groups with its launcher.
- macOS keeps zip, dmg and pkg but as one universal build (`-mac-universal`) instead of `-mac-arm64` and `-mac-x64`; the Homebrew cask, when ported, must use the new name.
- Windows arm64 is not built (Electron did not either); the scripts accept it.

## Not verified here

- Anything on macOS: app launch, codesign, notarisation, stapling, the keychain access group
  with the embedded provisioning profile, the keychain import script.
- Windows: running the installer, WebView2 install (downloaded at install time from Microsoft,
  not hash-checked), signing. The exe has no icon, version resource or manifest: add a `.syso`
  (`go-winres` or `wails3 generate syso`) before release; not done because the tool could not be
  fetched to test it.
- Linux x86_64 packages, installing the rpm or the deb postinst on a real system.
- `go-release.yml` on GitHub; `make` and `nsis` installation on `windows-latest` (installed with choco).
- Reproducibility of the packages (the tar.gz is normalised; deb/rpm timestamps are not checked).

## Left for #1109 and the epic

- Run the workflow on a test tag with the secrets set and fix what breaks; check the signing identities.
- Decide the cut-over from `release.yml` (tag trigger, brew cask, SBOM job) and the MSI.
- Windows exe resources; Windows arm64 if wanted.
- Artifact attestations (`id-token: write` and `attestations: write` on the publish job only). The SBOM lists Go modules only, without licence data.
- `modernc.org/sqlite` is not in `go.mod` (the first start now writes its own `app-config.cfg`)
  (no About credits in a release until it is).
- Binary size (79 MB) is above the 20-40 MB goal.
