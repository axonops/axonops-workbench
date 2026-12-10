#!/usr/bin/env bash
# Builds the packaged binary: -tags production (never dev or probe), the
# renderer embedded, stripped, -trimpath, then writes the checksums and the
# build record next to it. Called by `make release`, after the bundles
# and the embedded tree have been made (make bundle stage-assets).
#
# usage: scripts/release.sh <out-dir>
# env:   GO, NATIVE_TAGS (gtk3 on Linux), REPO, REPRO=1 (build twice, compare),
#        REQUIRE_CQLAI=0 (allow a build without the CQL driver), REQUIRE_SQLITE=1
#        (fail instead of building without),
#        RELEASE_EXTRA_TAGS (anything but dev or probe),
#        VERSION (windows only: the version resource; default: version in package.json),
#        BUNDLE_PACKAGES (default dist/bundle-packages.txt, written by make bundle),
#        BUNDLE_NODE_MODULES (default node_modules)
set -euo pipefail

out=${1:?usage: release.sh <out-dir>}
here=$(cd "$(dirname "$0")/.." && pwd)
cd "$here"
GO=${GO:-go}
goos=$($GO env GOOS)
goarch=$($GO env GOARCH)
exe=""; [ "$goos" = windows ] && exe=.exe

sha256() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$@"; else shasum -a 256 "$@"; fi
}

# 1. The tags. dev and probe make a binary that reads its root and renderer
#    from the environment or binds a reporting service: not a product.
if [[ "${GOFLAGS:-}" == *-tags* ]]; then
  echo "release: GOFLAGS carries -tags; unset it (the tags are chosen here)" >&2; exit 1
fi
tags="${NATIVE_TAGS:-} production ${RELEASE_EXTRA_TAGS:-}"
for t in $tags; do
  case "$t" in dev|probe) echo "release: refusing to build with the $t tag" >&2; exit 1;; esac
done

# 2. The staged renderer must be there.
if [ ! -f cmd/workbench/embedded/renderer/views/index.html ]; then
  echo "release: cmd/workbench/embedded is empty: run make stage-assets" >&2; exit 1
fi
if ! ls cmd/workbench/bundles/*.js >/dev/null 2>&1; then
  echo "release: no page bundles in cmd/workbench/bundles: run make bundle" >&2; exit 1
fi

# 3. Optional pieces that need modules which may not resolve (offline,
#    unpublished): used when they resolve, never silently dropped.
optional() { # tag, REQUIRE_ variable value, what it gives
  if $GO list -tags "$tags $1" -deps ./cmd/workbench >/dev/null 2>&1; then
    tags="$tags $1"; echo "release: $1 on ($3)"; return
  fi
  if [ "$2" = 1 ]; then echo "release: $1 is required but its modules do not resolve" >&2; exit 1; fi
  echo "release: WARNING $1 OFF, $3 is NOT in this build (modules do not resolve)" >&2
  missing="${missing:-} $1"
}
missing=""
optional cqlai_public "${REQUIRE_CQLAI:-1}" "the real CQL driver; without it connecting reports unavailable"
optional modernc_sqlite "${REQUIRE_SQLITE:-0}" "the SQLite driver for the About credits"
tags=$(echo $tags)

dest="$out/workbench-$goos-$goarch"
rm -rf "$dest"; mkdir -p "$dest/data"
ldflags="-s -w"; [ "$goos" = windows ] && ldflags="$ldflags -H windowsgui"
# 3b. Windows: icon, version information and manifest go in as a .syso that
#     the linker picks up (tools/winres, stdlib only). Build-time only, gitignored.
syso=""
if [ "$goos" = windows ]; then
  wver=${VERSION:-$(sed -n 's/^[[:space:]]*"version":[[:space:]]*"\([^"]*\)".*/\1/p' "${REPO:-.}/package.json" | head -n 1)}
  imgs="${REPO:-.}/renderer/assets/images"
  syso="cmd/workbench/rsrc_windows_${goarch}.syso"
  trap 'rm -f "$syso"' EXIT
  $GO run ./tools/winres -arch "$goarch" -version "${wver#v}" \
    -icon "$imgs/axonops-icon-256x256.ico" -icon "$imgs/axonops-icon-128x128.ico" -out "$syso"
  echo "release: windows resources ${wver#v} -> $syso"
