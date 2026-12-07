# Testing Guide for AxonOps Workbench

The app is a Go program (`go/`) that serves the web UI in `renderer/` to the system web view. Tests live in three places.

| Layer | Where | Run with |
|-------|-------|----------|
| Go unit tests | `go/internal/**`, `go/cmd/workbench` | `make -C go test` |
| Gherkin scenarios (godog) | `go/tests/bdd/features`, steps in `go/tests/bdd/steps` | `make -C go bdd` |
| Smoke probe of the real app under Xvfb (Linux) | `go/scripts/smoke-probe.sh`, `go/cmd/workbench/probe` | `make -C go probe` |
| jest tests of the renderer helpers | `tests/unit/renderer` | `npm test` |

## Quick start

```bash
git clone https://github.com/axonops/axonops-workbench.git
cd axonops-workbench
npm ci --ignore-scripts          # esbuild, jest and the renderer's packages
make -C go deps-linux            # lists the Linux packages the build needs
make -C go bundle                # page bundles embedded by the build
make -C go test
make -C go bdd
make -C go vet
make -C go fmt-check
```

The probe needs `xvfb`, `dbus-daemon` and `imagemagick`; it builds its own `-tags 'dev probe'` binary, writes everything under the output folder you give it and never touches your home folder.

## Go tests

- `-race` is on in `make test`. Linux needs the `gtk3` tag (the Makefile sets it).
- Scenarios are Gherkin files with a thin step layer, one feature per behaviour. Cover the happy path and invalid or edge input. Each scenario builds its own state, so they run in parallel.
- The packages that talk to Cassandra use a fake driver in unit tests. `go/internal/services/cqlai/integration_test.go` runs against a real server when `CQLAI_TEST_HOST` is set (tags `cqlai_public cqlai_integration`); CI starts Cassandra 4.1 and 5.0 for it.
- `go/internal/ipc/testdata/channels.json` lists the IPC channels the renderer uses. After adding or removing one, regenerate it and classify new channels in `status.go`:

  ```bash
  cd go && go run ./cmd/ipcscan -root .. -out internal/ipc/testdata/channels.json
  ```

- `go/internal/nodescan` pins the renderer's remaining uses of `require(`, `FS.*Sync(` and `<webview>` to `baseline.json`; the counts can only go down (`go test ./internal/nodescan -run TestBaseline -update`).

## jest tests

`npm test` runs the tests of renderer helpers that the page bundles carry: the IP check, the MD5 adapter and the tool-folder rules. They run in jsdom (`jest.config.js`, setup in `tests/setup`). Add a test there when a helper in `renderer/js/utils` changes.

```bash
npm test
npm run test:coverage
npm run lint
```

## Continuous integration

`.github/workflows/go-ci.yml` runs gofmt, vet for Linux, Windows and macOS, the race tests and scenarios, the node-use baseline, the jest tests, the release build with a reproducibility check, and the security scanners. See [docs/go-packaging.md](docs/go-packaging.md).
