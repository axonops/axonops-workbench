#!/usr/bin/env bash
# Xvfb smoke probe for the Wails shell: launches the real binary (built with
# -tags 'dev probe'), lets it open the intro and main windows on a virtual
# display, and checks first paint plus a few channels end to end.
#
# usage: scripts/smoke-probe.sh <out-dir>
#   <out-dir> receives one folder per scenario with results.json,
#   screenshot.png, stdout.log and the scratch HOME and data folder. Keep it
#   outside the source tree.
# scenarios (all run unless SCENARIOS is set, e.g. SCENARIOS="normal"):
#   normal   shipped config: notice acknowledged, logging off
#   logging  logging on: the renderer's own logging:init and logging:add are used
#   fresh    notice not acknowledged: the probe ticks the box in the intro
#   firstrun no config file at all: the app writes it (mode 600, logging off),
#            then as fresh
#   upgrade  a config file of an earlier release (fewer keys, a comment, user
#            values): the app adds the missing keys with their defaults and
#            keeps the rest, mode 600
#   storage-write, storage-read
#            two runs in a row on the same folders (select both): the first
#            writes localStorage keys, the second reads them back, so state the
#            page keeps survives a restart. Not part of the default list: run
#            SCENARIOS="storage-write storage-read".
#   webview  a loopback page stands in for the AxonOps dashboard: it is put in a
#            sandboxed frame and opened in a web window, and what it can reach is checked
# env: PROBE_BIN (a prebuilt binary), PROBE_NODE_MODULES (an installed
#   node_modules), PROBE_ARGS (extra flags)
#
# Everything the app writes (config, logs, blobs, keychain) goes to <out-dir>:
# the probe binary uses an in-memory keychain, the dev root is a scratch
# folder, and HOME and XDG_* are redirected.
set -euo pipefail

