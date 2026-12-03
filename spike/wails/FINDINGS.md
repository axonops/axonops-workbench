# Wails v3 spike: findings (issue #1105, epic #1104)

Scope: Linux-verifiable parts only. macOS and Windows were not available, so they have a human checklist below. Every "verified here" result comes from Xvfb in a Linux arm64 Debian 13 container (software rendering, no GPU, no real window manager).

## Recommendation

**Provisional GO for macOS and Windows, conditional on three gates. RHEL/CentOS 9 is unresolved and a likely blocker.**

1. Wails v3 is no longer beta: v3.0.0 and v3.1.0 are GA. v3.1.0 (2026-11-01) is the latest stable; v3.2.0 exists only as nightlies.
2. Monaco, xterm.js and Tabulator work in WebKitGTK 2.54.3 under `wails://localhost`, including the Monaco worker, the xterm canvas addon and Tabulator sorting. Go errors cross the bridge. Linux/WebKitGTK only.
3. The existing renderer cannot simply be served. It needs Electron's `nodeIntegration: true` (`ReferenceError: Can't find variable: require @js/init.js:22`). Excluding `js/external`: 83 `require(` call sites in 6 files, 160 `IPCRenderer.send/invoke/on` call sites in 17 files. This is the dominant migration cost.
4. cqlai is not importable (all packages are under `internal/`), so "run via Go cqlai" is blocked upstream. Feeds #1106.
5. RHEL/CentOS 9 is unresolved. Wails docs (v2-era) say RHEL 8-9 only ships the webkit2gtk 4.0 ABI. v3.1.0 has no 4.0 build path. Confirm with the dnf check below.

Gates before a final GO:
- G1: a human completes the manual macOS and Windows checks (typing and IME, scaling, content protection, codesigning). The automated probes pass on both.
- G2: decide how cqlai is consumed (public package, fork/vendor, or gocql directly), tracked in #1106.
- G3: product confirms whether RHEL/CentOS 9 desktop support is required. If yes and the dnf check fails, this is NO-GO for Wails v3.

## macOS result (arm64, WKWebView, dev build)

Run by a human on macOS arm64 (`evidence/macos-probe-results.json`, `evidence/macos-probe.png`). The two artifacts come from different runs: the JSON is from a run with a reachable Cassandra, the screenshot is from a run without `--cql-host`, so it shows the CQL check as `skip`. All automated checks passed: Monaco (including worker diff), xterm.js and Tabulator render and behave correctly, and Go errors cross the bridge. With a reachable Cassandra, `cql.connect-and-query` passed (`release_version=5.0.9`) through gocql, not cqlai. Not yet covered on macOS: real typing and IME, window behaviour, content protection, codesigning and Keychain. Windows is still untested.

## Windows result (x64, WebView2 / Edge 137, cross-compiled from Linux)

Run by a colleague on Windows 10/11 x64 (`evidence/windows-probe-results.json`). The binary was cross-compiled on Linux with `CGO_ENABLED=0`. All automated checks passed: Monaco (including worker diff), xterm.js and Tabulator render and behave correctly, and Go errors cross the bridge. The origin on Windows is `http://wails.localhost` (macOS uses `wails://localhost`). The CQL check was `skip` (no Cassandra on that machine); connection and query is covered by the macOS run. The tester reported the window looks identical to macOS; the screenshot is not stored here. Not yet covered on Windows: manual typing and scaling checks, content protection (`--content-protection`), and the unsigned-binary SmartScreen behaviour.

## Results per acceptance criterion

| Criterion | Status | Evidence / notes |
|---|---|---|
| Monaco | Linux, macOS and Windows (automated probe) verified; manual checks pending | `evidence/probe-results.json`, `evidence/probe.png`. Render, set/get value, typed edit, SQL tokenization, web worker (diff computed under `wails://`) |
| xterm.js | Linux, macOS and Windows (automated probe) verified; manual checks pending | buffer write/read, `onData` via `term.input`, FitAddon, CanvasAddon. Real keyboard and IME not tested |
| Tabulator | Linux, macOS and Windows (automated probe) verified; manual checks pending | DOM and data order after `setSort`. Virtual scroll, large data, editing not tested |
| Connection and query via Go cqlai | Blocked on cqlai (not importable). Connection and query via gocql verified end to end on macOS against Cassandra 5.0.9 | `internal/cql` uses `gocql/v2` v2.1.2 directly; unit-tested with a fake. The success check reports `skip`, never `pass` |
| libwebkit2gtk-4.1 on RHEL 9 | Documented, unverified against repos | see below |
| Content protection | Verified from source; Linux observed no-op; macOS/Windows runtime need human | see below |
| Go/no-go | Done | this document |

Compile-only cross-OS evidence: Windows `CGO_ENABLED=0` compiles; macOS `CGO_ENABLED=0 -tags purego` compiles (experimental backend); macOS with cgo not buildable here (no clang).

## Linux backends in v3.1.0

| Build | Requires |
|---|---|
| default, cgo | `gtk4`, `webkitgtk-6.0` (plain `go build` fails on this machine) |
| `-tags gtk3` | `gtk+-3.0`, `webkit2gtk-4.1` (used by this spike) |
| `CGO_ENABLED=0 -tags purego` | dlopen of webkitgtk-6.0 or `libwebkit2gtk-4.1.so.0`, experimental |

No backend links `webkit2gtk-4.0`.

## libwebkit2gtk-4.1 on CentOS/RHEL 9: unverified

No RPM mirror was reachable. Known: Wails' distro doc says RHEL/CentOS/Alma/Rocky 8-9 ship `webkit2gtk3` (ABI 4.0) and "4.1 is not available" (v2-era). Whether AppStream or EPEL 9 provides `webkit2gtk4.1` is unconfirmed, as is whether webkitgtk-6.0 runs on RHEL 9's GTK4.

Human check on an Alma/Rocky/RHEL 9 host:

```sh
dnf --enablerepo=epel provides 'pkgconfig(webkit2gtk-4.1)' 'pkgconfig(webkitgtk-6.0)' 'libwebkit2gtk-4.1.so.0'
dnf info webkit2gtk3 webkit2gtk4.1 webkitgtk6.0 2>&1 | grep -E 'Name|Version|Repo'
```

## Content protection (Electron `setContentProtection` equivalent)

Electron: `setContentProtection(apply)` at `main/ipc.js:286`. Wails v3.1.0: `WebviewWindow.SetContentProtection(bool)` and `WebviewWindowOptions.ContentProtectionEnabled`.

| OS | Wails implementation | vs Electron |
|---|---|---|
| macOS | `NSWindowSharingNone` / `ReadOnly` | identical |
| Windows | `SetWindowDisplayAffinity(WDA_EXCLUDEFROMCAPTURE)`, applied once visible | same API as Electron |
| Linux | empty function (`webview_window_linux.go:622`) | no-op, same as Electron |

On Linux, `--content-protection` leaves the window fully visible in a screen capture (`evidence/contentprotection.png`). The renderer already hides the option on Linux (`renderer/js/init.js:1601-1609`).

## Size and memory

| Artifact | Size |
|---|---|
| Spike, Linux arm64, dev build | 18.3 MB |
| Spike, `-tags gtk3,production -ldflags "-s -w"` | 11.8 MB |
| Electron `.app`, macOS arm64 | 538 MB |
| Electron `.pkg` | 184 MB |

Not like-for-like: the Electron figures are macOS with assets and cqlai; the spike is a Linux binary with neither. Memory (summed RSS over process tree, shared pages double counted, Xvfb, software rendering, dev build): empty page 473 MB, probe page 655 MB. No Electron figure was measured.

## Risks

| Risk | Severity | Note |
|---|---|---|
| Renderer built on Node integration | High | native/IPC surface must move to bound Go services |
| cqlai not importable; `cqlai-node` is `package main` with cgo exports via koffi | High | #1106 |
| RHEL/CentOS 9 webkit | High if RPM distros required | unresolved |
| Default Linux backend is GTK4/webkitgtk-6.0 in v3.1.0 | Medium | 4.1 needs `-tags gtk3` |
| Engine differences (WKWebView, WebView2, WebKitGTK) | Medium | verified on WebKitGTK only |
| v3.1.0 is about a month old; backend defaults already changed | Medium | pin the version |
| Content protection no-op on Linux | Low | parity with Electron |
| Generated bindings need `@wailsio/runtime` and a bundler | Low | tooling decision |

## cqlai importability (#1106)

- `github.com/axonops/cqlai` v0.4.5: Go code only in `cmd/cqlai/main.go` and `internal/...`. Importing `internal/db` fails with `use of internal package ... not allowed`.
- `github.com/axonops/cqlai-node`: `go/bindings` is `package main` with cgo exports (koffi) and imports its own `internal/`. Not importable.
- Options: (a) upstream exposes a public package; (b) fork/vendor the internal code; (c) bind gocql directly (what the spike does) and lose cqlai features. `internal/cql.Session` is the seam.

## Build notes

- Use `-tags gtk3` on Linux. `GOSUMDB=off` was needed because `sum.golang.org` is blocked in the container.
- `go.mod`/`go.sum` are not `go mod tidy` clean: `golang.org/x/term v0.46.0` could not be fetched and was supplied from a scratch file proxy (hash matched `sum.golang.org`). Run `go mod tidy` once with a working proxy.
- `scripts/prepare-frontend.sh` uses `node_modules` when populated, else `npm pack` of pinned versions.

## Human checklist: macOS (WKWebView) and Windows (WebView2)

```sh
cd spike/wails
scripts/prepare-frontend.sh
go build -o spike .        # macOS: Xcode CLT; Windows: no C compiler
./spike --results out.json --timeout 120s
```

1. `out.json` has no `fail`; compare with `evidence/probe-results.json`.
2. Monaco: highlighting, typing, selection, undo, find widget, context menu, line-number alignment at 100% and 200% scaling.
3. xterm: typing, copy/paste, resize and refit, dead keys, IME on macOS.
4. Tabulator: header sort, scroll, column resize.
5. Window: drag, resize, minimise, close, quit; no orphan processes.
6. Content protection: run with `--content-protection`, take a screenshot and a screen recording. macOS: window absent or black. Windows 10 2004+: absent. Test before and after the window is visible.
7. `--page /renderer/views/index.html --results r.json` shows the same `require` failure.
8. Windows: WebView2 runtime requirement on a clean VM.
9. macOS: codesign/notarisation and Keychain access from Go.
10. Record binary size and idle RSS.
11. CQL: `SPIKE_CQL_PASSWORD=... ./spike --cql-host HOST --cql-user USER --results out.json`; `cql.connect-and-query` must be `pass`.
