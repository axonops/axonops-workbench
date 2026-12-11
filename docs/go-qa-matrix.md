# Go + Wails build: parity matrix, manual test plan and uncovered risks

Prepared for issue #1110 (epic #1104). Date: 2026-12-04. Branch `feat/port-to-wails`, head `9f1cfa6`.

## How this was produced and how far to trust it

Claims were checked against the code, not taken from earlier reports. What was actually run for this document, in the dev container (Debian, linux/arm64, Go 1.27.4, Xvfb):

- `go test -tags 'gtk3 bdd' ./...`: all packages pass (the godog suite is about 900 scenarios in 88 feature files).
- `make probe` (Xvfb smoke probe, four scenarios `normal`, `logging`, `fresh`, `webview`): all pass (51, 52, 51 and 94 checks).
- `go run ./cmd/ipcscan -status`: the per-channel table that the matrix below is derived from (167 channels: 47 implemented, 48 answers, 37 shim-internal, 23 deferred, 12 orphan).

Not run: anything on macOS or Windows, anything against a real Cassandra (the user has tried tracing there), a real SSH bastion (the user has tried one) and a real Vault or OpenBao (the user has tried one), real Docker, the real AxonOps SaaS, the release workflow, installers.

Evidence vocabulary used in the matrix:

| Label | Meaning |
|-------|---------|
| Xvfb | Exercised by the smoke probe in a real WebKitGTK window under Xvfb. The probe covers first paint, the intro and main handshake, logging, encrypt/decrypt, keychain round trip, channel refusals, and the frame/web-window scenario. It never clicks through a workspace, a connection or a query. |
| BDD | A godog scenario in `tests/bdd/features/` drives the IPC registry over the real Go services. For CQL the driver is a fake (`tests/bdd/steps/cql_fake_test.go`), SSH uses an in-process test SSH server, Docker uses a scripted command runner. No browser is involved. |
| Unit | Go unit test of one service or handler only. |
| Verified by the user | The user ran it by hand on their own machine and said it works; not repeatable here, and the platform and server are the user's. |
| Not verified | Code exists, nothing exercises it end to end, or it needs a platform or system this environment does not have. |
| Not working | The code refuses it or cannot work as written. |
| Removed | Dropped on purpose; the reason is given. |

A "BDD" or "Unit" row means the Go side is tested. It does not mean the renderer screen that calls it works: the renderer's own files are the Electron originals, bundled unchanged, and no automated test drives them past first paint. Treat every UI-facing row as "back end tested, screen not verified" unless the Xvfb column says otherwise.

## 1. Feature parity matrix

### 1.1 Matrix

