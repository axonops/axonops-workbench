#!/usr/bin/env bash
# Builds frontend/dist: a copy of the renderer plus the pinned libraries the
# probe page needs. The originals are only read, never modified.
set -euo pipefail

here=$(cd "$(dirname "$0")/.." && pwd)
repo=$(cd "$here/../.." && pwd)
out="$here/frontend/dist"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

rm -rf "$out"
mkdir -p "$out/vendor"
cp -R "$repo/renderer" "$out/renderer"

# name|npm spec|vendor dir. Versions match the ranges in the root package.json.
libs=(
  "monaco-editor|monaco-editor@0.55.1|monaco-editor"
  "@xterm/xterm|@xterm/xterm@5.5.0|xterm"
  "@xterm/addon-fit|@xterm/addon-fit@0.10.0|addon-fit"
  "@xterm/addon-canvas|@xterm/addon-canvas@0.7.0|addon-canvas"
  "tabulator-tables|tabulator-tables@6.3.1|tabulator"
)

for entry in "${libs[@]}"; do
  IFS='|' read -r name spec dir <<<"$entry"
  dest="$out/vendor/$dir"
  mkdir -p "$dest"
  if [ -d "$repo/node_modules/$name" ]; then
    cp -R "$repo/node_modules/$name/." "$dest/"
  else
    (cd "$tmp" && npm pack --silent "$spec" >/dev/null)
    tgz=$(ls "$tmp"/*.tgz | head -n1)
    tar -xzf "$tgz" -C "$dest" --strip-components=1
    rm -f "$tgz"
  fi
done
echo "prepared $out"