out=${1:?usage: smoke-probe.sh <out-dir>}
here=$(cd "$(dirname "$0")/.." && pwd)
repo=$(cd "$here/.." && pwd)
mkdir -p "$out"
out=$(cd "$out" && pwd)
case "$out" in "$repo"|"$repo"/*) echo "out-dir must be outside the repository" >&2; exit 2;; esac

# The renderer is served from a folder of links to the source tree, with the
# npm packages beside it. The repository's node_modules is used when it is
# installed; otherwise the packages are installed (scripts off) into <out-dir>.
nm=${PROBE_NODE_MODULES:-}
if [ -z "$nm" ]; then
  if [ -n "$(ls -A "$repo/node_modules" 2>/dev/null)" ]; then
    nm=$repo/node_modules
  else
    if [ ! -d "$out/nm/node_modules" ]; then
      mkdir -p "$out/nm"
      cp "$repo/package.json" "$repo/package-lock.json" "$out/nm/"
      (cd "$out/nm" && npm ci --ignore-scripts --no-audit --no-fund >"$out/npm.log" 2>&1)
    fi
    nm=$out/nm/node_modules
  fi
fi

# The page bundles are embedded in the binary: build them first when esbuild
# is installed, so the probe runs the pages as the Go build ships them. Without
# esbuild the pages keep the node-compat loader.
bin=${PROBE_BIN:-$out/workbench-probe}
if [ ! -x "$bin" ]; then
  if [ -d "$nm/esbuild" ] || [ -n "${BUNDLE_NODE_MODULES:-}" ]; then
    node "$repo/tools/bundle/build.mjs" --node-modules "${BUNDLE_NODE_MODULES:-$nm}"
  else
    echo "esbuild not installed: probing without the page bundles" >&2
  fi
  (cd "$here" && go build -tags 'gtk3 dev probe' -o "$bin" ./cmd/workbench)
fi

run_scenario() {
  # storage-write and storage-read are two runs on the same folders: the
  # second one starts without clearing what the first left, and reads it.
  local name=$1 dir="$out/${1%%-*}" probe=$1
  if [ "$name" = storage-read ]; then
    rm -f "$dir/results.json" "$dir/stdout.log" "$dir/screenshot.png"
  else
    rm -rf "$dir"
  fi
  mkdir -p "$dir/home" "$dir/root/config" "$dir/assets"
  for d in renderer custom_modules localization package.json; do ln -sfn "$repo/$d" "$dir/assets/$d"; done
  ln -sfn "$nm" "$dir/assets/node_modules"

  # Start from the shipped config, in which the licence notice is acknowledged.
  cp "$repo/config/app-config.cfg" "$dir/root/config/app-config.cfg"
  case "$name" in
    logging) sed -i 's/^loggingEnabled=.*/loggingEnabled=true/' "$dir/root/config/app-config.cfg" ;;
    fresh) sed -i 's/^cassandraCopyrightAcknowledged=.*/cassandraCopyrightAcknowledged=false/' "$dir/root/config/app-config.cfg" ;;
    firstrun) rm -f "$dir/root/config/app-config.cfg"; probe=fresh ;;
    upgrade)
      printf '%s\n' '# kept by the user' '[security]' 'loggingEnabled=false' 'cassandraCopyrightAcknowledged=true' '' '[ui]' 'theme=dark' 'language=en' >"$dir/root/config/app-config.cfg"
      chmod 644 "$dir/root/config/app-config.cfg"
      probe=normal ;;
  esac

  export HOME="$dir/home" XDG_CONFIG_HOME="$dir/home/.config" XDG_DATA_HOME="$dir/home/.local/share" XDG_CACHE_HOME="$dir/home/.cache"
  export AXONOPS_WORKBENCH_ROOT="$dir/root" AXONOPS_WORKBENCH_ASSETS="$dir/assets"
  # Xvfb has no GPU. Test-only settings.
  export WEBKIT_DISABLE_COMPOSITING_MODE=1 LIBGL_ALWAYS_SOFTWARE=1
  export bin dir name probe PROBE_ARGS="${PROBE_ARGS:-}"

  local status=0
  # The single-instance lock needs a session bus, which a bare Xvfb lacks.
  timeout 360 xvfb-run -a -s "-screen 0 1280x900x24" dbus-run-session -- bash -c '
    "$bin" --probe-scenario "$probe" --probe-results "$dir/results.json" --probe-timeout 240s --probe-hold 3s $PROBE_ARGS >"$dir/stdout.log" 2>&1 &
    pid=$!
    for _ in $(seq 1 540); do
      [ -s "$dir/results.json" ] && break
      kill -0 "$pid" 2>/dev/null || break
      sleep 0.5
    done
    sleep 1
    import -window root "$dir/screenshot.png" 2>/dev/null || echo "screenshot failed" >&2
    st=0
    wait "$pid" || st=$?
    echo "exit=$st" >>"$dir/stdout.log"
    exit "$st"
  ' || status=$?

  if [ "$name" = firstrun ]; then
    local cfg="$dir/root/config/app-config.cfg"
    if [ "$(stat -c %a "$cfg" 2>/dev/null)" != 600 ] || ! grep -q '^loggingEnabled=false' "$cfg" || ! grep -q '^cassandraCopyrightAcknowledged=true' "$cfg"; then
      echo "FAIL firstrun: the seeded config is not mode 600, logging off, notice acknowledged by the probe" >&2
      status=1
    fi
  fi

  if [ "$name" = upgrade ]; then
    local cfg="$dir/root/config/app-config.cfg"
    if [ "$(stat -c %a "$cfg" 2>/dev/null)" != 600 ] || [ "$(head -n 1 "$cfg")" != "# kept by the user" ] ||
       ! grep -q '^theme=dark' "$cfg" || ! grep -q '^previewBlob=true' "$cfg" || ! grep -q '^checkForUpdates=true' "$cfg" ||
       ! grep -q '^\[containersManagementToolsPaths\]' "$cfg" || [ "$(grep -c '^\[ui\]' "$cfg")" != 1 ]; then
      echo "FAIL upgrade: the config was not completed with its comment, values and mode 600 kept" >&2
      status=1
    fi
  fi

  echo "== scenario: $name"
  if [ -s "$dir/results.json" ]; then
    python3 -I - "$dir/results.json" <<'PY'
import json, sys
r = json.load(open(sys.argv[1]))
for c in r["checks"]:
    if c["status"] != "pass":
        print("%-5s %s %s" % (c["status"].upper(), c["name"], c.get("detail", "")[:160]))
print("%d checks, result: %s" % (len(r["checks"]), r["result"]))
PY
  else
    echo "no results file; see $dir/stdout.log" >&2
    status=1
  fi
  return "$status"
}

overall=0
for s in ${SCENARIOS:-normal logging fresh firstrun upgrade webview}; do
  run_scenario "$s" || overall=1
done
exit "$overall"
