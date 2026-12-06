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
| macOS `.app`, zip, dmg, pkg (arm64 and x64), signing, notarisation | Written (`scripts/package-macos.sh`); flow exercised only with stub tools on Linux. Never run on macOS |
| Windows NSIS installer | Built with makensis 3.11 from a cross-built exe (no warnings). Not run on Windows; signing not run |
| Windows MSI (WiX 3) | `installer.wxs` is well-formed XML; never compiled (no WiX here), never run |
| `.github/workflows/go-release.yml` | YAML parsed (js-yaml) and every bash step passed `bash -n`; actionlint not available offline; never run on GitHub |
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

- Windows: before `go build`, `go run ./tools/winres` writes `cmd/workbench/rsrc_windows_<arch>.syso` (gitignored, removed when the script exits)
  with the icons (`axonops-icon-256x256.ico` and `-128x128.ico`), the version resource (AxonOps Workbench, AxonOps Limited,
  `VERSION` or `package.json`) and a manifest (`asInvoker`, Windows 10/11, per-monitor DPI, long paths, common controls 6).
  The tool is standard library only; the built exe is checked with `go run ./tools/winres -check <exe>`, and `package-windows.sh` repeats the check.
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
| `make -C go package-windows` | `AxonOps.Workbench-<ver>-win-x64.exe` (NSIS) and `.msi` (WiX 3) | `makensis`; WiX 3 `candle` and `light` (`REQUIRE_MSI=1` fails without them, otherwise the MSI is skipped with a warning); a release built with `GOOS=windows` (cgo off works from Linux) |
| `make -C go package-macos` | `AxonOps.Workbench-<ver>-mac-<arch>.{zip,dmg,pkg}`, `.sha256sum` each; `<arch>` is `arm64` or `x64` from the release folder | macOS; one run per architecture; unsigned (pkg included) unless the variables below are set |
| `make -C go sbom VERSION=x.y.z` | `sbom.spdx.json`, `sbom.cyclonedx.json` in `dist/packages` | python3; reads every `dist/workbench-*/go-modules.txt` |
| `make -C go check-assets VERSION=x.y.z` | none; fails when `dist/packages` differs from `packaging/assets.txt` | bash |

macOS, the two architectures on one Apple silicon Mac (the x64 build is a cgo cross-build with the Xcode toolchain):

```
make -C go release && make -C go package-macos                                        # arm64
make -C go deps-node bundle stage-assets
GOARCH=amd64 CGO_ENABLED=1 make -C go release-build package-macos REQUIRE_CQLAI=1      # x64
```

Linux layout: `/opt/axonops-workbench/{workbench,data/credits.db}`, `/usr/bin/axonops-workbench`
symlink (the binary resolves its real path, so the data is found), `.desktop` file, hicolor
icons (16, 64, 128, 256, 512), licence and NOTICE under `/usr/share/doc/axonops-workbench`.
The tar.gz has one top-level folder named like the file without `.tar.gz`.
macOS layout: `AxonOps Workbench.app/Contents/{MacOS/workbench, Resources/data/credits.db,
Resources/axonops-icon-512x512.icns, Info.plist}`, bundle id `com.axonops.workbench.cassandra`;
`creditsPath` reads `Contents/Resources/data` inside a bundle so no data file sits in `MacOS`.

### Release workflow (`.github/workflows/go-release.yml`)

Mirrors `release.yml`: same tag trigger (`v*`), same matrix, same file names, a draft release that is published
after the upload. Jobs:

- `meta`: version and mode. A tag push gives the tag and `dry=false`; a manual run gives `0.0.0-dryrun.<run number>`
  (or the `version` input) and `dry=true`.
- `build` (Linux amd64 and arm64 on ubuntu-24.04, macOS arm64 and x64 on macos-15, Windows x64): `make release REQUIRE_CQLAI=1`
  (macOS: bundle and stage, then `release-build` with `GOARCH` for the leg), package, sign when the secrets exist,
  upload `packages-<name>` and `modules-<name>` (the `go-modules.txt` lists). The Wails CLI is not used: the shell is built
  with `go build` and the tags above.
