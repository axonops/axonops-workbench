#!/usr/bin/env bash
# Makes the deb, rpm and tar.gz of a release build with nfpm.
#
# usage: scripts/package-linux.sh <release-dir> <out-dir>
#   <release-dir> is dist/workbench-linux-<arch> from `make release`.
# env:   VERSION (default: version in package.json), NFPM (command; default
#        a pinned `go run`).
# Names follow the Electron release assets so download links keep working:
# AxonOps.Workbench-<ver>-linux-{amd64,arm64}.deb, -{x86_64,aarch64}.rpm,
# -{x64,arm64}.tar.gz, each with a .sha256sum.
set -euo pipefail

rel=${1:?usage: package-linux.sh <release-dir> <out-dir>}
out=${2:?usage: package-linux.sh <release-dir> <out-dir>}
here=$(cd "$(dirname "$0")/.." && pwd)
cd "$here"

case "$(basename "$rel")" in
  workbench-linux-amd64) NFPM_ARCH=amd64; rpm_arch=x86_64; tar_arch=x64;;
  workbench-linux-arm64) NFPM_ARCH=arm64; rpm_arch=aarch64; tar_arch=arm64;;
  *) echo "package-linux: $rel is not a workbench-linux-<arch> release folder" >&2; exit 1;;
esac
for f in workbench data/credits.db LICENSE NOTICE THIRD-PARTY-NOTICES.txt; do
  [ -f "$rel/$f" ] || { echo "package-linux: $rel/$f missing: run make release" >&2; exit 1; }
done

VERSION=${VERSION:-$(sed -n 's/^[[:space:]]*"version":[[:space:]]*"\([^"]*\)".*/\1/p' package.json | head -n 1)}
VERSION=${VERSION#v}
[ -n "$VERSION" ] || { echo "package-linux: no version" >&2; exit 1; }

nfpm=${NFPM:-"go run github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.43.1"}
mkdir -p dist
ln -sfn "$(cd "$rel" && pwd)" dist/stage-linux
export NFPM_ARCH VERSION
mkdir -p "$out"
out=$(cd "$out" && pwd)

# shellcheck disable=SC2086 # $nfpm is a command line
$nfpm package -f packaging/linux/nfpm.yaml -p deb -t "$out/AxonOps.Workbench-$VERSION-linux-$NFPM_ARCH.deb"
# shellcheck disable=SC2086
$nfpm package -f packaging/linux/nfpm.yaml -p rpm -t "$out/AxonOps.Workbench-$VERSION-linux-$rpm_arch.rpm"

# A tarball of the same tree. Like electron-builder's, its one top-level folder
# is the file name without .tar.gz.
top=AxonOps.Workbench-$VERSION-linux-$tar_arch
tarname=$top.tar.gz
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/$top/data"
cp "$rel/workbench" "$tmp/$top/"
cp "$rel/data/credits.db" "$tmp/$top/data/"
cp "$rel/THIRD-PARTY-NOTICES.txt" "$tmp/$top/"
cp LICENSE NOTICE renderer/assets/images/axonops-icon-256x256.png packaging/linux/axonops-workbench.desktop "$tmp/$top/"
tar --sort=name --owner=0 --group=0 --numeric-owner --mtime='2000-01-01 00:00Z' \
  -C "$tmp" -czf "$out/$tarname" "$top"

cd "$out"
for f in AxonOps.Workbench-"$VERSION"-linux-*; do
  case "$f" in *.sha256sum) continue;; esac
  sha256sum "$f" > "$f.sha256sum"
done
ls -l "$out"
