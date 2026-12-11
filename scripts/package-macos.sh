#!/usr/bin/env bash
# Makes AxonOps Workbench.app, a zip, a dmg and a pkg from a macOS release
# build, and signs and notarises them when the credentials are in the
# environment. Needs macOS (codesign, ditto, hdiutil, productbuild, xcrun).
#
# usage: scripts/package-macos.sh <release-dir> <out-dir>
#   <release-dir> is dist/workbench-darwin-<arch> from `make release`.
# env:   VERSION (default: version in package.json)
#   Signing, all optional; without APPLE_SIGNING_IDENTITY the outputs are unsigned:
#     APPLE_SIGNING_IDENTITY     "Developer ID Application: ..." in the keychain
#     APPLE_INSTALLER_IDENTITY   "Developer ID Installer: ..." (pkg; skipped if unset)
#     APPLE_ID, APPLE_APP_SPECIFIC_PASSWORD, APPLE_TEAM_ID   notarytool (skipped if unset)
# Names follow the Electron release (electron-builder "${os}-${arch}"):
# AxonOps.Workbench-<ver>-mac-arm64.{zip,dmg,pkg}. Apple silicon only.
# Like package.json: hardened runtime, resources/entitlements.mac.plist, the
# provisioning profile, notarisation and stapling of the app (so the zip and
# the dmg carry a stapled app), a pkg that installs into /Applications. The pkg
# is always made; without APPLE_INSTALLER_IDENTITY it is unsigned. Beyond
# Electron (dmg.sign is false there), the dmg is also signed, notarised and
# stapled when the app is.
set -euo pipefail

rel=${1:?usage: package-macos.sh <release-dir> <out-dir>}
out=${2:?usage: package-macos.sh <release-dir> <out-dir>}
here=$(cd "$(dirname "$0")/.." && pwd)
cd "$here"

case "$(basename "$rel")" in
  workbench-darwin-arm64) arch=arm64; want_arch=arm64;;
  *) echo "package-macos: $rel is not a workbench-darwin-arm64 release folder (Intel Macs are not supported)" >&2; exit 1;;
esac
for f in workbench data/credits.db LICENSE NOTICE THIRD-PARTY-NOTICES.txt; do
  [ -f "$rel/$f" ] || { echo "package-macos: $rel/$f missing: run make release" >&2; exit 1; }
done
for tool in ditto hdiutil codesign xcrun lipo productbuild; do
  command -v "$tool" >/dev/null 2>&1 || { echo "package-macos: $tool not found; this runs on macOS" >&2; exit 1; }
done

[ "$(lipo -archs "$rel/workbench")" = "$want_arch" ] || {
  echo "package-macos: $rel/workbench is $(lipo -archs "$rel/workbench"), not $want_arch" >&2; exit 1; }

VERSION=${VERSION:-$(sed -n 's/^[[:space:]]*"version":[[:space:]]*"\([^"]*\)".*/\1/p' package.json | head -n 1)}
VERSION=${VERSION#v}
# CFBundleVersion takes up to three numbers; the tag may carry a suffix.
numeric=${VERSION%%-*}
[[ "$numeric" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "package-macos: version $VERSION is not x.y.z[-suffix]" >&2; exit 1; }

mkdir -p "$out"
out=$(cd "$out" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

app="$work/AxonOps Workbench.app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources/data"
cp "$rel/workbench" "$app/Contents/MacOS/workbench"
chmod 755 "$app/Contents/MacOS/workbench"
cp "$rel/data/credits.db" "$app/Contents/Resources/data/credits.db"
cp "$rel/LICENSE" "$rel/NOTICE" "$rel/THIRD-PARTY-NOTICES.txt" "$app/Contents/Resources/"
cp "$here/renderer/assets/images/axonops-icon-512x512.icns" "$app/Contents/Resources/"
sed "s/@VERSION@/$numeric/g" packaging/macos/Info.plist > "$app/Contents/Info.plist"
printf 'APPL????' > "$app/Contents/PkgInfo"

notarising=
if [ -n "${APPLE_ID:-}" ] && [ -n "${APPLE_APP_SPECIFIC_PASSWORD:-}" ] && [ -n "${APPLE_TEAM_ID:-}" ]; then notarising=1; fi

notarise() { # file to submit
  [ -n "$notarising" ] || return 0
  xcrun notarytool submit "$1" --apple-id "$APPLE_ID" --team-id "$APPLE_TEAM_ID" \
    --password "$APPLE_APP_SPECIFIC_PASSWORD" --wait
}

signed=
if [ -n "${APPLE_SIGNING_IDENTITY:-}" ]; then
  signed=1
  # The keychain access group entitlement needs the provisioning profile.
  cp "$here/resources/workbenchcassandra.provisionprofile" "$app/Contents/embedded.provisionprofile"
  codesign --force --options runtime --timestamp --entitlements "$here/resources/entitlements.mac.plist" \
    --sign "$APPLE_SIGNING_IDENTITY" "$app"
  codesign --verify --deep --strict --verbose=2 "$app"
else
  echo "package-macos: APPLE_SIGNING_IDENTITY not set: building unsigned" >&2
fi

base="AxonOps.Workbench-$VERSION-mac-$arch"
if [ -n "$signed" ] && [ -n "$notarising" ]; then
  ditto -c -k --keepParent "$app" "$work/notarise.zip"
  notarise "$work/notarise.zip"
  xcrun stapler staple "$app"
fi
ditto -c -k --keepParent "$app" "$out/$base.zip"

# dmg: the app and a link to /Applications, titled like electron-builder's
# default ("<product> <version>").
dmgsrc="$work/dmg"
mkdir -p "$dmgsrc"
cp -R "$app" "$dmgsrc/"
ln -s /Applications "$dmgsrc/Applications"
# hdiutil sizes the image from the folder and can come out too small ("No space
# left on device" with the disk far from full), so give it room; UDZO
# compresses the free space away.
dmgmb=$(( $(du -sm "$dmgsrc" | cut -f1) * 3 / 2 + 50 ))
hdiutil create -volname "AxonOps Workbench $VERSION" -srcfolder "$dmgsrc" -fs HFS+ -size "${dmgmb}m" \
  -ov -format UDZO "$out/$base.dmg" || { df -h "$work" "$out" >&2; exit 1; }
if [ -n "$signed" ]; then
  codesign --force --timestamp --sign "$APPLE_SIGNING_IDENTITY" "$out/$base.dmg"
  notarise "$out/$base.dmg"
  if [ -n "$notarising" ]; then xcrun stapler staple "$out/$base.dmg"; fi
fi

# pkg: installs the app into /Applications. Signed with the installer
# identity when there is one, then notarised like the app.
if [ -n "${APPLE_INSTALLER_IDENTITY:-}" ]; then
  productbuild --component "$app" /Applications --sign "$APPLE_INSTALLER_IDENTITY" "$out/$base.pkg"
  notarise "$out/$base.pkg"
  if [ -n "$notarising" ]; then xcrun stapler staple "$out/$base.pkg"; fi
else
  echo "package-macos: APPLE_INSTALLER_IDENTITY not set: building an unsigned pkg" >&2
  productbuild --component "$app" /Applications "$out/$base.pkg"
fi

cd "$out"
for f in "$base".*; do
  case "$f" in *.sha256sum) continue;; esac
  shasum -a 256 "$f" > "$f.sha256sum"
done
ls -l "$out"