| # | Feature | Electron | Go build status | Evidence and notes |
|---|---------|----------|-----------------|--------------------|
| 1 | Start-up, intro window, licence notice, main window handshake | Yes | Works (Xvfb) | Probe checks `paint`, `windows-shown-pushed`, `first-paint`; `fresh` scenario ticks the licence box (`cassandra-copyright-acknowledged`). Linux only. |
| 2 | Single instance | Yes | Not verified | `SingleInstance` option set in `cmd/workbench/main.go`; no test starts a second process. Electron also passed argv to the first instance (`second-instance`); the Go build has no argv handling. |
| 3 | Workspaces: create, list, edit, delete, colour, custom folder | Yes | Works (BDD) | `ipc-workspaces.feature`, `ipc-workspaces-custom.feature`. No UI run. |
| 4 | Workspace import and export (folder import with inspection) | Yes | Works (BDD) | `ipc-workspaces` import scenarios (`workspaces:import-inspect`, `import`, `import-cancel`). Export path not separately identified: Not verified. |
| 5 | Connections: create, edit, delete, list, saved in workspace folder with encrypted secrets | Yes | Works (BDD) | `ipc-connections.feature`, `connections:*` channels. Secrets go to the keychain and encrypted storage. |
| 6 | Connection type Apache Cassandra: host, port, datacenter, page size, timestamp generator | Yes | Works (BDD, fake driver) | `cql-connect-*.feature`. The real driver (`cqlai_public` tag) is never exercised against a server by any test. See risk R1. |
| 7 | Authentication: username and password | Yes | Works (BDD, fake driver) | `ipc-cql-credentials.feature`, `cql-connect-credentials.feature`. |
| 8 | Authentication: Vault (path, address, token, namespace, CA cert) | Yes | Works (BDD, stand-in Vault); verified by the user against a real Vault/OpenBao on their machine | The username and password are read from Vault or OpenBao for `pty:create` and `pty:test-connection` (`group_cql_vault.go`, `services/vault`). Token typed or kept encrypted, CA picked with the file picker; the token variables of the environment are not read. |
| 9 | Astra DB (client ID, secret, secure connection bundle) | Yes | Removed | Dropped by decision. A connection saved by the Electron release with `scb` is refused at connect and test with `ErrAstraUnsupported`: "DataStax Astra DB connections are not supported, remove this connection" (`group_cql_store.go`, `group_cql.go`). |
| 10 | SSH tunnel: host, port, user, password | Yes | Works (BDD, test SSH server); a connection through a real bastion verified by the user on their machine | `ssh-tunnel-*.feature`, `ipc-ssh-tunnel.feature`. Opened inside `pty:test-connection` and `pty:create`. Which login type, host key behaviour and idle timeouts the user's bastion has were not recorded. |
| 11 | SSH tunnel: private key and passphrase | Yes | Works (BDD) | Key content or file grant plus passphrase supported by the service. Key file picked through a dialog grant. Real keys (RSA, ed25519, encrypted OpenSSH format) not tried. |
| 12 | SSH host key checking | Not enforced | Changed behaviour | Go build does trust-on-first-use into `ssh_known_hosts` and refuses a changed key (`sshtunnel/doc.go`, `ssh-tunnel-host-keys.feature`). A user whose bastion key changes is blocked until the line is removed. The UI text for this refusal is unverified. |
| 13 | TLS/SSL: CA cert, client cert and key, validate toggle | Yes | Works (BDD, fake driver) | `cql-connect-tls.feature`, `files:stage` references. TLS handshake with real material is only tested for bad material (`real_test.go`, build tag `cqlai_public`, not in CI). |
| 14 | Test connection | Yes | Works (BDD, fake driver) | `pty:test-connection` plus terminate. Payload differs from Electron: no `cqlsh.rc` path. |
| 15 | Open connection (pty:create), console, statement execution | Yes | Partly works (BDD, fake driver) | One statement per call. `TRACING`, `CONSISTENCY`, `SERIAL CONSISTENCY` and `PAGING` are answered in Go and kept per session (`ipc-cql-shell-commands.feature`); `COPY` and a file run are jobs of the session (rows 29 and 29a); `CAPTURE`, `SHOW`, `LOGIN`, `CLEAR`, `EXPAND`, `HELP` and a `SOURCE` typed in the editor answer a fixed "not available in this build" text; `DESCRIBE`/`DESC` (CLUSTER, SCHEMA, KEYSPACES, KEYSPACE, TABLES, TABLE, TYPES, TYPE, FUNCTIONS, FUNCTION, AGGREGATES, AGGREGATE, INDEXES, INDEX, MATERIALIZED VIEWS, MATERIALIZED VIEW, and a bare name) are answered in Go from the cqlai lists and CREATE statements in the words of cqlsh and `USE` switches the session keyspace through the service (`ipc-cql-describe.feature`); `FULL`, `ONLY`, `TRIGGER`, `WITH INTERNALS` and the token ring of `DESCRIBE CLUSTER` answer a fixed "not available in this build" text, never a server syntax error; `DESCRIBE TABLE` shows the table only, not its indexes. The page does not display the current keyspace; Go keeps it for unqualified names. The serial level is kept and shown but cqlai cannot send it. Multi-statement editor input must be checked by hand. |
| 16 | Query editor (Monaco), history, paging, fetch next | Yes | Not verified | Monaco loads (probe `Canceled` rejections are allow-listed). `pty:set-paging`, `pty:fetch-next-query` are BDD-tested. No editor interaction test. |
| 17 | Query cancel and stop execution | Yes | Works (BDD) | `cql-execute-cancellation.feature`, `pty:stop-source-execution`. |
| 18 | Results table (Tabulator), copy, row actions | Yes | Not verified | Renderer-only; context-menu round trips are BDD-tested (`ipc-context-menu.feature`). |
| 19 | Query tracing | Yes | Works (BDD, fake driver; Xvfb with the fake driver); verified by the user against a real cluster on their machine | `TRACING ON` traces each following statement; its output carries `data.traceSessionId` and no extra table, as in Electron. The trace button of the block asks `pty:query-tracing` and the query tracing tab shows the events (`ipc-cql-source-tracing.feature`, `ipc-cql-shell-commands.feature`). cqlai does not export the trace session ID: `cqlai/real.go` `lastTraceID` reads cqlai's unexported `traceIDs` (guarded by `TestLastTraceIDFieldsExist`); if a cqlai update renames it the button stays disabled. A trace not written yet is read again 4 times; failures, unknown IDs and non-UUID IDs answer null. Events are capped at 1000; the client address and statement parameters are left out of the summary. |
| 20 | Metadata tree: keyspaces, tables, columns, keys | Yes | Works (BDD, fake driver) | `cql-metadata.feature`, `ipc-cql-metadata.feature`. |
| 21 | Metadata tree: views, indexes, UDTs, functions, aggregates, roles, nodes | Yes | Not working | `pty:metadata` returns these as empty lists. The tree and the UDT/index context-menu actions will show nothing. |
| 22 | CQL describe (cluster, keyspace, table, index, type, function, aggregate, view) | Yes | Works (BDD) | `pty:cql-desc`. Column scope has no description. |
| 23 | Context menus (create/alter/drop keyspace, table, UDT, insert row, truncate, etc.) | Yes | Works (BDD) | `ipc-context-menu.feature`: menu built in Go from allow-listed events. Native menu look on each OS is not verified. |
| 24 | Snippets (global, workspace, connection) | Yes | Works (BDD) | `ipc-snippets-snapshots.feature`. |
| 25 | Schema snapshots: save, list, load, delete | Yes | Works (BDD) | Same feature. |
| 26 | CSV, JSON, PDF export of results | Yes | Not verified | Go path uses `saveContentWithDialog` with a save-dialog grant (`events-get-connections.js`). PDF is jsPDF in the page with `worker_threads` stubbed. No test saves a file from the UI. |
| 27 | BLOB view and convert (hex, file read and write, preview open) | Yes | Works (BDD) | `transform-blob-conversion.feature`, `crypto-metadata-blob.feature`, `shell:open` for the preview file. |
| 28 | Text diff (detect differentiation) | Yes | Works (BDD) | `transform-text-differences.feature`. |
| 29 | CQL file import (SOURCE and file execute) | Yes | Works (BDD, Xvfb with the fake driver) | The Execute file button takes dialog grants; Go splits the file (strings, quoted names, `--` `//` `/* */`, `$$` bodies, `BEGIN ... APPLY BATCH`, shell commands that end at the line) and runs it statement by statement as a job, pushing `statementsTotal/Run/Failed`, the new errors (escaped), `isComplete`, `cancelled` on `cql:file:execute:data:<id>`; the stop button ends it between statements; caps: 32 MiB file, 100,000 statements, 256 KiB per statement, one hour. `COPY`/`SOURCE` inside a file are refused (a failed statement); TRACING, CONSISTENCY, SERIAL CONSISTENCY, PAGING, USE and DESCRIBE work. `ipc-cql-file-run.feature`, `cql-file-splitter.feature`. A grant lasts 5 minutes: a run of several files whose later grants expire stops at that file with "can no longer be used". Not run against a real Cassandra. |
| 29a | COPY TO / FROM a CSV file (table menu Copy To/From, or typed in the editor with a granted file) | Yes | Works (BDD, Xvfb with the fake driver) | `cql-copy-to.feature`, `cql-copy-from.feature`, `ipc-cql-file-run.feature`. See gap F12 in `docs/go-gap-analysis.md` for the options, caps and differences from cqlsh. Not run against a real Cassandra; a table with UDT, vector or counter columns (FROM) is refused. |
| 30 | Local clusters (Docker/Podman compose projects) | Yes | Works (BDD, scripted CLI) | `docker-*.feature`, `ipc-docker.feature`. No real `docker compose` run. Podman path, Windows job objects and macOS Docker Desktop untested. |
| 31 | Local cluster migration from the old layout (`docker-migration.js`) | Yes | Not verified | In the nodescan baseline (5 `fs_sync`); no test. |
| 32 | Settings: variables | Yes | Works (BDD) | Stored via keychain slots `AxonOpsWorkbenchVars*` (`group_keychain.go`). `${NAME}` placeholders are expanded in Go when a connection is tested or opened (`services/variables`, gap analysis D6); an unknown name fails the connect with a fixed text. |
| 33 | Settings: security (content protection, logging system) | Yes | Partly works | Content protection: `Hidden from capture` has no effect on Linux (documented; the same in Electron); macOS and Windows depend on Wails and are not verified. Logging: Works (Xvfb, `logging` scenario). Logs folder row is hidden because the service does not disclose the folder (`logging:get:info` returns null). |
| 34 | Settings: languages (i18n) | Yes | Works (Xvfb, partial) | Language files are embedded and read through the build's asset registry; probe confirms `I18next` loaded. Switching language at run time and right-to-left or CJK fonts are not verified. |
| 35 | Settings: appearance (light, dark, auto) | Yes | Works (unit; not run through a real theme switch) | `theme:is-dark` answers the OS theme at start, and `ipc.PushTheme` pushes the same answer to the main window when Wails reports `events.Common.ThemeChanged` (`watchTheme` in `ipchost.go`; on Linux Wails watches the desktop portal over D-Bus, on macOS and Windows the system notifications). As in Electron, the renderer only stores the value (`isHostThemeDark`). Unit test with the host fake; no real switch was run here, and on a Linux desktop without the portal Wails cannot report a change, so `auto` follows the OS only after restart there. |
| 36 | Settings: features (AI assistant, AxonOps tab toggles, etc.) | Yes | Not verified | Toggles are renderer-side, stored in config. |
| 37 | Settings: limitation and shortcuts | Yes | Not verified | In-page JS (`shortcuts.js`). Platform key combinations (Cmd versus Ctrl) and the WebView swallowing keys have not been tested. |
| 38 | Settings: updates (check for new release, dismiss) | Yes | Works (BDD with a local server; not run against the real API) | The page's request to `api.github.com` is refused by the CSP (`connect-src 'self' wails: ...`, left as it is), so in the Go build `update.js` calls the Go channel `updater:check` (main window only). The page sends its own version only; Go asks one fixed `https` address (`services/updater`), no redirect off the host, 10 s timeout, 1 MiB cap, one request per 15 s, and answers `{available, version, url, notes, assets}` with the link built from the validated tag, the release notes as plain text (16 KiB cap, markup removed) and asset links built in Go under the project's release download address. Errors are bare sentinels. The page opens the link through `shell:open`. The update dialog shows the new version, the notes (as text, no links) and the download list of the platform. A failed manual check shows a toast instead of "latest version". `features/ipc-updater.feature`. |
| 39 | AI assistant tab | `<webview>` to `ai.axonops.cloud` | Works in a stand-in only (Xvfb) | Now an `<iframe>` (sandboxed, CSP `frame-src` exact origins) plus an "open in window" button (`webview:open`). Probe `webview` scenario uses a loopback page, not the real site. Whether the real site allows framing (`X-Frame-Options` or `frame-ancestors`) is not verified. Keychain slot for the AI assistant works (BDD). |
| 40 | AxonOps tab (dashboard of the cluster, SaaS, local cluster on localhost) | `<webview>` | Works in a stand-in only (Xvfb) | Same iframe and web-window design; allowed origins are the AxonOps SaaS origin, servers saved in a connection's AxonOps integration, and `http://localhost:<port>` of a local cluster. Session cookies and login persistence differ from the Electron webview partition: not verified. `reload-webview` preload message is gone; reload is done by setting `src`. |
| 41 | External links open in the system browser | Yes | Works (BDD) | `shell:open` accepts `http(s)` URLs and preview file names only (`ipc-opener.feature`). |
| 42 | App menu | None (menu set to null in `main.js`) | Not verified | Electron had no application menu. Wails on macOS may create a default menu (About, Quit, Edit). Edit shortcuts (copy, paste, select all) rely on it on macOS: check by hand. |
| 43 | Tray icon | None | By design none | Neither build has one. |
| 44 | macOS dock badge | Yes | Works (unit) | `badge:update` is implemented; effective only on macOS; not run there. |
| 45 | Quit, restart, fullscreen | Yes | Works (BDD) | `ipc-window-control.feature`, `terminate_test.go`. Close hook holds the first close until the page closes work areas. Not run on macOS (Cmd+Q, red button) or Windows. |
| 46 | CLI mode (`--connect`, `--import-*`, list, per `docs/cli.md`) | Yes | Partly (unit tests; a built binary was run with no display) | `--version` and `--help` are answered by `cmd/workbench/cli.go` before any window; every other command exits with status 2 and a message. No Windows console output. The rest: All `cli:*` channels are `deferred` ("not part of the windowed app's first slice"); `cli:ready` is accepted and ignored; no other argv handling in `cmd/workbench`. `docs/cli.md` describes a feature the Go build does not have. |
| 47 | Pre and post connection scripts (`script:run`) | Yes | Different (BDD, unit tests; programs run on Linux only; not tried on macOS or Windows) | The `cqlsh.rc` paths are not run (the page writes that file; a warning is shown). A saved connection has approved programs instead: picked in a file dialog from the connection card (terminal button), kept by Go in the config folder, switched on through a native confirmation, run directly with no arguments, no shell, a minimal environment, a 60 second limit and 64 KiB of output (`scripts:*`, `ipc-connection-scripts.feature`, design in the gap analysis section 7). Success is exit code 0 (Electron also failed on any stderr text). Unsaved connections skip scripts with a warning. Windows runs `.exe` and `.com` only. |
| 48 | Public key retrieval and RSA flow in renderer | Yes | Removed | By design: no key material to the renderer; crypto moved to Go. Compatible with data from the Electron app (`crypto-previous-app-compatibility.feature`, BDD). Real Electron-made data directory not tried. |
| 49 | Bash terminal | Commented out | Removed | Dead in the original. |
| 50 | Crash reporter (`custom_modules/main/reports.js`) | Not required by `main.js` | Removed | The file is not imported anywhere; no Go counterpart. |
| 51 | About dialog, credits (third-party licences) | Yes | Not working in release | Needs `modernc.org/sqlite`, which is not in `go.mod`; a release has no credits (`ErrUnavailable`) until added (`docs/go-packaging.md`). |
| 52 | Logging (session log files, log viewer) | Yes | Works (Xvfb, BDD) | `session-logging.feature`, `logging` probe scenario. |
| 53 | Keychain (secrets storage) | keytar | Works (BDD, in-memory fake; Xvfb with in-memory store) | Real OS stores not exercised: Secret Service (needs `libsecret` and a running keyring), macOS Keychain, Windows Credential Manager. With no Secret Service on Linux the real backend fails every call with the bare `keychain: unavailable` (unit test over a missing session bus: also `Get` is not "not found", and nothing is written to the home or XDG folders); there is no plaintext fallback (a source check keeps files and the environment out of the package). The keytar shim shows a toast, "the system keychain is not available, so the secrets could not be saved", at most every 30 s; the secret is not saved. |
| 54 | Security hardening (CSP, navigation guard, file sandbox, forged-push drop) | n/a | Works (Xvfb, BDD) | Probe checks CSP, nosniff, navigation guard, forged pushes. Navigation guard is a post-commit repair, not a block (see `windows.go`). |
| 55 | Packaged install: deb, rpm, AppImage, dmg/pkg, NSIS/MSI, signing | Yes | Partly | `docs/go-packaging.md`: a deb, an rpm, a tar.gz and an NSIS exe have been built on Linux (the installers were not run on their systems); the macOS dmg/pkg script ran only with stub tools; no AppImage, no MSI, no signing run. No repository, cask or MSI channel (gap analysis P3). |
| 56 | Auto-update of the installed app | No: Electron checked GitHub and opened the release page, it never installed an update (no `electron-updater`) | Same | Row 38 is the check; the dialog shows the release notes and the asset links (gap analysis F11). |
| 57 | Installer size goal (20-40 MB) | Electron 150-250 MB | Not met | Binary about 79 MB uncompressed on linux/arm64 (51 MB renderer, 14 MB bundles) per the packaging doc. Not re-measured here. |
| 58 | First-run config file (D1) and merge of new default keys on upgrade (D2) | Yes | Works (BDD, Xvfb `firstrun` and `upgrade` scenarios) | `config-first-run.feature`, `config-upgrade.feature`. |
| 59 | Saved SSH key and TLS files kept as paths by the Electron app (D3, D4) | Yes | Works (BDD with generated files) | Read once from the stored record, never from a path the page sends; a missing file asks for a new pick. No data folder made by Electron was used (R9). |
| 60 | Other `cqlsh.rc` options (D5) | Yes | Partly | Connect and request timeouts are applied; the other options are named in one log line and not applied. |
| 61 | Browser-side state: query history, shortcuts, zoom (D7) | Yes | Lost on upgrade, kept from then on | Documented in `docs/development.md`; the Go build keeps its own localStorage (Xvfb `storage-write`/`storage-read`). |
| 62 | macOS keychain items made by Electron (D8) | Yes | Not verified | Needs a Mac; see the keychain notes in the gap analysis. |
| 63 | Second launch focuses the first window (W1); window size, background, icon (W2); Linux window identity (W3) | Yes | Works under Xvfb (Linux only) | W4 (Windows exe icon and manifest) is missing. |
| 64 | Distribution channels: apt/yum, Homebrew, MSI, SBOM (P3, P2) | Yes | Missing | Gap analysis P2, P3. |
| 65 | Keyboard and accessibility basics | n/a | Partly works (Xvfb probe, Linux only) | Dialog roles and names, no positive tab index, the connection programs dialog (focus, order, Escape). Real Tab walks, screen readers, IME and high contrast are manual (gap analysis V3, V4); the untitled dialogs `extraDataActions`, `generalPurposeDialog`, `searchConnections` have no name. |

