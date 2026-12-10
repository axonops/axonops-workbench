#!/usr/bin/env bash
# Runs the probe under Xvfb, then stores results JSON, a screenshot and a
# memory sample in evidence/. Usage: scripts/run-linux-evidence.sh [page] [name]
# page defaults to /probe.html; use /renderer/views/index.html for the
# unmodified renderer. Extra env: SPIKE_BIN (prebuilt binary), SPIKE_ARGS.
set -euo pipefail

here=$(cd "$(dirname "$0")/.." && pwd)
cd "$here"
page=${1:-/probe.html}
name=${2:-probe}
mkdir -p evidence

[ -d frontend/dist ] || scripts/prepare-frontend.sh
bin=${SPIKE_BIN:-$here/spike}
[ -x "$bin" ] || go build -tags gtk3 -o "$bin" .

export bin page name here
# Xvfb has no GPU, so force software rendering. Test-only settings.
export WEBKIT_DISABLE_COMPOSITING_MODE=1 LIBGL_ALWAYS_SOFTWARE=1

timeout 120 xvfb-run -a -s "-screen 0 1280x900x24" bash -c '
  set -u
  "$bin" --page "$page" --results "evidence/$name-results.json" --timeout 90s --hold 12s ${SPIKE_ARGS:-} \
    >"evidence/$name-stdout.log" 2>&1 &
  pid=$!
  for _ in $(seq 1 60); do [ -s "evidence/$name-results.json" ] && break; sleep 0.5; done
  sleep 3
  import -window root "evidence/$name.png" || echo "screenshot failed" >&2
  # Sum RSS over the whole process tree (WebKit runs in child processes).
  tree() { echo "$1"; for c in $(pgrep -P "$1"); do tree "$c"; done; }
  total=0
  for p in $(tree "$pid"); do
    kb=$(awk "/^VmRSS/{print \$2}" "/proc/$p/status" 2>/dev/null || echo 0)
    echo "$p $(tr "\0" " " < /proc/$p/cmdline | cut -c1-80) rss_kb=${kb:-0}"
    total=$((total + ${kb:-0}))
  done > "evidence/$name-memory.txt"
  echo "total_rss_kb=$total (sum over tree; shared pages double counted)" >> "evidence/$name-memory.txt"
  wait "$pid" || echo "spike exit $?" >> "evidence/$name-stdout.log"
'
echo "results: evidence/$name-results.json"
