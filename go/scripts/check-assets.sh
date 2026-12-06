#!/usr/bin/env bash
# Checks the files in a folder against packaging/assets.txt: every required
# name is there, and nothing else is (a renamed file would be missed by the
# update dialog, which picks downloads by looking for the platform and the
# architecture in the file name).
#
# usage: scripts/check-assets.sh <dir> <version> [manifest]
set -euo pipefail

dir=${1:?usage: check-assets.sh <dir> <version> [manifest]}
version=${2:?usage: check-assets.sh <dir> <version> [manifest]}
version=${version#v}
here=$(cd "$(dirname "$0")/.." && pwd)
manifest=${3:-$here/packaging/assets.txt}

known=$(mktemp)
trap 'rm -f "$known"' EXIT
rc=0
while read -r kind name; do
  case "$kind" in ''|'#'*) continue;; esac
  name=${name//@VERSION@/$version}
  echo "$name" >> "$known"
  if [ "$kind" = required ] && [ ! -f "$dir/$name" ]; then
    echo "check-assets: missing $name" >&2; rc=1
  fi
done < "$manifest"

for f in "$dir"/*; do
  [ -e "$f" ] || continue
  if ! grep -Fxq -- "$(basename "$f")" "$known"; then
    echo "check-assets: unexpected file $(basename "$f")" >&2; rc=1
  fi
done
[ "$rc" = 0 ] && echo "check-assets: $(grep -c . "$known") names known, folder matches"
exit $rc
