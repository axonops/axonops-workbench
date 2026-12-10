# AxonOps Workbench command line

The Go build of AxonOps Workbench has no command line mode. It answers two arguments before any window opens, and refuses the commands of the Electron release.

| Argument | Result |
|----------|--------|
| `-v`, `--version` | Prints the version and exits with status 0 |
| `-h`, `--help` | Prints the usage text and exits with status 0 |
| none | Opens the window |

```bash
axonops-workbench --version
axonops-workbench --help
```

## Commands removed from the Electron release

`--list-workspaces`, `--list-connections`, `--import-workspace`, `--import-connection`, `--test-connection`, `--json`, `--delete-file` and `--copy-to-default` are not available. The program prints a message and exits with status 2 instead of opening the window, so a script that called them fails rather than waiting. Import workspaces and connections from the app instead.

On Windows the executable is a GUI program without a console, so the text of `--version` and `--help` may not appear in a terminal; the exit status is still set.

See [migration-from-electron.md](migration-from-electron.md) for the other changes from the Electron release.