- `assemble` (read-only): merges the module lists into `sbom.spdx.json` and `sbom.cyclonedx.json`, writes `SHA256SUMS`
  (over everything except the per-file `.sha256sum` and itself), and runs `scripts/check-assets.sh` against `packaging/assets.txt`.
  The per-file `.sha256sum` files stay because the Homebrew job reads them. Output artifact: `release-files`.
- `publish` (the only job with `contents: write`): runs only for a tag push with the repository variable
  `GO_RELEASE_PUBLISH=true`. It creates the draft release when none exists (`--generate-notes`, `--prerelease` for tags
  containing `internal`, as `release.yml`), uploads with `--clobber`, then publishes the release.

Dry run: Actions, "Go release", Run workflow, on any branch (the workflow file must be on the default branch for the button
to appear). Everything is built unsigned (the Apple and Azure steps are skipped whatever secrets exist), nothing touches a
release, and the files are in the `release-files` artifact for 30 days. Unsigned macOS files carry the quarantine flag after
download: `xattr -dr com.apple.quarantine <file or app>`.

`release.yml` (Electron) still runs on the same tags and now writes the same names for every platform, so the two would
overwrite each other. Cut-over order: (1) dry run and the checklist below pass; (2) on a pre-release tag with
`GO_RELEASE_PUBLISH` set and `release.yml` still active, expect the Go files to replace the Electron ones with `--clobber`
(or disable `release.yml`'s tag trigger first); (3) port `release-brew`, `release-debian-redhat` and the SBOM job, which
this workflow does not do (they write to other repositories, and the Homebrew job needs `mac-arm64.zip` and `mac-x64.zip`,
which now exist under the same names); (4) remove the `release.yml` tag trigger and set the variable.
Actions are SHA-pinned (resolved earlier with the GitHub API; none added offline); secrets are passed through `env:` only.

### Signing

Same tools and options as `release.yml` and `package.json`; no new secret or variable.

| Platform | What is signed | How |
|----------|----------------|-----|
| macOS | the app | `codesign --options runtime --timestamp` (hardened runtime) with `resources/entitlements.mac.plist`, the Developer ID Application identity from `CSC_LINK`; `resources/workbenchcassandra.provisionprofile` embedded as `Contents/embedded.provisionprofile` (and copied to `Contents/`, as `extraFiles`); notarised with `notarytool` (`APPLE_ID`, `APPLE_APP_SPECIFIC_PASSWORD`, `APPLE_TEAM_ID`) and stapled before the zip and dmg are made |
| macOS | dmg | signed, notarised and stapled (Electron left the dmg unsigned; this is stricter) |
| macOS | pkg | `productbuild --sign` with the Developer ID Installer identity from `CSC_INSTALLER_LINK`, notarised and stapled |
| Windows | `workbench.exe`, the uninstaller built into the NSIS installer, the installer exe, the msi | `azuresigntool sign ... -fd sha256 -tr http://timestamp.digicert.com` against the Key Vault certificate (`scripts/azsign.cmd`; makensis calls it on the uninstaller through `!uninstfinalize`) |

When the run signs, the workflow then verifies it and fails on any problem: `scripts/verify-macos.sh` unpacks the zip, mounts the dmg and checks `codesign --verify --deep --strict`, the
hardened-runtime flag, the keychain entitlement, `spctl -a -vv` (exec, open and install types), `xcrun stapler validate` for app, dmg and pkg, and `pkgutil --check-signature`; on Windows
`Get-AuthenticodeSignature` must say `Valid` with a timestamp on `workbench.exe`, the installer, the msi and, after a silent install, the installed exe and the uninstaller.

Policy: a tag push with `GO_RELEASE_PUBLISH=true` fails in the first job if any of the eleven signing secrets is empty, before anything is built, so an unsigned release is never published.
The dry run and tag pushes that do not publish may be unsigned (a dry run never signs, even with the secrets set; a tag run signs whenever its secrets exist).

### Asset names and the update dialog

The update dialog (`renderer/js/init.js`, "assetPlatform") lists release files whose lower-cased name contains `linux`, `mac` or `win`
and not `sha256`, then keeps those containing `x64`/`amd64` or `arm64`; if that leaves none it lists all of the platform's files.
Consequences, all covered by `go/internal/services/updater/assets_test.go`:

- Names stay `AxonOps.Workbench-<ver>-<linux|mac|win>-<arch>.<ext>` (`packaging/assets.txt` is the list; `check-assets.sh` enforces it in the workflow).
- `SHA256SUMS` and the SBOMs carry no platform word, so they are never offered.
- macOS files are `-mac-arm64` and `-mac-x64`: Apple silicon is offered the arm64 set, Intel the x64 set, as in the Electron release.
- Windows is offered the `-win-x64.exe` and `-win-x64.msi`.
- The rpm names (`x86_64`, `aarch64`) match neither architecture word, as in the Electron release: Linux users see the deb and the tar.gz only.
  Fixing that means changing the shared renderer rule.
- The Go updater (`internal/services/updater`) lists release assets without choosing among them; it only checks that each name is safe.

Secrets and variables (names as in `release.yml`; nothing new to create). Missing secrets mean unsigned files, except when the run is going to publish (below).

| Purpose | Name | Used by |
|---------|------|---------|
| macOS app certificate (Developer ID Application, base64 p12) | secrets `CSC_LINK`, `CSC_KEY_PASSWORD` | app signing; both required or the macOS steps run unsigned |
| macOS installer certificate (Developer ID Installer, base64 p12) | secrets `CSC_INSTALLER_LINK`, `CSC_INSTALLER_KEY_PASSWORD` | signed pkg (an unsigned pkg is built without them) |
| Notarisation | secrets `APPLE_ID`, `APPLE_APP_SPECIFIC_PASSWORD`, `APPLE_TEAM_ID` | app, dmg and pkg notarised and stapled (the app is stapled before it goes into the zip and the dmg) |
| Windows signing (Azure Key Vault, AzureSignTool) | secrets `AZURE_CREDENTIALS`, `AZURE_TENANT_ID`, `AZURE_KEY_VAULT_URI`, `AZURE_KEYVAULT_CERT_NAME` | `workbench.exe`, the uninstaller inside the installer, the installer exe and the msi; all four required |
| Publishing | variable `GO_RELEASE_PUBLISH` = `true`; the built-in `GITHUB_TOKEN` | the `publish` job |

The signing identity names are read from the imported certificates (`security find-identity`), so no name is set in the
workflow. The team id `UJ776LUP23` is in the entitlements (keychain access group) and `Info.plist` (`ElectronTeamID`).
Not ported because they belong to the other repositories' jobs: `BREW_SSH_KEY`, `SERVICE_ACCOUNT_KEY`.

## What needs secrets, a Mac or Windows (manual steps)

Nothing below was run. The workflow skips each signing step when its secrets are absent and ships unsigned files.

1. Add the secrets in the table above (Settings, Secrets and variables, Actions). `CSC_LINK` and `CSC_KEY_PASSWORD` sign the app;
   `CSC_INSTALLER_LINK` and `CSC_INSTALLER_KEY_PASSWORD` sign the pkg; the three Apple ID ones notarise; the four `AZURE_*` ones sign Windows.
2. Run the dry run, download `release-files`, and go through the checklist below.
3. Push a test tag (for example `v0.0.1-test1`) with `GO_RELEASE_PUBLISH` unset, and check the signed artifacts of the run
   (the signing steps do run on a tag push when the secrets exist). Delete the tag afterwards. Set the variable only for the cut-over above.
4. Windows: check the icon and version by eye on the signed exe (Windows test checklist, step 8).
5. Not done at all: apt/yum repository upload, Homebrew cask, artifact attestations, third-party notices, `modernc.org/sqlite` in `go.mod`
   (needs network).

## Test checklist (run on real machines)

Install the Electron build of the previous release first (the one users have), create data in it, then go through each
section. Record the data directory, the connections and their saved secrets before upgrading.

Before any machine: take the files from the dry run (unsigned) or from a test tag (signed); verify
`sha256sum -c SHA256SUMS` (`shasum -a 256 -c` on a Mac) and the matching `.sha256sum`.

### macOS, arm64 and x64 (one Mac each; on Apple silicon the x64 build runs under Rosetta, which proves little: use an Intel Mac for x64 if one exists)

1. `lipo -archs "AxonOps Workbench.app/Contents/MacOS/workbench"` prints `arm64` (arm64 file) or `x86_64` (x64 file).
2. Signed builds: `codesign --verify --deep --strict -vv`, `codesign -d --entitlements - <app>` shows the keychain access groups
   of `resources/entitlements.mac.plist`, `codesign -d -r- <app>` and the same command on the Electron app show the same team id
   (`UJ776LUP23`), `spctl -a -vv <app>` says accepted (notarised), `xcrun stapler validate <app>`, `<dmg>`, `<pkg>`, and
   `pkgutil --check-signature <pkg>` (the workflow ran these already; repeat them on the downloaded files).
3. Install each of the three: dmg (drag to Applications), zip (unzip, move to Applications), pkg (double click; installs into
   `/Applications`). Unsigned builds: `xattr -dr com.apple.quarantine` first.
4. Launch; the first window appears; About shows the version.
5. Upgrade over the Electron app (same name in `/Applications`, replace): the data directory is unchanged, the connections are listed,
   saved secrets are still readable (open a connection that uses one) and no new keychain prompt for the old entries, or one
   prompt that is accepted once. A refusal means the signing identity or the provisioning profile differs from the Electron app: compare step 2.
6. Uninstall (drag to the bin): nothing in the home directory is removed.
7. Update dialog: with the previous version installed, the dialog lists only `-mac-arm64.*` on Apple silicon, only `-mac-x64.*` on Intel, and no `sha256sum`, `sbom` or `SHA256SUMS`.

### Windows (10 or 11, x64; a clean user account and one with the Electron app installed)

1. Run `AxonOps.Workbench-<ver>-win-x64.exe`: licence page, then progress, no directory or finish page, nothing launches.
   It installs to `%LOCALAPPDATA%\Programs\axonops-workbench\AxonOps Workbench.exe`, with `AxonOps Workbench` shortcuts on the desktop and in the
   Start menu, and one entry in Settings, Apps (publisher AxonOps). Signed: `signtool verify /pa` on the installer, the msi, the installed exe and `Uninstall AxonOps Workbench.exe`.
2. Upgrade over the Electron NSIS install: run the new exe with the Electron app installed (closed). The old files are replaced in the same
   folder, the old entry becomes the new one (version changes, no second entry), and no "remove all application data" question appears.
   `%USERPROFILE%\axonops-workbench` and `%APPDATA%\axonops-workbench` are untouched; connections and saved secrets are still there
   (Windows Credential Manager entries still readable). With the app running, the installer offers Retry and Cancel.
3. Launch from the Start menu shortcut. WebView2: on a machine without it the installer downloads and installs it.
4. Silent: `AxonOps.Workbench-<ver>-win-x64.exe /S`, then `"%LOCALAPPDATA%\Programs\axonops-workbench\Uninstall AxonOps Workbench.exe" /currentuser /S`: no dialogs, the data directory stays.
5. Uninstall from Apps: asks "Do you want to remove all application data?"; No keeps `%USERPROFILE%\axonops-workbench`, Yes removes it. Shortcuts and the registry keys
   `HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\1c274e24-2280-5acd-86a6-6f8a4f8ebd28` and `HKCU\Software\1c274e24-2280-5acd-86a6-6f8a4f8ebd28` are gone.
6. MSI: `msiexec /i AxonOps.Workbench-<ver>-win-x64.msi` installs per user to the same folder with the same shortcuts; over the Electron MSI it upgrades in place
   (`msiexec /i ... /l*v msi.log`; the log shows `MajorUpgrade`/`FindRelatedProducts` removing the old product, upgrade code `3C9878B4-8A7F-5569-96A0-377644341AD6`).
   An NSIS install and an MSI install of the same app are separate products: test each over its own Electron counterpart. `msiexec /x` removes it.
   This file was never compiled before the dry run: if `light` fails, the log of the "Package (windows)" step has the error.
7. Update dialog: lists `-win-x64.exe` and `-win-x64.msi`.
8. Executable identity: the installed `AxonOps Workbench.exe` shows the AxonOps icon in Explorer (large and small views), the taskbar, the pinned
   shortcut and Alt-Tab. Properties, Details shows product name AxonOps Workbench, company AxonOps Limited, copyright `©2025 AxonOps Limited`,
   and file and product version equal to the release (file version `x.y.z.0`). Text is sharp on a 150% or 200% display and on a second monitor
   with a different scale (per-monitor DPI). No UAC prompt on start (`asInvoker`).

### Ubuntu (24.04, and 22.04 if supported)

1. `sudo apt install ./AxonOps.Workbench-<ver>-linux-amd64.deb` (with the Electron deb installed: it upgrades the same package name). Dependencies are
   pulled in (`libwebkit2gtk-4.1-0`, `libgtk-3-0t64`, `libsoup-3.0-0`, `libsecret-1-0`, `libx11-6`).
2. After an upgrade: `command -v axonops-workbench` prints `/usr/bin/axonops-workbench` and `readlink -f` of it is `/opt/axonops-workbench/workbench`
   (the Electron removal script deletes the link; the postinst puts it back). `/opt/AxonOps Workbench` is gone.
3. The launcher: Name "AxonOps Workbench", category Development, no terminal, icon shown (`gtk-update-icon-cache` ran). `grep -E 'Exec|Terminal|Keywords' /usr/share/applications/axonops-workbench.desktop`.
   `--no-sandbox` is not passed on purpose (no Chromium).
4. Launch from the menu and from `axonops-workbench`. Data directory, connections and saved secrets (libsecret, GNOME Keyring) from the Electron version are still there.
5. `sudo apt remove axonops-workbench`: link, launcher and icons removed, home directory untouched. `sudo apt install` of the tar.gz is not applicable: unpack
   `AxonOps.Workbench-<ver>-linux-x64.tar.gz` (one folder named like the file) and run `./workbench` from it.
6. Update dialog: lists the `-linux-amd64.deb` and `-linux-x64.tar.gz` (the rpm names are not offered, as before).

### RHEL 9

1. First, before installing anything: `dnf repoquery --whatprovides 'libwebkit2gtk-4.1.so.0()(64bit)'` and the same for `libsoup-3.0.so.0()(64bit)`.
   If nothing provides them (RHEL 9 ships `webkit2gtk3`, API 4.0), the rpm cannot be installed there: record that and stop; this is the open question in #1105.
2. `sudo dnf install ./AxonOps.Workbench-<ver>-linux-x86_64.rpm` (and, with the Electron rpm installed, `sudo rpm -U`): dependencies resolve, `command -v axonops-workbench`
   works after the upgrade (the rpm `posttrans` restores the link), the launcher appears, the app starts.
3. Data, connections and saved secrets from the Electron version are still present. `sudo dnf remove axonops-workbench` cleans up.

## Distro support and documented changes

| Target | Package | Depends on | Status |
|--------|---------|------------|--------|
| Debian 12/13, Ubuntu 22.04+ | deb | `libwebkit2gtk-4.1-0`, `libgtk-3-0`, `libsoup-3.0-0`, `libsecret-1-0`, `libx11-6`, `libc6 >= 2.34` | deb built and its binary ran on Debian 13 (arm64); other releases not tried |
| Fedora | rpm | sonames: `libwebkit2gtk-4.1.so.0`, `libjavascriptcoregtk-4.1.so.0`, `libgtk-3.so.0`, `libsoup-3.0.so.0`, `libsecret-1.so.0`, `libX11.so.6` (Fedora packages: `webkit2gtk4.1`, `gtk3`, `libsoup3`, `libsecret`, `libX11`) | requirement list read in the built rpm; not installed |
| RHEL/CentOS/Rocky 9 | rpm | as above | Open (#1105): whether a repository provides `libwebkit2gtk-4.1.so.0` is unchecked, so support may be lost (checklist, RHEL 9, step 1) |
| Any glibc >= 2.34 with webkit2gtk-4.1 | tar.gz | libraries as above | not run |

Direct libraries of the gtk3 build (`objdump -p`): `libwebkit2gtk-4.1`, `libjavascriptcoregtk-4.1`,
`libgtk-3`, `libsoup-3.0`, `libgdk-3`, `libgdk_pixbuf-2.0`, `libglib/gio/gobject-2.0`, `libX11`, `libc`
(highest symbol GLIBC_2.34 as built here). `libsecret` is loaded at run time for the keychain.
GTK4/webkitgtk-6.0 is the Wails default; revisit when those are the baseline.

Changes against the Electron release. What now matches: file names and the set of files (including `.msi`, the three macOS
files per architecture and a `.sha256sum` for each), per-architecture macOS builds with hardened runtime, the same entitlements
file, provisioning profile (embedded and in `Contents`), team id, notarisation, pkg into `/Applications`; the NSIS
installer's scope, folder, executable and shortcut names, registry keys, licence page, no launch at the end and the uninstall data
prompt; the MSI's upgrade code, scope, folder and shortcuts; the deb package name, desktop name, keywords, terminal and category,
the tar.gz folder name. What differs on purpose:

- No AppImage: electron-builder did not produce one (`linux` target was `tar.gz deb rpm`).
- The runtime dependency list changes from Chromium's (`libnss3`, `libcups2`, `libgbm1`, ...) to webkit2gtk-4.1 and GTK3
  (the rpm names sonames, the deb names packages). Distributions without `webkit2gtk-4.1` (older than Debian 12 / Ubuntu
  22.04) are no longer supported. The CI runner image sets the glibc floor (ubuntu-24.04, not `release.yml`'s newer image).
- `--no-sandbox` is gone; the `.desktop` entry has `Exec=axonops-workbench` (no `%U`), `StartupWMClass=axonops-workbench`
  (the program name the app sets) and an icon name instead of a path; hicolor icons in five sizes are installed.
- Linux install folder is `/opt/axonops-workbench`, not `/opt/AxonOps Workbench`; `/usr/bin/axonops-workbench` is a package-owned
  link, not an `update-alternatives` entry, and there is no AppArmor profile or `chrome-sandbox`.
- Windows: the installed exe is named `AxonOps Workbench.exe` like Electron's, but there is no `resources\app.asar` tree; the old uninstaller is
  not run for an upgrade (it would ask about deleting data), its files are deleted instead; the AppUserModelID is not set on the NSIS
  shortcuts (it is on the MSI start menu one), so a taskbar pin made from the Electron shortcut may need re-pinning. An Electron install
  made for all users (`/allusers`, not the default) is not replaced. The MSI is x64 only, as WiX 3 has no arm64.
- macOS: no Mac App Store flavour (`mac:mas`); the dmg has no background or window layout.
- The Homebrew, apt and yum publishing jobs of `release.yml` and the jest run are not in `go-release.yml`. `SHA256SUMS`, which `release.yml` does not write, is added.
- Windows arm64 is not built (Electron did not either); the scripts accept it for the NSIS installer.

## Not verified here

- Anything on macOS: app launch, codesign, notarisation, stapling, the keychain access group
  with the embedded provisioning profile, the keychain import script, the identity lookup by `security find-identity`,
  the arm64 runner's cgo cross-build to x64.
- Windows: that Explorer, the taskbar and Alt-Tab show the embedded icon (the resources are verified by parsing the linked exe, not on a screen), running either installer, the replacement of an Electron install, WebView2 install (downloaded at install time from Microsoft,
  not hash-checked), signing, and compiling the MSI (WiX 3.14.1 is installed with choco when the runner image lacks it; that version
  and `choco install wixtoolset` were not tried). The NSIS script compiles without warnings with makensis 3.11 here.
- Linux x86_64 packages, installing the rpm or the deb postinst on a real system.
- `go-release.yml` on GitHub, including the dry run; `make`, `nsis` and WiX installation on `windows-latest` (installed with choco).
- Reproducibility of the packages (the tar.gz is normalised; deb/rpm timestamps are not checked).

## Left for #1109 and the epic

- Run the workflow on a test tag with the secrets set and fix what breaks; check the signing identities.
- Decide the cut-over from `release.yml` (tag trigger, brew cask, apt and yum jobs, SBOM job), order above.
- Windows exe resources; Windows arm64 if wanted.
- Artifact attestations (`id-token: write` and `attestations: write` on the publish job only). The SBOM lists Go modules only, without licence data.
- `modernc.org/sqlite` is not in `go.mod` (the first start now writes its own `app-config.cfg`)
  (no About credits in a release until it is).
- Binary size (79 MB) is above the 20-40 MB goal.
