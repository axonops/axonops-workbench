#!/usr/bin/env bash
# Joins dist/workbench-darwin-arm64 and dist/workbench-darwin-amd64 into
# dist/workbench-darwin-universal (a lipo of the two binaries, the arm64
# folder's data and records). Needs macOS (lipo).
#
# usage: scripts/lipo-macos.sh <dist-dir>
set -euo pipefail

dist=${1:?usage: lipo-macos.sh <dist-dir>}
arm=$dist/workbench-darwin-arm64
amd=$dist/workbench-darwin-amd64
for d in "$arm" "$amd"; do
  [ -f "$d/workbench" ] || { echo "lipo-macos: $d/workbench missing: build both architectures first" >&2; exit 1; }
done
command -v lipo >/dev/null 2>&1 || { echo "lipo-macos: lipo not found; this runs on macOS" >&2; exit 1; }

uni=$dist/workbench-darwin-universal
rm -rf "$uni"; mkdir -p "$uni/data"
lipo -create -output "$uni/workbench" "$arm/workbench" "$amd/workbench"
cp "$arm/data/credits.db" "$uni/data/credits.db"
cat "$arm/go-modules.txt" "$amd/go-modules.txt" > "$uni/go-modules.txt"
{ echo "--- arm64"; cat "$arm/BUILD-INFO.txt"; echo "--- amd64"; cat "$amd/BUILD-INFO.txt"; } > "$uni/BUILD-INFO.txt"
lipo -archs "$uni/workbench"
(cd "$uni" && shasum -a 256 workbench data/credits.db go-modules.txt BUILD-INFO.txt > SHA256SUMS)
echo "lipo-macos: $uni"
