# Moving from the Electron release to the Go release

AxonOps Workbench is now a Go program that uses the web view of the operating system (WebKitGTK on Linux, WKWebView on macOS, WebView2 on Windows) instead of Electron. The screens are the same. This page lists what stays, what is different and what did not come across.

## What stays the same

| Item | State |
|------|-------|
| Data folder | Unchanged: `~/.axonops-workbench` on Linux and macOS, `%USERPROFILE%\axonops-workbench` on Windows. Workspaces, connections, snippets, local clusters and `config/app-config.cfg` are read as they are. Settings added by the new release are filled in with their defaults on first start; your values are kept. |
| Upgrade | Install over the old release. Nothing needs to be uninstalled or exported first. |
| Package names | Same file names and the same Linux package name (`axonops-workbench`), so `apt`, `dnf` or `rpm -U` upgrade the old package. |
| Languages | All seven are kept. |

## Installing over the old release

| Platform | What to do |
|----------|------------|
| Linux (deb, rpm) | `sudo apt install ./AxonOps.Workbench-<version>-linux-amd64.deb`, or `sudo dnf install` / `sudo rpm -U` for the rpm. The launcher and the `axonops-workbench` command are restored by the package. |
| Linux (tar.gz) | Unpack and run `./workbench` from the folder. |
| macOS | Open the dmg (or unzip the zip, or run the pkg) and replace `AxonOps Workbench` in `/Applications`. Apple silicon only (`-mac-arm64` files): Intel Macs are no longer supported, so stay on the last Electron release there. Its update dialog may list the arm64 files, which do not run on Intel. |
| Windows | Run `AxonOps.Workbench-<version>-win-x64.exe` over the old install, or the `.msi` over an MSI install. Removing the old version first is not needed. |

Linux needs WebKitGTK 4.1 (`libwebkit2gtk-4.1`): Debian 12, Ubuntu 22.04, Fedora, or newer. Older distributions are no longer supported. Windows needs the WebView2 runtime, which the installer fetches when it is missing.

## What changed

| Area | Change |
|------|--------|
| Runtime | No Chromium. The program is one binary of about 80 MB. Developer tools are not available in packaged builds. |
| Updates | The update check lists the release notes and the files of your platform, as before. It reads `HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY` and `SSL_CERT_FILE` from the environment. |
| AxonOps | The dashboards open in a sandboxed frame inside the app, or in their own window with the "Open in window" button. |
| Pre and post connection scripts | The paths in `cqlsh.rc` are not run any more. Add the program again from the terminal button of the connection card and approve it once. |
| SSH host keys | A host key is trusted the first time it is seen and the connection is refused when it changes later. |
| Vault and OpenBao | The token is the one you give the app; it is never read from `VAULT_TOKEN`, `BAO_TOKEN` or `~/.vault-token`. Plain `http` is accepted for local addresses only. |
| Content protection switch | It applies at once; the operating system password prompt is gone. |
| Linux launcher | The window class is `axonops-workbench`. There is no AppImage (there was none before) and no `--no-sandbox` flag. |
| Windows installer | Per-user install as before; the Windows arm64 build is not published. |
| macOS | No Mac App Store build. |

## What did not come across

| Feature | Detail |
|---------|--------|
| DataStax Astra DB | Removed. Astra DB connections saved by the Electron release are still listed but refuse to connect with a message; delete them. |
| Command line mode | Only `--version` and `--help` work. `list-workspaces`, `list-connections`, `import-*`, `test-connection` and the other commands of [docs/cli.md](cli.md) exit with status 2. |
| Query history, custom shortcuts and zoom level | These lived in the browser storage of the Electron app and are not imported. The new release keeps them from the first run. The AxonOps integration toggles and the choices made in "do not ask again" dialogs are in the same place and start again. |
| Dropping workspace folders on the window | Use the folder button of the import dialog. |
| AI assistant | Removed: the service at `ai.axonops.cloud` was shut down. AI mode in the query console, with your own provider, replaces it. |
| CQL shell commands | `CAPTURE`, `SHOW`, `LOGIN`, `CLEAR`, `EXPAND`, `SERIAL CONSISTENCY` and a typed `SOURCE` answer "not available in this build". The Execute file button replaces `SOURCE`. |
| `COPY` options | The date format, separator, boolean style, encodings other than UTF-8, token range and error file options are not applied. |
| `cqlsh.rc` options | Only the host, port, SSL settings and the connect and request timeouts are used; each connect logs the names of the options that were ignored. |
| Dock badge on Linux | Only macOS shows a badge. |
| Homebrew cask, apt and yum repositories | Not published for the Go release; install from the release page. |
| Windows installer for all users | An Electron install made for all users (`/allusers`) is not replaced; remove it first. |

## Building from source

See [development.md](development.md) and [docs/go-packaging.md](go-packaging.md).
