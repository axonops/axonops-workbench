#!/usr/bin/env bash
# Makes the NSIS installer of a Windows release build.
#
# usage: scripts/package-windows.sh <release-dir> <out-dir>
#   <release-dir> is dist/workbench-windows-<arch> from `make release`.
# env:   VERSION (default: version in ../package.json), MAKENSIS (default makensis).
# Signing is not done here: the release workflow signs the installer afterwards.
set -euo pipefail

rel=${1:?usage: package-windows.sh <release-dir> <out-dir>}
out=${2:?usage: package-windows.sh <release-dir> <out-dir>}
here=$(cd "$(dirname "$0")/.." && pwd)
cd "$here"

case "$(basename "$rel")" in
  workbench-windows-amd64) arch=amd64; name_arch=x64;;
  workbench-windows-arm64) arch=arm64; name_arch=arm64;;
  *) echo "package-windows: $rel is not a workbench-windows-<arch> release folder" >&2; exit 1;;
esac
for f in workbench.exe data/credits.db; do
  [ -f "$rel/$f" ] || { echo "package-windows: $rel/$f missing: run make release" >&2; exit 1; }
done

VERSION=${VERSION:-$(sed -n 's/^[[:space:]]*"version":[[:space:]]*"\([^"]*\)".*/\1/p' ../package.json | head -n 1)}
VERSION=${VERSION#v}
# NSIS wants x.y.z numbers for the version resource; the tag may carry a suffix.
numeric=${VERSION%%-*}
[[ "$numeric" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "package-windows: version $VERSION is not x.y.z[-suffix]" >&2; exit 1; }

mkdir -p "$out"
out=$(cd "$out" && pwd)
installer="$out/AxonOps.Workbench-$VERSION-win-$name_arch.exe"
srcdir=$(cd "$rel" && pwd)
if [ "$(uname -o 2>/dev/null)" = Msys ]; then srcdir=$(cygpath -w "$srcdir"); installer=$(cygpath -w "$installer"); fi

"${MAKENSIS:-makensis}" -V2 -DVERSION="$numeric" -DARCH="$arch" -DSRC="$srcdir" -DOUT="$installer" packaging/windows/installer.nsi
echo "package-windows: $out/AxonOps.Workbench-$VERSION-win-$name_arch.exe"
