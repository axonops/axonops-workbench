#!/usr/bin/env bash
# Makes the NSIS installer and the MSI of a Windows release build.
#
# usage: scripts/package-windows.sh <release-dir> <out-dir>
#   <release-dir> is dist/workbench-windows-<arch> from `make release`.
# env:   VERSION (default: version in package.json), MAKENSIS (default makensis),
#        CANDLE and LIGHT (WiX 3; default: on PATH, else under $WIX/bin),
#        SIGN_CMD (a command that signs the file it is given, e.g. scripts/azsign.cmd; used for the
#        uninstaller inside the NSIS installer),
#        REQUIRE_MSI=1 (fail when WiX is missing; without it the MSI is skipped with a warning).
# Signing is not done here: the release workflow signs both files afterwards.
# The MSI is built for amd64 only (WiX 3 has no arm64), as the Electron one was.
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
for f in workbench.exe data/credits.db LICENSE NOTICE THIRD-PARTY-NOTICES.txt; do
  [ -f "$rel/$f" ] || { echo "package-windows: $rel/$f missing: run make release" >&2; exit 1; }
done

# The icon, version and manifest are linked in by release.sh; refuse an exe without them.
${GO:-go} run ./tools/winres -check "$rel/workbench.exe" || { echo "package-windows: $rel/workbench.exe has no icon, version or manifest: rebuild with make release" >&2; exit 1; }

VERSION=${VERSION:-$(sed -n 's/^[[:space:]]*"version":[[:space:]]*"\([^"]*\)".*/\1/p' package.json | head -n 1)}
VERSION=${VERSION#v}
# NSIS wants x.y.z numbers for the version resource; the tag may carry a suffix.
numeric=${VERSION%%-*}
[[ "$numeric" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "package-windows: version $VERSION is not x.y.z[-suffix]" >&2; exit 1; }

mkdir -p "$out"
out=$(cd "$out" && pwd)
installer="$out/AxonOps.Workbench-$VERSION-win-$name_arch.exe"
srcdir=$(cd "$rel" && pwd)
if [ "$(uname -o 2>/dev/null)" = Msys ]; then srcdir=$(cygpath -w "$srcdir"); installer=$(cygpath -w "$installer"); fi

signdef=()
if [ -n "${SIGN_CMD:-}" ]; then signdef=("-DSIGN_CMD=$SIGN_CMD"); fi
"${MAKENSIS:-makensis}" -V2 "${signdef[@]}" -DVERSION="$numeric" -DARCH="$arch" -DSRC="$srcdir" -DOUT="$installer" packaging/windows/installer.nsi
echo "package-windows: $out/AxonOps.Workbench-$VERSION-win-$name_arch.exe"

wixtool() { # name, override
  if [ -n "$2" ]; then echo "$2"; return; fi
  if command -v "$1" >/dev/null 2>&1; then echo "$1"; return; fi
  if [ -n "${WIX:-}" ] && [ -f "$WIX/bin/$1.exe" ]; then echo "$WIX/bin/$1.exe"; return; fi
}
candle=$(wixtool candle "${CANDLE:-}")
light=$(wixtool light "${LIGHT:-}")
if [ "$arch" != amd64 ]; then
  echo "package-windows: no MSI for $arch (WiX 3 builds x64 and x86 only)" >&2
elif [ -z "$candle" ] || [ -z "$light" ]; then
  if [ "${REQUIRE_MSI:-0}" = 1 ]; then echo "package-windows: WiX (candle, light) not found and REQUIRE_MSI=1" >&2; exit 1; fi
  echo "package-windows: WARNING WiX not found: no MSI" >&2
else
  msi="$out/AxonOps.Workbench-$VERSION-win-$name_arch.msi"
  ico=$here/renderer/assets/images/axonops-icon-256x256.ico
  obj=$(mktemp -d)
  trap 'rm -rf "$obj"' EXIT
  if [ "$(uname -o 2>/dev/null)" = Msys ]; then ico=$(cygpath -w "$ico"); msi=$(cygpath -w "$msi"); objw=$(cygpath -w "$obj"); else objw=$obj; fi
  "$candle" -nologo -arch x64 -dSRC="$srcdir" -dICON="$ico" -dVERSION="$numeric.0" -out "$objw\\" packaging/windows/installer.wxs
  # -sval: skip the ICE checks (they need the Windows Installer service); -sw1076: same-version upgrades.
  "$light" -nologo -sval -sw1076 -spdb -out "$msi" "$objw\\installer.wixobj"
  echo "package-windows: $out/AxonOps.Workbench-$VERSION-win-$name_arch.msi"
fi