fi
build() { $GO build -trimpath -tags "$tags" -ldflags "$ldflags" -o "$1" ./cmd/workbench; }

echo "release: go build -trimpath -tags '$tags' -ldflags '$ldflags'"
build "$dest/workbench$exe"

# 4. Verify what was built, not what was asked for: the binary's own record.
$GO version -m "$dest/workbench$exe" > "$dest/go-modules.txt"
built=$(sed -n 's/^[[:space:]]*build[[:space:]]*-tags=//p' "$dest/go-modules.txt")
case " ${built//,/ } " in *" production "*) ;; *) echo "release: built binary lacks the production tag ($built)" >&2; exit 1;; esac
case " ${built//,/ } " in *" dev "*|*" probe "*) echo "release: built binary has dev or probe ($built)" >&2; exit 1;; esac

if [ -n "$syso" ]; then
  $GO run ./tools/winres -check "$dest/workbench$exe" || { echo "release: $dest/workbench$exe lacks the icon, version or manifest" >&2; exit 1; }
fi

# 5. Reproducibility: the same tree and toolchain give the same bytes.
if [ "${REPRO:-0}" = 1 ]; then
  build "$dest/workbench.second$exe"
  if cmp -s "$dest/workbench$exe" "$dest/workbench.second$exe"; then echo "release: second build is byte-identical"
  else echo "release: second build differs from the first" >&2; rm -f "$dest/workbench.second$exe"; exit 1; fi
  rm -f "$dest/workbench.second$exe"
fi

# 6. The credits database sits next to the executable (creditsPath).
cp "${REPO:-.}/data/credits.db" "$dest/data/credits.db"

# 6b. The licence, the notice and the third-party notices go into every
#     package: the licences of the Go modules linked in, of the npm packages
#     in the bundles and the staged tree, and of the vendored scripts. Paths
#     without REPO are inside the Go module, the current folder.
cp "${REPO:-.}/LICENSE" "${REPO:-.}/NOTICE" "$dest/"
packages_list=${BUNDLE_PACKAGES:-${REPO:-.}/dist/bundle-packages.txt}
[ -f "$packages_list" ] || { echo "release: $packages_list is missing: run make bundle" >&2; exit 1; }
$GO run ./tools/notices -modules "$dest/go-modules.txt" -npm "$packages_list" -root "${REPO:-.}" \
  -module-root . -staged cmd/workbench/embedded/node_modules -node-modules "${BUNDLE_NODE_MODULES:-${REPO:-.}/node_modules}" \
  -vendored "${REPO:-.}/renderer/js/external" -vendored-list tools/notices/vendored.txt \
  -out "$dest/THIRD-PARTY-NOTICES.txt"

{
  echo "go:       $($GO version)"
  echo "target:   $goos/$goarch"
  echo "tags:     $tags"
  echo "ldflags:  $ldflags"
  echo "trimpath: yes"
  echo "missing:  ${missing:-none}"
  echo "commit:   $(git -C "${REPO:-.}" rev-parse HEAD 2>/dev/null || echo unknown)"
  echo "dirty:    $(git -C "${REPO:-.}" status --porcelain 2>/dev/null | grep -c . || true) changed paths"
} > "$dest/BUILD-INFO.txt"

# 7. Checksums over everything shipped, and the module list as the SBOM. The
#    module list is what the binary embeds (go version -m); a CycloneDX/SPDX
#    document is a follow-up (docs/go-packaging.md).
(cd "$dest" && sha256 "workbench$exe" data/credits.db go-modules.txt BUILD-INFO.txt LICENSE NOTICE THIRD-PARTY-NOTICES.txt > SHA256SUMS)
echo "release: $dest"
cat "$dest/SHA256SUMS"