### 1.2 Channel status summary (from `ipc.StatusRows`)

| State | Count | Examples |
|-------|-------|----------|
| implemented | 55 | `connections:*`, `pty:create`, `pty:command`, `pty:test-connection`, `webview:open`, `logging:*`, `options:actions:*` |
| reply (answers and pushes) | 48 | `pty:data:*`, `dialog:*`, context-menu events |
| internal (shim only) | 42 | `workspaces:*`, `snippets:*`, `snapshots:*`, `docker:*`, `keytar:*`, `files:stage` |
| deferred | 23 | 15 `cli:*`, `script:run` and `script:result:*` (the Electron path only),  `ssh-tunnel:create`, `public-key:*`, `reload-webview`, `view-content-id`, `process:terminate:*` |
| orphan | 12 | `pty:data`, `pty:check-connection`, bash-session channels, `cql:file:execute*` |

## 2. Manual test plan (macOS, Windows, Linux)

### 2.1 Set-up and record-keeping

Build under test: the unsigned release build from CI (`make release`), plus one `make run-clean` dev run on Linux for log access. Installers do not exist, so the test starts from the bare binary: on macOS expect Gatekeeper quarantine (`xattr -d com.apple.quarantine`), on Windows expect SmartScreen, and note both as findings for #1109, not as test failures.

