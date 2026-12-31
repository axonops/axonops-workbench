# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

This file was introduced during the 0.9.x series. For changes released before it
existed, see the [GitHub releases](https://github.com/axonops/axonops-workbench/releases).

## [Unreleased]

### Removed

- The AI assistant, a web page at `ai.axonops.cloud` that has been shut down: its
  button, its setting and the permission to open that address. AI mode in the
  query console, with your own provider, replaces it
  ([#1164](https://github.com/axonops/axonops-workbench/issues/1164)).
- DataStax Astra DB support: the Astra DB connection type and its dialog. Astra DB
  connections saved by an earlier release are still listed, but connecting or
  testing them fails with a message asking to remove them.

### Fixed

- The AxonOps dashboard of a local cluster created by the Electron app opens again,
  in its tab and in a window. The port it allows now comes from the cluster's
  compose file and not from the saved list, which could hold a different one
  ([#1170](https://github.com/axonops/axonops-workbench/issues/1170)).
- `SERIAL CONSISTENCY` answers that it is not available in this build, and the
  serial level is no longer offered or shown. It was reported as set but never
  sent to the cluster, which used its own default
  ([#1159](https://github.com/axonops/axonops-workbench/issues/1159)).
- A query trace is now waited for until Cassandra has finished writing it, for
  10 seconds by default (`traceWaitSeconds` in the `[limit]` section of the
  configuration file, 60 at most). A trace that is still incomplete by then is
  shown as such, with a button to read it again
  ([#1162](https://github.com/axonops/axonops-workbench/issues/1162)).
- AI mode no longer takes a semicolon or a keyword inside a CQL string for a
  statement of its own when it decides whether a statement only reads
  ([#1161](https://github.com/axonops/axonops-workbench/issues/1161)).
- The AI's copy of the schema is refreshed after a schema change that starts with
  a comment ([#1160](https://github.com/axonops/axonops-workbench/issues/1160)).
- The `generate-sbom` release job no longer fails during dependency installation.
  It was pinned to Node 20.17.0, where `require()` of an ES module is not yet
  supported, so Electron's post-install script crashed with `ERR_REQUIRE_ESM`
  loading `@electron/get@5`. The job now runs on Node 22.12.0, the version
  `electron@41` declares in its `engines` field
  ([#1091](https://github.com/axonops/axonops-workbench/issues/1091)).

### Security

- Removed `cheerio`, and with it the affected versions of `domutils` and
  `css-what`; the tree node HTML is now edited with the browser's `DOMParser`.
  `otlptracegrpc` is updated to 1.48.0
  ([#1173](https://github.com/axonops/axonops-workbench/issues/1173)).
- Resolved all 8 outstanding `npm audit` advisories (6 high, 2 moderate). Most were
  caused by `overrides` entries in `package.json` that pinned versions below the
  patched releases, so the overrides themselves were holding vulnerable code in place
  ([#1088](https://github.com/axonops/axonops-workbench/issues/1088)).
  - `js-yaml` — quadratic CPU consumption in `!!omap` resolution (GHSA-5p4m-2wfm-xmqj).
  - `brace-expansion` — denial of service via unbounded expansion (GHSA-mh99-v99m-4gvg,
    GHSA-rgw5-rvv9-x895).
  - `undici` — response desynchronization, cross-user information disclosure, CRLF
    injection and cookie attribute injection (GHSA-8xcm-r25x-g524, GHSA-4cwx-7wf7-3272,
    GHSA-m8rv-5g2x-5cg5, GHSA-jr45-8vmc-qm54, GHSA-v3r7-h72x-cjcm).
  - `dompurify` — cross-site scripting via a detached subtree left executable after
    `IN_PLACE` hook removal (GHSA-55q2-fjhq-7xh7). This also clears the advisory
    reported against `monaco-editor`, which bundles it.
  - `fast-uri` — host confusion via a backslash authority introducer (GHSA-7p8r-x3mc-p8w7).
  - `browserslist` — unbounded memory growth and a crash via untrusted custom stats
    (GHSA-c83g-rgw3-j3cx, GHSA-73wf-gq98-2v4g).
  - `electron` — sandboxed iframes could bypass the `allow-popups` restriction through
    the OpenURL navigation path (GHSA-9f4c-93c8-jc8g).

[Unreleased]: https://github.com/axonops/axonops-workbench/compare/v0.9.3...HEAD
