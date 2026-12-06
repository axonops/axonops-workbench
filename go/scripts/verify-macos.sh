#!/usr/bin/env bash
# Checks the signed and notarised macOS packages of one architecture the way
# Gatekeeper will: code signature, hardened runtime, notarisation ticket.
# Needs macOS. Fails on the first problem.
#
# usage: scripts/verify-macos.sh <package-dir> <version> <arch>   (arch: arm64 or x64)
set -euo pipefail

dir=${1:?usage: verify-macos.sh <package-dir> <version> <arch>}
version=${2:?usage: verify-macos.sh <package-dir> <version> <arch>}
arch=${3:?usage: verify-macos.sh <package-dir> <version> <arch>}
version=${version#v}
base="$dir/AxonOps.Workbench-$version-mac-$arch"
work=$(mktemp -d)
mount=""
cleanup() { if [ -n "$mount" ]; then hdiutil detach "$mount" -quiet || true; fi; rm -rf "$work"; }
trap cleanup EXIT

check_app() { # path to the .app
  codesign --verify --deep --strict --verbose=2 "$1"
  codesign -dv "$1" 2>&1 | grep -q 'flags=.*runtime' || { echo "verify: $1 lacks the hardened runtime" >&2; exit 1; }
  codesign -d --entitlements - "$1" 2>/dev/null | grep -q keychain-access-groups || { echo "verify: $1 lacks the keychain access group entitlement" >&2; exit 1; }
  spctl -a -vv -t exec "$1"
  xcrun stapler validate "$1"
}

echo "verify: zip"
ditto -x -k "$base.zip" "$work/zip"
check_app "$work/zip/AxonOps Workbench.app"

echo "verify: dmg"
codesign --verify --strict --verbose=2 "$base.dmg"
spctl -a -vv -t open --context context:primary-signature "$base.dmg"
xcrun stapler validate "$base.dmg"
mount=$(hdiutil attach "$base.dmg" -nobrowse -readonly | sed -n 's|.*\(/Volumes/.*\)$|\1|p' | tail -n 1)
check_app "$mount/AxonOps Workbench.app"

echo "verify: pkg"
pkgutil --check-signature "$base.pkg"
spctl -a -vv -t install "$base.pkg"
xcrun stapler validate "$base.pkg"
echo "verify: $arch ok"
