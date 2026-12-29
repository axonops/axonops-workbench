#!/usr/bin/env bash
# Starts a single Cassandra node from the binary tarball on a Windows runner,
# for the e2e tests: GitHub's Windows runners cannot run Linux containers.
# It runs from Git Bash and uses the release's own Windows launcher
# (bin/cassandra.bat, which runs bin/cassandra.ps1).
#
# The release is 3.11, the last line with Windows support, with its JNA
# replaced by a newer one (see go-ci.yml). 5.0 has no Windows native layer
# and its start-up checks assume Unix paths (a path split on File.separator
# as a regex), and neither can be turned off.
#
# usage: start-windows.sh <cassandra-home> <log-file>
# env:   JAVA_HOME (a JDK 8)
# Waits until the CQL port (9042) accepts connections, or fails after 240s
# with the end of the log.
set -euo pipefail

home=${1:?usage: start-windows.sh <cassandra-home> <log-file>}
log=${2:?usage: start-windows.sh <cassandra-home> <log-file>}
: "${JAVA_HOME:?JAVA_HOME must name a JDK 8}"

export CASSANDRA_HOME
CASSANDRA_HOME=$(cygpath -w "$home")

# -f keeps it in the foreground of its own process, which runs in the
# background here; the runner is thrown away after the job. -a skips the
# launcher's check that no socket mentions Cassandra's ports, which the wait
# loop below trips with its own connection attempts to 9042.
cmd.exe //c "$(cygpath -w "$home/bin/cassandra.bat")" -f -a >"$log" 2>&1 &
pid=$!
echo "cassandra: launcher pid $pid, log $log"

for _ in $(seq 1 240); do
  if (echo >/dev/tcp/127.0.0.1/9042) 2>/dev/null; then
    echo "cassandra: CQL port open"
    exit 0
  fi
  if ! kill -0 "$pid" 2>/dev/null; then
    echo "cassandra: exited before the CQL port opened" >&2
    tail -n 60 "$log" >&2
    exit 1
  fi
  sleep 1
done
echo "cassandra: CQL port not open after 240s" >&2
tail -n 60 "$log" >&2
exit 1
