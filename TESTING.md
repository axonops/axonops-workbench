# Testing Guide for AxonOps Workbench

The app is a Go program (`cmd/`, `internal/`) that serves the web UI in `renderer/` to the system web view. Tests live in three places.

| Layer | Where | Run with |
|-------|-------|----------|
| Go unit tests | `internal/**`, `cmd/workbench` | `make test` |
| Gherkin scenarios (godog) | `tests/bdd/features`, steps in `tests/bdd/steps` | `make bdd` |
| Smoke probe of the real app under Xvfb (Linux) | `scripts/smoke-probe.sh`, `cmd/workbench/probe` | `make probe` |
| jest tests of the renderer helpers | `tests/unit/renderer` | `npm test` |

## Quick start

```bash
git clone https://github.com/axonops/axonops-workbench.git
cd axonops-workbench
npm ci --ignore-scripts          # esbuild, jest and the renderer's packages
make deps-linux                  # lists the Linux packages the build needs
make bundle                      # page bundles embedded by the build
make test
make bdd
make vet
make fmt-check
```

The probe needs `xvfb`, `dbus-daemon` and `imagemagick`; it builds its own `-tags 'dev probe'` binary, writes everything under the output folder you give it and never touches your home folder.

## Go tests

- `-race` is on in `make test`. Linux needs the `gtk3` tag (the Makefile sets it).
- Scenarios are Gherkin files with a thin step layer, one feature per behaviour. Cover the happy path and invalid or edge input. Each scenario builds its own state, so they run in parallel.
- The packages that talk to Cassandra use a fake driver in unit tests. `internal/services/cqlai/integration_test.go` runs against a real server when `CQLAI_TEST_HOST` is set (tags `cqlai_public cqlai_integration`); CI starts Cassandra 4.1 and 5.0 for it.
- `internal/ipc/testdata/channels.json` lists the IPC channels the renderer uses. After adding or removing one, regenerate it and classify new channels in `status.go`:

  ```bash
  go run ./cmd/ipcscan -out internal/ipc/testdata/channels.json
  ```

- `internal/nodescan` pins the renderer's remaining uses of `require(`, `FS.*Sync(` and `<webview>` to `baseline.json`; the counts can only go down (`go test ./internal/nodescan -run TestBaseline -update`).

## jest tests

`npm test` runs the tests of renderer helpers that the page bundles carry: the IP check, the MD5 adapter and the tool-folder rules. They run in jsdom (`jest.config.js`, setup in `tests/setup`). Add a test there when a helper in `renderer/js/utils` changes.

```bash
npm test
npm run test:coverage
npm run lint
```

## Continuous integration

`.github/workflows/go-ci.yml` runs gofmt, vet for Linux, Windows and macOS, the race tests and scenarios, the node-use baseline, the jest tests, the release build with a reproducibility check, and the security scanners. See [docs/go-packaging.md](docs/go-packaging.md).
