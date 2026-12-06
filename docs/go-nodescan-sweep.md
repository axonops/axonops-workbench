# Go build: sweep of the renderer's remaining Node uses

Branch `feat/port-to-wails`, slice for gap V2 (issue #1140). Repo root `/workspace`; paths are relative to it. Line numbers are those of the commit that adds this file.

## 1. What was done

- **Static sweep.** Every `FS.*` call (the `fs-extra` object, sync and async), `require(`, `OS.tmpdir/homedir/userInfo`, `Terminal.*` (node-cmd, i.e. `child_process`), `Sudo.*`, `Keytar.*`, `MachineID`, `new SQLite3`, `PortGet`, `new NodeRSA`, `pathIsAccessible` (a wrapper of `FS.accessSync`), `Open(`, `WebUtils` and `dialog:create` in `renderer/` and `custom_modules/renderer/` (not `js/external`, not `custom_modules/main`, not `renderer/bundle`, which is the Go build's adapters) was listed with the enclosing function. A crude "a Go gate is somewhere above in an enclosing function" check gave a first class; every row of the files a user reaches (connections, workspaces, snippets, docker, settings, connection dialogs, work area) was then read, because that check cannot tell an early `return` from a gate on some other branch. Every `dialog:create` listener was read for what it does with the Go build's answer (a grant, not a path), and every `Open(` for what it opens.
- **Runtime check** under Xvfb with the fake CQL driver (`ok.test`): add a workspace and a connection, test, connect, run a statement, click every session action and connection action of the work area and every navigation item, open the snippets pane, and push the table menu's `copy-table` message; the shim's `unavailableApis`, `callErrors`, `listenerErrors` and `pageErrors` were read after each step. No Node-module call was reported by any of those flows (the one `callErrors` entry is the Help item asking `shell:open` to open a link on a machine with no browser).
- **Result:** the renderer was already gated almost everywhere; earlier slices put a Go branch in front of every file access a feature needs. Two sites reached in the Go build were broken, and are fixed here (section 3). Nothing else was found that fails silently.

## 2. Classes

| Class | Meaning | Rows |
|-------|---------|------|
| a | dead in Go (behind `viaIPC()`/`viaGo()`/`__goIPC`, or only called from code that is), or works through an adapter or the bundle | 259 |
| b | reachable in the Go build and broken | 2 (both handled here: 1 fixed, 1 turned into a message) |
| c | Electron-only by design (the background window, the `<webview>` preload, CLI mode) | 51 |
| total | | 312 |

By API family:

| API | a | b | c |
|-----|---|---|---|
| `FS.*` | 100 | 0 | 19 |
| `IPCRenderer.send` | 9 | 1 | 0 |
| `Keytar.deletePassword` | 3 | 0 | 0 |
| `Keytar.findCredentials` | 2 | 0 | 0 |
| `Keytar.findPassword` | 9 | 0 | 2 |
| `Keytar.setPassword` | 8 | 0 | 0 |
| `MachineID` | 1 | 0 | 0 |
| `OS.tmpdir` | 6 | 0 | 4 |
| `OS.userInfo` | 1 | 0 | 0 |
| `Open` | 19 | 0 | 0 |
| `PortGet` | 1 | 0 | 1 |
| `Sudo.exec` | 1 | 0 | 0 |
| `Terminal.run` | 5 | 0 | 0 |
| `Terminal.runSync` | 1 | 0 | 0 |
| `Terminal.spawn` | 2 | 0 | 0 |
| `WebUtils.getPathForFile` | 1 | 0 | 0 |
| `new NodeRSA` | 2 | 0 | 2 |
| `new SQLite3` | 1 | 0 | 0 |
| `pathIsAccessible` | 11 | 1 | 6 |
| `require` | 76 | 0 | 17 |

Severity is for an existing Electron user and is only given to class b rows; "-" means nothing is lost.

## 3. Class b: what was broken and what was done

| Where | Feature | Was | Now | Severity |
|-------|---------|-----|-----|----------|
| `renderer/js/events/common/navigation.js:1078` | Snippets pane, objects tree | `pathIsAccessible` on the metadata blob under `internal_data` is always false in the Go build (no `FS`), so the keyspaces and tables of a connection never loaded into the tree; the pane showed workspaces and no objects. | The Go build skips the check; `loadConnectionMetadata` already takes an empty answer from `background:text:decrypt` as no metadata. Proved under Xvfb: the tree has the connection's `system` keyspace after the fix and none before. | major |
| `renderer/js/events/connections/ipc-metadata-dialog.js:612` | Table menu, Copy To/From | The file picker answers a grant, which the page turned into the text `[object Object]` as the file name of a `COPY ... TO/FROM` statement the Go build cannot run (gap F4, now F12). | At the time of the sweep the menu entry showed a toast ("the COPY command is not available in this build") and opened no dialog; the form now works through grants, see F12 (`ipc-cql-operations.js`, the `copy-table` push). | major (missing feature, see F12) |

No Go channel was added or changed, so there are no new Go tests; the two renderer changes are covered by the run above. Sites that were already handled in earlier slices and re-checked here: every folder button (`shell:open-folder`), Execute File(s) (a toast then, grants and a Go file run now), save-as and CQL description (grants), BLOB upload/preview, workspace import and drop, SSH client check, variables, temp files, machine ID, credits, snapshots, snippets, local clusters.

## 4. What remains

- `COPY TO/FROM` (F12) and file execution (`SOURCE`, F4) now have Go implementations (the toast and the refusal described above are gone). CLI (F7) and connection scripts (F6) are still features the Go build does not have; each says so instead of failing silently.
- The class a rows stay in the renderer until Electron is removed (#1108). They cost nothing in the Go build, but they are the reason the nodescan baseline cannot reach zero yet.
- `navigator.clipboard` (copy buttons) is not a Node API and is not in the table; its behaviour on WebKit and WebView2 is gap V3.

## 5. nodescan baseline

`go/internal/nodescan/baseline.json` counts `require(`, `FS.*Sync(`, `__goIPC` and `<webview>`. No counted `require(` or `FS.*Sync(` could be removed in this slice: the sites in class a are the Electron branches the renderer still has to carry, and class c are Electron files. Two `go_ipc` counts went up, by hand, each for a new Go branch described in section 3:

| File | go_ipc | Why |
|------|--------|-----|
| `renderer/js/events/common/navigation.js` | 1 to 2 | the snippets tree skips the metadata blob check |
| `renderer/js/events/connections/ipc-cql-operations.js` | 2 to 3 | the `copy-table` push shows a toast |

## 6. The table

One row per use. Class and status are as in section 2; "after this slice" is what the Go build does now.

| file:line | API | feature | class | status after this slice | severity |
|-----------|-----|---------|-------|--------------------------|----------|
| `custom_modules/renderer/cli.js:19` | `pathIsAccessible() (FS.accessSync)` | CLI mode | c | CLI mode: the 15 cli:* channels are deferred (gap F7), nothing sends them in the Go build | - |
| `custom_modules/renderer/cli.js:26` | `FS.lstatSync` | CLI mode | c | CLI mode: the 15 cli:* channels are deferred (gap F7), nothing sends them in the Go build | - |
| `custom_modules/renderer/cli.js:35` | `FS.readFileSync` | CLI mode | c | CLI mode: the 15 cli:* channels are deferred (gap F7), nothing sends them in the Go build | - |
| `custom_modules/renderer/cli.js:65` | `FS.readdirSync` | CLI mode | c | CLI mode: the 15 cli:* channels are deferred (gap F7), nothing sends them in the Go build | - |
| `custom_modules/renderer/cli.js:78` | `pathIsAccessible() (FS.accessSync)` | CLI mode | c | CLI mode: the 15 cli:* channels are deferred (gap F7), nothing sends them in the Go build | - |
| `custom_modules/renderer/cli.js:82` | `FS.lstatSync` | CLI mode | c | CLI mode: the 15 cli:* channels are deferred (gap F7), nothing sends them in the Go build | - |
| `custom_modules/renderer/cli.js:89` | `FS.readdirSync` | CLI mode | c | CLI mode: the 15 cli:* channels are deferred (gap F7), nothing sends them in the Go build | - |
| `custom_modules/renderer/cli.js:116` | `FS.readFileSync` | CLI mode | c | CLI mode: the 15 cli:* channels are deferred (gap F7), nothing sends them in the Go build | - |
| `custom_modules/renderer/cli.js:221` | `pathIsAccessible() (FS.accessSync)` | CLI mode | c | CLI mode: the 15 cli:* channels are deferred (gap F7), nothing sends them in the Go build | - |
| `custom_modules/renderer/cli.js:248` | `pathIsAccessible() (FS.accessSync)` | CLI mode | c | CLI mode: the 15 cli:* channels are deferred (gap F7), nothing sends them in the Go build | - |
| `custom_modules/renderer/cli.js:259` | `FS.readFileSync` | CLI mode | c | CLI mode: the 15 cli:* channels are deferred (gap F7), nothing sends them in the Go build | - |
| `custom_modules/renderer/cli.js:287` | `pathIsAccessible() (FS.accessSync)` | CLI mode | c | CLI mode: the 15 cli:* channels are deferred (gap F7), nothing sends them in the Go build | - |
| `custom_modules/renderer/cli.js:452` | `pathIsAccessible() (FS.accessSync)` | CLI mode | c | CLI mode: the 15 cli:* channels are deferred (gap F7), nothing sends them in the Go build | - |
| `custom_modules/renderer/cli.js:463` | `FS.readFileSync` | CLI mode | c | CLI mode: the 15 cli:* channels are deferred (gap F7), nothing sends them in the Go build | - |
| `custom_modules/renderer/cli.js:745` | `Keytar.findPassword` | CLI mode | c | CLI mode: the 15 cli:* channels are deferred (gap F7), nothing sends them in the Go build | - |
| `custom_modules/renderer/cli.js:748` | `OS.tmpdir` | CLI mode | c | CLI mode: the 15 cli:* channels are deferred (gap F7), nothing sends them in the Go build | - |
| `custom_modules/renderer/cli.js:751` | `FS.writeFileSync` | CLI mode | c | CLI mode: the 15 cli:* channels are deferred (gap F7), nothing sends them in the Go build | - |
| `custom_modules/renderer/cli.js:788` | `FS.unlinkSync` | CLI mode | c | CLI mode: the 15 cli:* channels are deferred (gap F7), nothing sends them in the Go build | - |
| `custom_modules/renderer/cli.js:845` | `OS.tmpdir` | test connection | c | CLI mode: the 15 cli:* channels are deferred (gap F7), nothing sends them in the Go build | - |
| `custom_modules/renderer/cli.js:847` | `FS.writeFileSync` | test connection | c | CLI mode: the 15 cli:* channels are deferred (gap F7), nothing sends them in the Go build | - |
| `custom_modules/renderer/cli.js:1020` | `Keytar.findPassword` | CLI mode | c | CLI mode: the 15 cli:* channels are deferred (gap F7), nothing sends them in the Go build | - |
| `custom_modules/renderer/cli.js:1023` | `OS.tmpdir` | CLI mode | c | CLI mode: the 15 cli:* channels are deferred (gap F7), nothing sends them in the Go build | - |
| `custom_modules/renderer/cli.js:1026` | `FS.writeFileSync` | CLI mode | c | CLI mode: the 15 cli:* channels are deferred (gap F7), nothing sends them in the Go build | - |
| `custom_modules/renderer/config.js:22` | `require('../main/config')` | config module | a | works: bundled or an adapter | - |
| `custom_modules/renderer/connections.js:25` | `require('extract-string')` | connections: list, add, edit, delete, snapshots, SSH info, variables | a | works: bundled or an adapter | - |
| `custom_modules/renderer/connections.js:27` | `require('keytar')` | connections: list, add, edit, delete, snapshots, SSH info, variables | a | works: keytar adapter over the keytar:* channels | - |
| `custom_modules/renderer/connections.js:114` | `FS.readFileSync` | list connections | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/connections.js:130` | `Keytar.findCredentials` | list connections | a | works: keytar adapter over the keytar:* channels | - |
| `custom_modules/renderer/connections.js:283` | `Keytar.setPassword` | connections: list, add, edit, delete, snapshots, SSH info, variables | a | works: keytar adapter over the keytar:* channels | - |
| `custom_modules/renderer/connections.js:582` | `FS.mkdirSync` | add connection | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/connections.js:583` | `FS.mkdirSync` | add connection | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/connections.js:584` | `FS.mkdirSync` | add connection | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/connections.js:585` | `FS.mkdirSync` | add connection | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/connections.js:589` | `FS.writeFileSync` | add connection | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/connections.js:618` | `FS.writeFileSync` | add connection | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/connections.js:634` | `Keytar.setPassword` | add connection | a | works: keytar adapter over the keytar:* channels | - |
| `custom_modules/renderer/connections.js:652` | `FS.writeFileSync` | add connection | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/connections.js:655` | `FS.writeFileSync` | add connection | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/connections.js:740` | `FS.renameSync` | edit connection | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/connections.js:751` | `FS.writeFileSync` | edit connection | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/connections.js:780` | `FS.writeFileSync` | edit connection | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/connections.js:788` | `Keytar.setPassword` | edit connection | a | works: keytar adapter over the keytar:* channels | - |
| `custom_modules/renderer/connections.js:806` | `Keytar.deletePassword` | edit connection | a | works: keytar adapter over the keytar:* channels | - |
| `custom_modules/renderer/connections.js:817` | `FS.writeFileSync` | edit connection | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/connections.js:820` | `FS.writeFileSync` | edit connection | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/connections.js:865` | `FS.rmSync` | delete connection | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/connections.js:877` | `FS.readFileSync` | delete connection | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/connections.js:896` | `FS.writeFileSync` | delete connection | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/connections.js:904` | `Keytar.deletePassword` | delete connection | a | works: keytar adapter over the keytar:* channels | - |
| `custom_modules/renderer/connections.js:1395` | `FS.writeFileSync` | connections: list, add, edit, delete, snapshots, SSH info, variables | a | dead: reached only from non-Go branches (variables.js and the save/update paths return before) | - |
| `custom_modules/renderer/connections.js:1404` | `FS.readFileSync` | connections: list, add, edit, delete, snapshots, SSH info, variables | a | dead: reached only from non-Go branches (variables.js and the save/update paths return before) | - |
| `custom_modules/renderer/connections.js:1527` | `FS.writeFileSync` | connections: list, add, edit, delete, snapshots, SSH info, variables | a | dead: reached only from non-Go branches (variables.js and the save/update paths return before) | - |
| `custom_modules/renderer/connections.js:1653` | `FS.readFileSync` | SSH tunnel info | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/connections.js:1662` | `Keytar.findCredentials` | SSH tunnel info | a | works: keytar adapter over the keytar:* channels | - |
| `custom_modules/renderer/connections.js:1759` | `FS.readFileSync` | snapshots | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/connections.js:1771` | `FS.writeFile` | snapshots | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/connections.js:1786` | `FS.move` | snapshots | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/connections.js:1788` | `FS.remove` | snapshots | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/connections.js:1842` | `FS.readdir` | snapshots | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/connections.js:1853` | `FS.statSync` | connections: list, add, edit, delete, snapshots, SSH info, variables | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/connections.js:2187` | `pathIsAccessible() (FS.accessSync)` | connections: list, add, edit, delete, snapshots, SSH info, variables | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/consts.js:22` | `require('../main/consts')` | constants | a | works: bundled or an adapter | - |
| `custom_modules/renderer/docker-migration.js:17` | `require('fs-extra')` | local cluster compose file migration | a | dead: only called after the Go branch of docker.js returns; Go has docker/migrate.go | - |
| `custom_modules/renderer/docker-migration.js:18` | `require('path')` | local cluster compose file migration | a | dead: only called after the Go branch of docker.js returns; Go has docker/migrate.go | - |
| `custom_modules/renderer/docker-migration.js:32` | `FS.existsSync` | local cluster compose file migration | a | dead: only called after the Go branch of docker.js returns; Go has docker/migrate.go | - |
| `custom_modules/renderer/docker-migration.js:41` | `FS.readFileSync` | local cluster compose file migration | a | dead: only called after the Go branch of docker.js returns; Go has docker/migrate.go | - |
| `custom_modules/renderer/docker-migration.js:94` | `FS.copyFileSync` | local cluster compose file migration | a | dead: only called after the Go branch of docker.js returns; Go has docker/migrate.go | - |
| `custom_modules/renderer/docker-migration.js:200` | `FS.unlinkSync` | local cluster compose file migration | a | dead: only called after the Go branch of docker.js returns; Go has docker/migrate.go | - |
| `custom_modules/renderer/docker-migration.js:216` | `FS.writeFileSync` | local cluster compose file migration | a | dead: only called after the Go branch of docker.js returns; Go has docker/migrate.go | - |
| `custom_modules/renderer/docker.js:22` | `require('js-yaml')` | local clusters (docker/podman compose) | a | works: bundled or an adapter | - |
| `custom_modules/renderer/docker.js:29` | `require('./docker-migration')` | local clusters (docker/podman compose) | a | works: bundled or an adapter | - |
| `custom_modules/renderer/docker.js:266` | `FS.ensureDirSync` | local cluster create | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/docker.js:275` | `FS.writeFileSync` | local cluster create | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/docker.js:383` | `Terminal.spawn` | local cluster start | a | dead: Terminal.spawn is called only from the viaIPC-gated start/stop | - |
| `custom_modules/renderer/docker.js:474` | `Terminal.spawn` | local cluster stop | a | dead: Terminal.spawn is called only from the viaIPC-gated start/stop | - |
| `custom_modules/renderer/docker.js:552` | `Terminal.run` | local cluster tool check | a | dead: every caller has a Go branch above it | - |
| `custom_modules/renderer/docker.js:569` | `Terminal.run` | local clusters (docker/podman compose) | a | dead: every caller has a Go branch above it | - |
| `custom_modules/renderer/docker.js:769` | `Terminal.run` | local cluster status | a | dead: every caller has a Go branch above it | - |
| `custom_modules/renderer/docker.js:822` | `FS.readFileSync` | local cluster ports | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/docker.js:902` | `FS.readFileSync` | local clusters list | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/docker.js:946` | `FS.readFileSync` | local cluster save | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/docker.js:959` | `FS.writeFileSync` | local cluster save | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/docker.js:1011` | `FS.rmSync` | local cluster delete | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/docker.js:1023` | `FS.readFileSync` | local cluster delete | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/docker.js:1037` | `FS.writeFileSync` | local cluster delete | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/docker.js:1070` | `OS.tmpdir` | local clusters (docker/podman compose) | a | dead: Terminal.spawn is called only from the viaIPC-gated start/stop | - |
| `custom_modules/renderer/docker.js:1094` | `FS.stat` | local cluster command output | a | dead: Terminal.spawn is called only from the viaIPC-gated start/stop | - |
| `custom_modules/renderer/docker.js:1112` | `FS.readFile` | local clusters (docker/podman compose) | a | dead: Terminal.spawn is called only from the viaIPC-gated start/stop | - |
| `custom_modules/renderer/docker.js:1162` | `FS.access` | local clusters (docker/podman compose) | a | dead: Terminal.spawn is called only from the viaIPC-gated start/stop | - |
| `custom_modules/renderer/docker.js:1183` | `Terminal.run` | local clusters (docker/podman compose) | a | dead (see the notes of this row) | - |
| `custom_modules/renderer/docker.js:1193` | `FS.readFile` | local clusters (docker/podman compose) | a | dead: Terminal.spawn is called only from the viaIPC-gated start/stop | - |
| `custom_modules/renderer/docker.js:1215` | `FS.unlink` | local clusters (docker/podman compose) | a | dead: Terminal.spawn is called only from the viaIPC-gated start/stop | - |
| `custom_modules/renderer/localization.js:31` | `require('jsonfile')` | language files | a | works: bundled or an adapter | - |
| `custom_modules/renderer/localization.js:65` | `FS.readdirSync` | language files | a | works: window.__goAssets.list answers before it | - |
| `custom_modules/renderer/logging.js:22` | `require('../main/logging')` | logging module | a | works: bundled or an adapter | - |
| `custom_modules/renderer/snippets.js:153` | `FS.readFile` | list snippets | a | dead: getOrphanedSnippets is reached only after the Go branch of getSnippets | - |
| `custom_modules/renderer/snippets.js:175` | `FS.ensureDir` | snippets: list, create, edit, delete | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/snippets.js:179` | `FS.readdir` | snippets: list, create, edit, delete | a | dead: getSnippets returns through the Go store first | - |
| `custom_modules/renderer/snippets.js:307` | `FS.readdir` | list snippets | a | dead: getSnippets returns through the Go store first | - |
| `custom_modules/renderer/snippets.js:328` | `FS.existsSync` | orphaned snippets | a | dead: getSnippets returns through the Go store first | - |
| `custom_modules/renderer/snippets.js:331` | `FS.readdirSync` | orphaned snippets | a | dead: getSnippets returns through the Go store first | - |
| `custom_modules/renderer/snippets.js:341` | `FS.readdirSync` | orphaned snippets | a | dead: getSnippets returns through the Go store first | - |
| `custom_modules/renderer/snippets.js:352` | `FS.existsSync` | snippets: list, create, edit, delete | a | dead: getSnippets returns through the Go store first | - |
| `custom_modules/renderer/snippets.js:355` | `FS.readdirSync` | snippets: list, create, edit, delete | a | dead: getSnippets returns through the Go store first | - |
| `custom_modules/renderer/snippets.js:384` | `FS.readFile` | snippets: list, create, edit, delete | a | dead: getOrphanedSnippets is reached only after the Go branch of getSnippets | - |
| `custom_modules/renderer/snippets.js:447` | `FS.remove` | delete snippet | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/snippets.js:493` | `pathIsAccessible() (FS.accessSync)` | create snippet | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/snippets.js:499` | `FS.writeFileSync` | create snippet | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/snippets.js:539` | `pathIsAccessible() (FS.accessSync)` | edit snippet | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/snippets.js:543` | `FS.writeFileSync` | edit snippet | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/update.js:28` | `require(computed)` | update check | a | works: resolved at build time (bundleRequire) | - |
| `custom_modules/renderer/workspaces.js:66` | `FS.readFileSync` | list workspaces | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/workspaces.js:121` | `FS.readFileSync` | list workspaces | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/workspaces.js:131` | `FS.readFileSync` | workspaces: list, add, edit, delete, import | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/workspaces.js:223` | `FS.readFileSync` | add workspace | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/workspaces.js:279` | `FS.copySync` | add workspace | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/workspaces.js:284` | `FS.readFileSync` | add workspace | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/workspaces.js:303` | `FS.removeSync` | workspaces: list, add, edit, delete, import | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/workspaces.js:307` | `FS.writeFileSync` | add workspace | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/workspaces.js:310` | `FS.writeFileSync` | add workspace | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/workspaces.js:321` | `FS.mkdirSync` | add workspace | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/workspaces.js:324` | `FS.writeFileSync` | add workspace | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/workspaces.js:327` | `FS.writeFileSync` | add workspace | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/workspaces.js:386` | `FS.readFileSync` | edit workspace | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/workspaces.js:423` | `FS.moveSync` | edit workspace | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/workspaces.js:446` | `FS.writeFileSync` | edit workspace | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/workspaces.js:504` | `FS.rmSync` | delete workspace | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/workspaces.js:532` | `FS.writeFileSync` | delete workspace | a | dead: behind a viaIPC()/__goIPC branch | - |
| `custom_modules/renderer/workspaces.js:574` | `pathIsAccessible() (FS.accessSync)` | workspaces: list, add, edit, delete, import | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/axonops/agent-webview.js:24` | `require('jquery')` | AxonOps <webview> preload | c | preload of the Electron <webview>; the Go build shows AxonOps in a frame or window with no preload | - |
| `renderer/js/axonops/agent-webview.js:25` | `require('electron')` | AxonOps <webview> preload | c | preload of the Electron <webview>; the Go build shows AxonOps in a frame or window with no preload | - |
| `renderer/js/background_processes.js:17` | `require('fs-extra')` | Electron background window | c | not loaded: the Electron background window does not exist in the Go build (its channels are served by Go, see status.go) | - |
| `renderer/js/background_processes.js:18` | `require('path')` | Electron background window | c | not loaded: the Electron background window does not exist in the Go build (its channels are served by Go, see status.go) | - |
| `renderer/js/background_processes.js:19` | `require('os')` | Electron background window | c | not loaded: the Electron background window does not exist in the Go build (its channels are served by Go, see status.go) | - |
| `renderer/js/background_processes.js:20` | `require('jquery')` | Electron background window | c | not loaded: the Electron background window does not exist in the Go build (its channels are served by Go, see status.go) | - |
| `renderer/js/background_processes.js:22` | `require('electron')` | Electron background window | c | not loaded: the Electron background window does not exist in the Go build (its channels are served by Go, see status.go) | - |
| `renderer/js/background_processes.js:23` | `require('port-get')` | Electron background window | c | not loaded: the Electron background window does not exist in the Go build (its channels are served by Go, see status.go) | - |
| `renderer/js/background_processes.js:24` | `require(computed)` | Electron background window | c | not loaded: the Electron background window does not exist in the Go build (its channels are served by Go, see status.go) | - |
| `renderer/js/background_processes.js:25` | `require('ssh2')` | Electron background window | c | not loaded: the Electron background window does not exist in the Go build (its channels are served by Go, see status.go) | - |
| `renderer/js/background_processes.js:26` | `require('diff')` | Electron background window | c | not loaded: the Electron background window does not exist in the Go build (its channels are served by Go, see status.go) | - |
| `renderer/js/background_processes.js:27` | `require('convert-hex')` | Electron background window | c | not loaded: the Electron background window does not exist in the Go build (its channels are served by Go, see status.go) | - |
| `renderer/js/background_processes.js:28` | `require('sanitize-filename')` | Electron background window | c | not loaded: the Electron background window does not exist in the Go build (its channels are served by Go, see status.go) | - |
| `renderer/js/background_processes.js:29` | `require('node-rsa')` | Electron background window | c | not loaded: the Electron background window does not exist in the Go build (its channels are served by Go, see status.go) | - |
| `renderer/js/background_processes.js:30` | `require('id-16')` | Electron background window | c | not loaded: the Electron background window does not exist in the Go build (its channels are served by Go, see status.go) | - |
| `renderer/js/background_processes.js:31` | `require('zlib')` | Electron background window | c | not loaded: the Electron background window does not exist in the Go build (its channels are served by Go, see status.go) | - |
| `renderer/js/background_processes.js:42` | `require(computed)` | Electron background window | c | not loaded: the Electron background window does not exist in the Go build (its channels are served by Go, see status.go) | - |
| `renderer/js/background_processes.js:83` | `PortGet()` | free port | c | not loaded: the Electron background window does not exist in the Go build (its channels are served by Go, see status.go) | - |
| `renderer/js/background_processes.js:104` | `new NodeRSA()` | RSA encrypt | c | not loaded: the Electron background window does not exist in the Go build (its channels are served by Go, see status.go) | - |
| `renderer/js/background_processes.js:124` | `new NodeRSA()` | RSA decrypt | c | not loaded: the Electron background window does not exist in the Go build (its channels are served by Go, see status.go) | - |
| `renderer/js/background_processes.js:175` | `FS.readFileSync` | Electron background window | c | not loaded: the Electron background window does not exist in the Go build (its channels are served by Go, see status.go) | - |
| `renderer/js/background_processes.js:444` | `FS.readFileSync` | Electron background window | c | not loaded: the Electron background window does not exist in the Go build (its channels are served by Go, see status.go) | - |
| `renderer/js/background_processes.js:465` | `OS.tmpdir` | Electron background window | c | not loaded: the Electron background window does not exist in the Go build (its channels are served by Go, see status.go) | - |
| `renderer/js/background_processes.js:469` | `FS.writeFileSync` | Electron background window | c | not loaded: the Electron background window does not exist in the Go build (its channels are served by Go, see status.go) | - |
| `renderer/js/background_processes.js:579` | `FS.ensureDir` | Electron background window | c | not loaded: the Electron background window does not exist in the Go build (its channels are served by Go, see status.go) | - |
| `renderer/js/background_processes.js:583` | `FS.writeFileSync` | Electron background window | c | not loaded: the Electron background window does not exist in the Go build (its channels are served by Go, see status.go) | - |
| `renderer/js/background_processes.js:599` | `FS.ensureDir` | Electron background window | c | not loaded: the Electron background window does not exist in the Go build (its channels are served by Go, see status.go) | - |
| `renderer/js/background_processes.js:603` | `FS.readFileSync` | Electron background window | c | not loaded: the Electron background window does not exist in the Go build (its channels are served by Go, see status.go) | - |
| `renderer/js/events/common/navigation.js:285` | `Open()` | navigation, snippets tree, help | a | works: shell:open takes http(s) links | - |
| `renderer/js/events/common/navigation.js:459` | `Keytar.findPassword` | navigation, snippets tree, help | a | works: keytar adapter over the keytar:* channels | - |
| `renderer/js/events/common/navigation.js:460` | `Keytar.findPassword` | navigation, snippets tree, help | a | works: keytar adapter over the keytar:* channels | - |
| `renderer/js/events/common/navigation.js:1078` | `pathIsAccessible() (FS.accessSync)` | navigation, snippets tree, help | b (fixed) | fixed: the check was always false, so the snippets tree never loaded saved metadata; the Go build now asks for the blob and takes an empty answer as none | major |
| `renderer/js/events/common/navigation.js:1467` | `Open()` | navigation, snippets tree, help | a | a path is refused by the adapter; the Go branch above it calls shell:open-folder | - |
| `renderer/js/events/common/navigation.js:1766` | `OS.userInfo` | navigation, snippets tree, help | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/events/common/settings.js:21` | `Open()` | app settings | a | works: shell:open takes http(s) links | - |
| `renderer/js/events/common/settings.js:109` | `Keytar.setPassword` | app settings | a | works: keytar adapter over the keytar:* channels | - |
| `renderer/js/events/common/settings.js:115` | `Keytar.setPassword` | app settings | a | works: keytar adapter over the keytar:* channels | - |
| `renderer/js/events/common/settings.js:750` | `IPCRenderer.send('dialog:create')` | app settings | a | works: the handler takes grants (or the site has a Go branch) | - |
| `renderer/js/events/common/settings.js:811` | `pathIsAccessible() (FS.accessSync)` | app settings | a | dead: the tool-paths input is replaced by a folder list in the Go build | - |
| `renderer/js/events/common/settings.js:846` | `Open()` | app settings | a | works: shell:open takes http(s) links | - |
| `renderer/js/events/connections/events-connection-dialogs.js:715` | `Keytar.findPassword` | add/edit connection dialog: test, file pickers, secrets | a | works: keytar adapter over the keytar:* channels | - |
| `renderer/js/events/connections/events-connection-dialogs.js:718` | `OS.tmpdir` | add/edit connection dialog: test, file pickers, secrets | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/events/connections/events-connection-dialogs.js:721` | `FS.writeFileSync` | add/edit connection dialog: test, file pickers, secrets | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/events/connections/events-connection-dialogs.js:787` | `FS.unlinkSync` | add/edit connection dialog: test, file pickers, secrets | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/events/connections/events-connection-dialogs.js:865` | `FS.unlinkSync` | add/edit connection dialog: test, file pickers, secrets | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/events/connections/events-connection-dialogs.js:1042` | `OS.tmpdir` | test connection | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/events/connections/events-connection-dialogs.js:1044` | `FS.writeFileSync` | test connection | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/events/connections/events-connection-dialogs.js:2158` | `IPCRenderer.send('dialog:create')` | add/edit connection dialog: test, file pickers, secrets | a | works: the handler takes grants (or the site has a Go branch) | - |
| `renderer/js/events/connections/events-connection-dialogs.js:2280` | `IPCRenderer.send('dialog:create')` | add/edit connection dialog: test, file pickers, secrets | a | works: the handler takes grants (or the site has a Go branch) | - |
| `renderer/js/events/connections/events-connection-dialogs.js:2339` | `pathIsAccessible() (FS.accessSync)` | add/edit connection dialog: test, file pickers, secrets | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/events/connections/events-get-connections.js:315` | `pathIsAccessible() (FS.accessSync)` | connection card and work area: connect, export, folders, files | a | dead: Go branch on the same line | - |
| `renderer/js/events/connections/events-get-connections.js:4088` | `IPCRenderer.send('dialog:create')` | save as (export) from a result | a | works: the handler takes grants (or the site has a Go branch) | - |
| `renderer/js/events/connections/events-get-connections.js:4104` | `FS.writeFile` | connection card and work area: connect, export, folders, files | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/events/connections/events-get-connections.js:6259` | `Open()` | connection card and work area: connect, export, folders, files | a | a path is refused by the adapter; the Go branch above it calls shell:open-folder | - |
| `renderer/js/events/connections/events-get-connections.js:6469` | `Open()` | connection card and work area: connect, export, folders, files | a | works: shell:open takes http(s) links | - |
| `renderer/js/events/connections/events-get-connections.js:7545` | `FS.statSync` | connection card and work area: connect, export, folders, files | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/events/connections/events-get-connections.js:7599` | `IPCRenderer.send('dialog:create')` | connection card and work area: connect, export, folders, files | a | works: the handler takes grants (or the site has a Go branch) | - |
| `renderer/js/events/connections/events-get-connections.js:7729` | `Open()` | connection card and work area: connect, export, folders, files | a | works: shell:open takes http(s) links | - |
| `renderer/js/events/connections/events-get-connections.js:8125` | `Open()` | connection card and work area: connect, export, folders, files | a | works: shell:open takes http(s) links | - |
| `renderer/js/events/connections/events-get-connections.js:8747` | `Open()` | connection card and work area: connect, export, folders, files | a | a path is refused by the adapter; the Go branch above it calls shell:open-folder | - |
| `renderer/js/events/connections/events-get-connections.js:8915` | `FS.readFile` | connect: session creation | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/events/connections/events-get-connections.js:9071` | `Keytar.findPassword` | connection card and work area: connect, export, folders, files | a | works: keytar adapter over the keytar:* channels | - |
| `renderer/js/events/connections/events-get-connections.js:9074` | `OS.tmpdir` | connection card and work area: connect, export, folders, files | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/events/connections/events-get-connections.js:9077` | `FS.writeFileSync` | connection card and work area: connect, export, folders, files | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/events/connections/events-get-connections.js:9323` | `Keytar.findPassword` | connection card and work area: connect, export, folders, files | a | works: keytar adapter over the keytar:* channels | - |
| `renderer/js/events/connections/events-get-connections.js:9326` | `OS.tmpdir` | connection card and work area: connect, export, folders, files | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/events/connections/events-get-connections.js:9329` | `FS.writeFileSync` | connection card and work area: connect, export, folders, files | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/events/connections/ipc-cql-operations.js:115` | `IPCRenderer.send('dialog:create')` | CQL description save, BLOB upload and preview, table menu pushes | a | works: the handler takes grants (or the site has a Go branch) | - |
| `renderer/js/events/connections/ipc-cql-operations.js:128` | `pathIsAccessible() (FS.accessSync)` | CQL description save, BLOB upload and preview, table menu pushes | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/events/connections/ipc-cql-operations.js:136` | `FS.writeFile` | CQL description save, BLOB upload and preview, table menu pushes | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/events/connections/ipc-cql-operations.js:2993` | `IPCRenderer.send('dialog:create')` | CQL description save, BLOB upload and preview, table menu pushes | a | works: the handler takes grants (or the site has a Go branch) | - |
| `renderer/js/events/connections/ipc-cql-operations.js:3064` | `FS.stat` | CQL description save, BLOB upload and preview, table menu pushes | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/events/connections/ipc-cql-operations.js:3170` | `Open()` | CQL description save, BLOB upload and preview, table menu pushes | a | a path is refused by the adapter; the Go branch above it calls shell:open-folder | - |
| `renderer/js/events/connections/ipc-metadata-dialog.js:612` | `IPCRenderer.send('dialog:create')` | table context menu dialog: Copy To/From | b (message) | message at the time of the sweep (replaced by the Go COPY and grants, F12): the Copy To/From entry showed a toast and opened no dialog (ipc-cql-operations.js, copy-table push); the COPY command itself is gap F12 | major |
| `renderer/js/events/variables.js:270` | `Keytar.setPassword` | variables dialog | a | works: keytar adapter over the keytar:* channels | - |
| `renderer/js/events/variables.js:282` | `Keytar.setPassword` | variables dialog | a | works: keytar adapter over the keytar:* channels | - |
| `renderer/js/events/variables.js:316` | `Keytar.findPassword` | variables dialog | a | works: keytar adapter over the keytar:* channels | - |
| `renderer/js/events/variables.js:317` | `Keytar.findPassword` | variables dialog | a | works: keytar adapter over the keytar:* channels | - |
| `renderer/js/events/workspaces.js:695` | `Open()` | workspaces page: add, import, open folder | a | a path is refused by the adapter; the Go branch above it calls shell:open-folder | - |
| `renderer/js/events/workspaces.js:1086` | `pathIsAccessible() (FS.accessSync)` | workspaces page: add, import, open folder | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/events/workspaces.js:1505` | `IPCRenderer.send('dialog:create')` | workspaces page: add, import, open folder | a | works: the handler takes grants (or the site has a Go branch) | - |
| `renderer/js/events/workspaces.js:1557` | `WebUtils.getPathForFile` | workspaces page: add, import, open folder | a | dead: the drop handler returns a message first in the Go build (folder drops stay off, gap D12 note) | - |
| `renderer/js/events/workspaces.js:1628` | `pathIsAccessible() (FS.accessSync)` | workspaces page: add, import, open folder | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/events/workspaces.js:1632` | `FS.lstatSync` | workspaces page: add, import, open folder | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/events/workspaces.js:1639` | `FS.readdirSync` | workspaces page: add, import, open folder | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/events/workspaces.js:1773` | `FS.readFileSync` | workspaces page: add, import, open folder | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/events/workspaces.js:2005` | `FS.readFileSync` | workspaces page: add, import, open folder | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/init.js:22` | `require('v8-compile-cache')` | start-up, about and update dialogs, logging folder | a | works: bundled or an adapter | - |
| `renderer/js/init.js:28` | `require('fs-extra')` | start-up, about and update dialogs, logging folder | a | works: bundled or an adapter | - |
| `renderer/js/init.js:30` | `require('jquery')` | start-up, about and update dialogs, logging folder | a | works: bundled or an adapter | - |
| `renderer/js/init.js:36` | `require('path')` | start-up, about and update dialogs, logging folder | a | works: bundled or an adapter | - |
| `renderer/js/init.js:41` | `require('electron')` | start-up, about and update dialogs, logging folder | a | works: bundled or an adapter | - |
| `renderer/js/init.js:83` | `FS.ensureFile` | start-up, about and update dialogs, logging folder | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/init.js:248` | `Open()` | start-up, about and update dialogs, logging folder | a | a path is refused by the adapter; the Go branch above it calls shell:open-folder | - |
| `renderer/js/init.js:275` | `Keytar.findPassword` | start-up, about and update dialogs, logging folder | a | works: keytar adapter over the keytar:* channels | - |
| `renderer/js/init.js:641` | `require(computed)` | start-up, about and update dialogs, logging folder | a | works: resolved at build time (bundleRequire) | - |
| `renderer/js/init.js:746` | `require('jquery-sortablejs')` | start-up, about and update dialogs, logging folder | a | works: bundled or an adapter | - |
| `renderer/js/init.js:825` | `require('chartjs-plugin-zoom')` | start-up, about and update dialogs, logging folder | a | works: bundled or an adapter | - |
| `renderer/js/init.js:877` | `require(computed)` | start-up, about and update dialogs, logging folder | a | works: resolved at build time (bundleRequire) | - |
| `renderer/js/init.js:1028` | `pathIsAccessible() (FS.accessSync)` | start-up, about and update dialogs, logging folder | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/init.js:1388` | `require(computed)` | start-up, about and update dialogs, logging folder | a | works: resolved at build time (bundleRequire) | - |
| `renderer/js/init.js:1408` | `FS.readdirSync` | start-up, about and update dialogs, logging folder | a | works: window.__goAssets.list answers before it | - |
| `renderer/js/init.js:1556` | `new SQLite3()` | start-up, about and update dialogs, logging folder | a | dead: credits:list answers first | - |
| `renderer/js/init.js:1625` | `Open()` | start-up, about and update dialogs, logging folder | a | works: shell:open takes http(s) links | - |
| `renderer/js/init.js:1636` | `Open()` | start-up, about and update dialogs, logging folder | a | a path is refused by the adapter; the Go branch above it calls shell:open-folder | - |
| `renderer/js/init.js:1669` | `require(computed)` | start-up, about and update dialogs, logging folder | a | works: resolved at build time (bundleRequire) | - |
| `renderer/js/init.js:1696` | `Open()` | start-up, about and update dialogs, logging folder | a | works: shell:open takes http(s) links | - |
| `renderer/js/init.js:1702` | `Open()` | start-up, about and update dialogs, logging folder | a | works: shell:open takes http(s) links | - |
| `renderer/js/init.js:1927` | `Open()` | start-up, about and update dialogs, logging folder | a | works: shell:open takes http(s) links | - |
| `renderer/js/init.js:1968` | `Open()` | start-up, about and update dialogs, logging folder | a | works: shell:open takes http(s) links | - |
| `renderer/js/init.js:2025` | `Open()` | start-up, about and update dialogs, logging folder | a | a path is refused by the adapter; the Go branch above it calls shell:open-folder | - |
| `renderer/js/intro.js:17` | `require('path')` | intro window | a | works: bundled or an adapter | - |
| `renderer/js/intro.js:18` | `require('electron')` | intro window | a | works: bundled or an adapter | - |
| `renderer/js/intro.js:19` | `require(computed)` | intro window | a | works: resolved at build time (bundleRequire) | - |
| `renderer/js/intro.js:33` | `require(computed)` | intro window | a | works: resolved at build time (bundleRequire) | - |
| `renderer/js/libs.js:21` | `require('v8-compile-cache')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:31` | `require('os')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:33` | `require('electron')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:38` | `require('bytes')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:40` | `require('convert-hex')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:45` | `require('value-size')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:50` | `require('i18next')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:56` | `require('id-16')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:61` | `require('random-flat-colors')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:66` | `require('tinycolor2')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:68` | `require('hex-to-rgb')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:70` | `require('highlight.js/lib/core')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:72` | `require('ansi-to-html')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:74` | `require('cheerio')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:76` | `require('appdata-path')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:81` | `require('json-beautify')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:86` | `require('sort-json')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:88` | `require(computed)` | module loading | a | works: resolved at build time (bundleRequire) | - |
| `renderer/js/libs.js:90` | `require('tabulator-tables')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:92` | `require('axios')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:97` | `require('@ramumb/strip-tags')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:99` | `require('stripchar')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:101` | `require('escape-html')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:103` | `require('marked')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:105` | `require('yaml')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:107` | `require('front-matter')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:112` | `require('node-rsa')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:117` | `require('keytar')` | module loading | a | works: keytar adapter over the keytar:* channels | - |
| `renderer/js/libs.js:122` | `require('node-machine-id')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:124` | `require('autosize')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:129` | `require('open')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:131` | `require('detect-file-type')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:133` | `require('validate-date')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:135` | `require('is-timestamp')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:140` | `require('port-get')` | module loading | a | works as a stand-in that throws when used; every use is gated (see the rows of its API) | - |
| `renderer/js/libs.js:145` | `require('jsonrepair')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:147` | `require('store')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:149` | `require('hash-wasm')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:152` | `require('bcryptjs')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:154` | `require('zxcvbn')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:156` | `require('sudo-prompt')` | module loading | a | works as a stand-in that throws when used; every use is gated (see the rows of its API) | - |
| `renderer/js/libs.js:158` | `require('better-sqlite3')` | module loading | a | works as a stand-in that throws when used; every use is gated (see the rows of its API) | - |
| `renderer/js/libs.js:160` | `require('node-cmd')` | module loading | a | works as a stand-in that throws when used; every use is gated (see the rows of its API) | - |
| `renderer/js/libs.js:165` | `require('@xterm/xterm')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:167` | `require('@xterm/addon-canvas')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:169` | `require('xterm-theme')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:171` | `require('xterm-webfont')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:174` | `require('sanitize-filename')` | module loading | a | works: bundled or an adapter | - |
| `renderer/js/libs.js:193` | `FS.readdirSync` | module loading | a | works: fs stand-in lists the embedded custom_modules/renderer folder | - |
| `renderer/js/libs.js:224` | `require(computed)` | module loading | a | works: resolved at build time (bundleRequire) | - |
| `renderer/js/utils/app.js:118` | `FS.accessSync` | path check | a | always false in Go; every caller has a Go branch (see the pathIsAccessible rows) | - |
| `renderer/js/utils/app.js:166` | `MachineID()` | shared helpers: path check, temp sweep, machine ID, save dialog | a | dead: machine:id answers first | - |
| `renderer/js/utils/app.js:459` | `OS.tmpdir` | temp folder sweep | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/utils/app.js:467` | `FS.readdir` | temp folder sweep | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/utils/app.js:486` | `FS.removeSync` | shared helpers: path check, temp sweep, machine ID, save dialog | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/utils/app.js:494` | `FS.readdir` | shared helpers: path check, temp sweep, machine ID, save dialog | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/utils/app.js:502` | `FS.removeSync` | shared helpers: path check, temp sweep, machine ID, save dialog | a | dead: behind a viaIPC()/__goIPC branch | - |
| `renderer/js/utils/app.js:946` | `IPCRenderer.send('dialog:create')` | save results/content to a file | a | works: the handler takes grants (or the site has a Go branch) | - |
| `renderer/js/utils/app.js:1093` | `Sudo.exec` | OS authentication toggle | a | dead: settings.js returns before promptSudo in the Go build (gap F9) | - |
| `renderer/js/utils/app.js:1193` | `Terminal.runSync` | host check (unused) | a | dead: isHostUbuntu has no caller | - |
| `renderer/js/utils/app.js:1788` | `require('uuid')` | shared helpers: path check, temp sweep, machine ID, save dialog | a | works: bundled or an adapter | - |
| `renderer/js/utils/crypto.js:267` | `Keytar.findPassword` | RSA key in the keychain | a | works: keytar adapter over the keytar:* channels | - |
| `renderer/js/utils/crypto.js:286` | `Keytar.setPassword` | keys, secrets, free ports, SSH client check | a | works: keytar adapter over the keytar:* channels | - |
| `renderer/js/utils/crypto.js:287` | `Keytar.deletePassword` | keys, secrets, free ports, SSH client check | a | works: keytar adapter over the keytar:* channels | - |
| `renderer/js/utils/crypto.js:357` | `new NodeRSA()` | RSA encrypt | a | degrades by design: with the main-process key the adapter reports the call and the text goes on unchanged; Go seals it | - |
| `renderer/js/utils/crypto.js:396` | `new NodeRSA()` | RSA decrypt | a | degrades by design: with the main-process key the adapter reports the call and the text goes on unchanged; Go seals it | - |
| `renderer/js/utils/crypto.js:432` | `PortGet()` | free port | a | dead: both callers (docker.js after its Go branch, background window) never reach it | - |
| `renderer/js/utils/crypto.js:572` | `Terminal.run` | SSH client check | a | dead: tunnelSSH.checkClient is called only on paths the Go build skips (the main process opens tunnels) | - |
