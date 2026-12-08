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
| macOS | Open the dmg (or unzip the zip, or run the pkg) and replace `AxonOps Workbench` in `/Applications`. Apple silicon only (`-mac-arm64` files): Intel Macs are no longer supported, so stay on the last Electron release there. |
| Windows | Run `AxonOps.Workbench-<version>-win-x64.exe` over the old install, or the `.msi` over an MSI install. Removing the old version first is not needed. |

Linux needs WebKitGTK 4.1 (`libwebkit2gtk-4.1`): Debian 12, Ubuntu 22.04, Fedora, or newer. Older distributions are no longer supported. Windows needs the WebView2 runtime: the `.exe` installer fetches it when it is missing, the `.msi` does not.

## What changed

| Area | Change |
|------|--------|
| Runtime | No Chromium. Developer tools are not available in packaged builds. |
| Updates | The update check lists the release notes and the files of your platform; the Electron release's dialog listed no files and offered the release page only. |
| Proxy and certificates | The update check, Vault and OpenBao, and the AI providers read `HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY`, `SSL_CERT_FILE` and `SSL_CERT_DIR` from the environment. When `SSL_CERT_FILE` or `SSL_CERT_DIR` cannot be read, those requests fail and the rest of the app works. |
| AxonOps and the AI assistant | They open in a sandboxed frame inside the app, or in their own window with the "Open in window" button. |
| Pre and post connection scripts | The paths in `cqlsh.rc` are not run any more. Add the program again from the terminal button of the connection card and approve it once. |
| SSH host keys | A host key is trusted the first time it is seen and the connection is refused when it changes later. |
| Vault and OpenBao | The token is the one you give the app; it is never read from `VAULT_TOKEN`, `BAO_TOKEN` or `~/.vault-token`. Plain `http` is accepted for local addresses only. |
| Content protection and AI assistant switches | The operating system password prompt is gone. The switches apply when the settings are saved, and content protection is applied again at each start. |
| `COPY` options | `DATETIMEFORMAT`, `BOOLSTYLE`, `DECIMALSEP`, `THOUSANDSSEP`, `BEGINTOKEN`, `ENDTOKEN`, `FLOATPRECISION`, `DOUBLEPRECISION`, `SKIPCOLS` and `CONFIGFILE`, and an `ENCODING` other than UTF-8, fail the whole statement. The Electron release accepted these options, ignored them and ran the `COPY`. `ERRFILE` is accepted and ignored. |
| Linux launcher | The window class is `axonops-workbench`. There is no AppImage (there was none before) and no `--no-sandbox` flag. |

## What did not come across

| Feature | Detail |
|---------|--------|
| DataStax Astra DB | Removed. Astra DB connections saved by the Electron release are still listed but refuse to connect with a message; delete them. |
| Command line mode | Only `--version` and `--help` work. `list-workspaces`, `list-connections`, `import-*`, `test-connection` and the other commands of [docs/cli.md](cli.md) exit with status 2. |
| Query history, custom shortcuts and zoom level | These lived in the browser storage of the Electron app and are not imported. The new release keeps them from the first run. The AxonOps integration toggles and the choices made in "do not ask again" dialogs are in the same place and start again. |
| Dropping workspace folders on the window | Use the folder button of the import dialog. |
| CQL shell commands | `EXPAND` and `HELP` answer "not available in this build". `CLEAR` and `CLS` clear the console, typed in any letter case. |
| `cqlsh.rc` options | Only the host, port, SSL settings and the connect and request timeouts are used; each connect logs the names of the options that were ignored. |
| Dock badge on Linux | Only macOS shows a badge. |
| Homebrew cask, apt and yum repositories | Not published for the Go release; install from the release page. |
| Windows installer for all users | An Electron install made for all users (`/allusers`) is not replaced; remove it first. |

## Not supported in either release

The Electron release did not support this either; it is listed so that statements copied from cqlsh are not a surprise.

| Feature | Detail |
|---------|--------|
| CQL shell commands | `CAPTURE`, `SHOW`, `LOGIN` and a typed `SOURCE` answer "not available in this build". The Execute file button replaces `SOURCE`. |

## Building from source

See [development.md](development.md) and [docs/go-packaging.md](go-packaging.md).