Test bed: a real Cassandra 4.x or 5.x with password auth (and a second one with TLS and client certificate if available), reachable only through an SSH bastion (password login and key login, key with and without passphrase), a second direct node for the non-SSH cases, Docker Desktop or Docker Engine on each OS, a copy of an Electron-era data directory (workspaces with saved connections and an exported workspace folder), and a GitHub-Releases-like newer tag for the update check (any newer public release works).

Platforms: macOS arm64; Windows 11 with and without the WebView2 runtime preinstalled; Linux Debian 12, Ubuntu 22.04 and 24.04 (webkit2gtk-4.1 packages), RHEL or CentOS 9 (record whether `webkit2gtk4.1` is installable at all: unresolved in #1105).

Record for every step: pass or fail, OS and version, webview version, screenshot of any failure, the app log (Linux dev run or the logs folder), and for failures whether the same step passes in the Electron build. Record installer size and memory at idle and after 30 minutes of use (steps 57 to 60) on both builds for #1110.

### 2.2 Steps

Priority P0 is release-blocking, P1 is should-fix, P2 is nice to have. Run P0 on every platform first.

| # | Pri | Step | Expected | Record |
|---|-----|------|----------|--------|
| 1 | P0 | Start the app from a clean data folder | Intro window shows, then main window; licence notice appears | Time to main window, screenshot |
| 2 | P0 | Accept the notice, quit, start again | Notice does not return | Whether the config file was written |
| 3 | P0 | Start a second instance | First window is focused; second exits | Behaviour per OS |
| 4 | P0 | Start with the Electron-era data folder | Workspaces and connections appear; saved passwords usable without re-entry | Any "cannot decrypt", missing connection |
| 5 | P0 | Create a workspace, then edit colour and name, then delete it | Each change is visible after restart | Folder contents on disk |
| 6 | P0 | Create a workspace in a custom folder | Folder is created; workspace opens | Path handling (spaces, non-ASCII, UNC on Windows) |
| 7 | P0 | Add a Cassandra connection (host, port, datacenter) | Saved; card appears | |
| 8 | P0 | Test connection with wrong host | Clear failure message, no hang | Time to fail |
| 9 | P0 | Test connection with wrong password | Authentication error shown, password not echoed in log | Log grep for the password |
| 10 | P0 | Test connection, correct credentials, direct | Success, version and datacenter shown | |
| 11 | P0 | Connect and run `SELECT * FROM system.local;` | Rows shown, no error | Time, row count |
| 12 | P0 | Run `DESCRIBE KEYSPACES` style statements and a `CREATE KEYSPACE` and `CREATE TABLE` | Executed; tree refreshes | Whether the tree shows the new objects |
| 13 | P0 | Run a multi-statement editor input (three statements separated by semicolons) | Each statement runs or a clear message says only one is allowed | Exact behaviour; compare to Electron |
| 14 | P0 | Run a large select (50k rows) and page through | Paging works, memory stays bounded | App memory, time |
| 15 | P0 | Cancel a long running statement | Stops promptly; session still usable | |
| 16 | P0 | SSH: password login through the bastion | Test connection and connect succeed | Whether the tunnel closes on disconnect (check bastion `ss`) |
| 17 | P0 | SSH: private key without passphrase | Succeeds | Key type used |
| 18 | P0 | SSH: private key with passphrase, right then wrong | Right succeeds; wrong gives a clear message | |
| 19 | P0 | SSH: first connect to a new bastion, then change the bastion host key and retry | First connect trusts and stores; second is refused with a message that tells the user what to do | Message wording, `ssh_known_hosts` content |
| 20 | P0 | Close the app during an open tunnel | No orphan processes or listening ports remain | Process list and open ports |
| 21 | P0 | TLS with CA certificate, validate on; then client certificate and key | Connects; wrong CA is refused | |
| 22 | P0 | Vault authentication connection | Connects with the credentials Vault hands out (database engine and KV); a wrong token, path or CA shows a fixed text | Error text shown to the user |
| 23 | P0 | Astra DB connection saved by the Electron release | Listed; connect and test refuse it with the Astra message | Error text |
| 24 | P0 | Save a connection with a password, restart the app, connect without retyping | Works | Where the secret lives (keychain entry present) |
| 25 | P0 | Linux without a running Secret Service (headless or minimal desktop) | A toast says the keychain is unavailable and the password is not saved; no plaintext copy anywhere | Behaviour; grep the data folder for the password |
| 26 | P1 | Metadata tree on a cluster that has views, indexes, UDTs, functions and aggregates | Record that these nodes are empty in the Go build | Screenshot, compare to Electron |
| 27 | P1 | Right-click context menus on keyspace, table, column, UDT, row | Menu appears natively; each action fills the editor | Menu look, any action that does nothing |
| 28 | P1 | Copy To a CSV from a table's menu, Copy From the same file, run a `.cql` file of three statements with the Execute file button, then `TRACING ON` and a `SELECT` | Progress lines and "N rows exported" / "imported"; "3/3 statement(s) executed"; for the last the indicator shows ON and the trace button of the block is enabled | Text, counts, indicator, button |
| 29 | P1 | After `TRACING ON` and a `SELECT`, click the trace button of the block | The query tracing tab opens with the events, timeline and sources of the statement (live cluster: check the events match `system_traces`) | Events, tab |
| 30 | P1 | Export a result as CSV, JSON and PDF through the save dialog | Files saved, open correctly; cancel leaves nothing | Encoding, large result (10k rows) PDF time |
| 31 | P1 | Table with BLOB column: view, convert to hex, write to file, open preview | Works; preview opens in the system application | |
| 32 | P1 | Snippets: create, edit, delete in global, workspace and connection scope | Persist after restart | |
| 33 | P1 | Schema snapshot: take, list, load, delete | Works | |
| 34 | P1 | Import an exported workspace folder | Inspect step lists contents; import succeeds; cancel leaves nothing | |
| 35 | P1 | Local cluster: create a sandbox project, start, wait ready, connect, stop, delete | All stages work; ports shown | Docker Desktop versus Engine versus Podman |
| 36 | P1 | Local cluster with Docker not running | Clear message | |
| 37 | P1 | AxonOps tab for a connection with AxonOps integration (real SaaS URL) | Dashboard loads inside the app, or the "open in window" button works | Whether the framed page is blocked (blank frame); login persists after restart |
| 38 | P1 | AxonOps tab for a local cluster on localhost | Loads | |
| 39 | P1 | AI assistant tab (real site) | Loads in the frame or window; credentials persist | Same frame-blocking check |
| 40 | P1 | Open an external link from the app (docs, About) | System browser opens; the app window does not navigate | |
| 41 | P1 | Settings, updates: press "check for updates" (online, and again offline) | Online: new version and release link when a newer release exists, "latest version" otherwise; offline: a failure toast; the link opens in the system browser | Result per OS |
| 42 | P1 | Settings, languages: switch through every language | Texts change, no missing keys, fonts render | Screenshots of CJK and any right-to-left language |
| 43 | P1 | Settings, appearance: light, dark, auto; then change the OS theme while running | Light and dark switch; auto follows the OS while running (not on a Linux desktop without the portal) | Whether it follows live, per OS |
| 44 | P1 | Settings, shortcuts: try each listed shortcut | Same keys as the settings list say | Cmd versus Ctrl, keys eaten by the OS |
| 45 | P1 | Copy and paste in editor, connect dialog fields and results (keyboard and context menu) | Works on every OS | macOS especially (no application menu) |
| 46 | P1 | Settings, content protection on; screen-share or screenshot the window | Hidden on macOS and Windows; documented no-op on Linux | Result per OS |
| 47 | P1 | Quit with a running query and open connections (Cmd+Q, Alt+F4, window close, tray n/a) | Clean exit within a few seconds; no zombie processes | Process list |
| 48 | P1 | Restart from the settings action | New instance starts after the old ends | |
| 49 | P1 | Fullscreen toggle, window resize and maximise, multi-monitor, HiDPI scaling | Layout holds | Screenshots |
| 50 | P1 | Logging on: connect and run queries, open log viewer | Logs written, no secrets, rotation sane | Grep for passwords and tokens |
| 51 | P2 | Dock badge on macOS | Count shows and clears | |
| 52 | P2 | CLI mode: run `--version`, `--help` and a command from `docs/cli.md`, from a terminal on each OS | Version and help print and the program ends; the command prints the refusal and ends with status 2; no window opens (Windows: expect no console text) | Exit status, output |
| 53 | P2 | Drag a file onto the window | Record behaviour | |
| 54 | P2 | Open About and the credits list | Record (expected empty or unavailable in a release without sqlite) | |
| 55 | P2 | Offline start (no network) | App starts and works for local clusters | |
| 56 | P2 | Path edge cases: data folder with spaces, non-ASCII, long Windows path, OneDrive-synced home | Works | |
| 57 | P1 | Measure installer or binary size for both builds | Wails build against Electron | Bytes, compressed and uncompressed |
| 58 | P1 | Measure resident memory at idle after start, with 1 connection open, and with a 50k-row result | Wails against Electron | RSS of all app processes, including the webview helper processes |
| 59 | P1 | Soak: leave a connection open with auto-refresh for 30 minutes | No growth beyond what Electron shows | RSS over time |
| 60 | P1 | Windows only: start on a machine without the WebView2 runtime | Clear message or bootstrap | Behaviour |

## 3. Risks not covered by any automated test

Ordered by likely impact. "Covered" below means that a test runs it in CI or in the probe; things in the BDD suite that use fakes are named where the fake is what leaves the risk open.

| # | Risk | Why it is open | Suggested cover |
|---|------|----------------|-----------------|
| R1 | The real CQL driver is never run against Cassandra. The driver is behind the build tag `cqlai_public`; CI's `go test` and probe runs do not set it, and `real_test.go` (tag-gated) only checks refused connections and bad TLS material. Connect, paging, metadata, type decoding (UDT, tuple, vector, blob, timestamps, decimals, duration), cancellation and TLS against a server are all behind a fake. | Largest gap: the product's core function is only tested with a fake. | A CI job with Cassandra 4.1 and 5.0 service containers and an integration test file now exist (`integration_test.go`, job `cassandra`); neither has been run. TLS and password failures are not covered. |
| R2 | No test drives the renderer past first paint. Workspace, connection and query screens are the Electron originals bundled unchanged; `fs_sync` use remains at about 100 call sites (`nodescan/baseline.json`), each of which throws in the Go bundle if it is not behind the `__goIPC` branch. The baseline pins counts, not that every use is gated. | A missed call site fails only when a user clicks it, with an "unavailable in the webview" error. | Probe or Playwright-style scenario that creates a workspace, adds and tests a connection, runs a query against a fake driver, opens snippets, snapshots, settings and the local-cluster dialog, with the probe's "no unavailable API recorded" assertion. |
| R3 | Only Linux (WebKitGTK) has ever run the app. WebKit on macOS and WebView2 on Windows differ in CSP, `blob:` and `data:` handling, iframe sandbox, file downloads, clipboard, drag and drop, and key handling. CI compiles Windows and macOS but runs no tests there (macOS and Windows jobs are compile and vet only). | Every UI row in section 1 is unverified off Linux. | Run probe on macOS and Windows runners; add at least the first-paint scenario to CI. |
| R4 | The smoke probe is not run in CI (`go-ci.yml` has no Xvfb or probe job). Its passing is local evidence only. | A renderer change can break first paint with a green CI. | Add a probe job. |
| R5 | Embedded AxonOps and AI pages in iframes: tested against a loopback page only. Real sites may refuse framing, use third-party cookies (blocked by WebKit's tracking prevention), or need storage that an Electron webview partition provided. | Both tabs could be blank in production. | Manual steps 37 to 39 now; contract test against the real response headers of both sites. |
| R6 | Update check moved to Go (`updater:check`) and tested against a local server; not run against the real GitHub API, and the release notes and asset list are no longer shown. Auto-update of the installed app does not exist. | Users are told of a new version, but cannot update in the app. | Run once against a real newer release; decide on notes and an updater. |
| R7 | Live theme push is wired to Wails' theme event and unit tested with the host fake; no real OS theme switch was run, on any OS. | The push may not arrive on a platform. | Switch the OS theme per OS (step 43). |
| R8 | OS keychains: a running Secret Service, macOS Keychain and Windows Credential Manager are not exercised; the probe uses an in-memory store. The "no Secret Service" path has a unit test (missing session bus) and shows a toast. | Saved passwords may be lost where a keyring misbehaves in ways a missing bus does not show (locked collection, dismissed prompt). | Integration run per OS. |
| R9 | Compatibility with data written by the Electron app (encrypted connection files, variables manifest in the old keychain slots, `keytar` service names, workspace folder layout). BDD uses fixtures made for the tests. | Upgrade path from the installed base. | Fixture generated by the Electron build, checked in and loaded by a BDD scenario. |
| R10 | SSH tunnel against a real server: only an in-process test server is used. Host-key trust-on-first-use is a behaviour change with no Electron equivalent; the UI message for a refused changed key is not covered. Keepalive, bastion idle timeouts, ProxyJump and `AllowTcpForwarding` restrictions are untested. | Real bastions behave differently. | Containerised OpenSSH in CI; renderer message test. |
| R11 | Docker local clusters use a scripted runner. Real `docker compose`, Podman, Docker Desktop on macOS and Windows, port conflicts, and image pulls on slow links are not run. | Feature depends on many host variations. | Optional CI job with Docker on Linux. |
| R12 | Behaviours known to differ and not covered by a user-facing check: empty metadata kinds (views, indexes, UDTs, functions, aggregates, roles, nodes), tracing, Vault, CLI mode. They are documented in the channel notes, but nothing tells the user in the UI beyond a generic "not supported" error; there is no test that the UI message is shown. | Silent empty tree looks like a bug, not a limitation. | Per-feature UI message tests; release notes. |
| R13 | Window lifecycle on each OS: closing hold and the 250 ms terminate timer, macOS Cmd+Q and red button, Windows close and tray absence, Linux window managers without a close button. Leftover processes (tunnels, compose, cqlai goroutines) after exit are checked only through unit tests of the terminator. | Zombie processes and data loss on quit. | Process-level test that starts the binary, opens fakes, quits, then checks the process table. |
| R14 | Packaging: no installer exists, so nothing tests the installed layout (data folder next to the binary for `credits.db`, config seed `config/app-config.cfg`, icons, `.desktop` file, WebView2 bootstrapper, macOS `.app` paths, signing, notarisation). `modernc.org/sqlite` is missing from `go.mod`, so a release has no credits. RHEL and CentOS 9 `webkit2gtk4.1` availability is unresolved. | Release cannot be shipped. | Finish #1109; add an install-and-start smoke test per package. |
| R15 | Reproducible build claims are verified only on one machine (`repro-check`); the release workflow, checksum signing and provenance do not exist. | Supply-chain claims are unproven. | Reproduce on two CI runners; add attestations when the release workflow is written. |
| R16 | Performance and memory: no benchmark or soak run compares Electron and Go builds; large results (100k rows), long sessions and many tabs are untested; the binary is about 79 MB uncompressed, which misses the 20-40 MB goal. | Acceptance criterion of #1110 (size and memory) is unmeasured. | Steps 57 to 59, recorded on the epic. |
| R17 | Accessibility, IME and non-Latin input, high contrast, screen readers: dialog names, tab index and one dialog's keyboard use are probed (row 65); the rest is untested in both builds' comparison. | Possible regressions from the system webview. | Manual checks on each OS. |
| R18 | Web inspector and `AXONOPS_WORKBENCH_ROOT` are refused in production builds (tested at compile and unit level); the packaged binary has not been checked for developer-tool shortcuts (F12, Ctrl+Shift+I) on macOS and Windows. | Hardening claim not verified per OS. | Manual: try the shortcuts in a production build. |

## 4. Items that could not be verified here

- Everything on macOS and Windows.
- Whether `ai.axonops.cloud` and the AxonOps SaaS dashboards can be framed.
- The update check against the real GitHub API, and the Updates screen with the Go channel: the Go side ran against local servers only, the app was not driven to the screen.
- Whether the renderer gates every remaining `FS.*Sync` use behind the Go branch (counts only).
- The Electron application's exact behaviour for multi-statement input, used as the comparison for step 13.
- Workspace export (only import channels were found in the status table).
