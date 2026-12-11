#!/usr/bin/env bash
# Starts a single Cassandra node from the binary tarball on a Windows runner,
# for the e2e tests: GitHub's Windows runners cannot run Linux containers.
# Cassandra 4.0 and later have no Windows launcher (and no official Windows
# support), so this builds the java command bin/cassandra would run, with
# Windows classpath separators. It runs from Git Bash.
#
# usage: start-windows.sh <cassandra-home> <log-file>
# env:   JAVA_HOME (a JDK 17), CASSANDRA_HEAP (default 1G)
# Waits until the CQL port (9042) accepts connections, or fails after 240s
# with the end of the log.
set -euo pipefail

home=${1:?usage: start-windows.sh <cassandra-home> <log-file>}
log=${2:?usage: start-windows.sh <cassandra-home> <log-file>}
: "${JAVA_HOME:?JAVA_HOME must name a JDK 17}"
heap=${CASSANDRA_HEAP:-1G}

# Git Bash has cygpath; elsewhere (a local check on Linux or macOS) the paths
# and the classpath separator are the Unix ones.
if command -v cygpath >/dev/null 2>&1; then
  win() { cygpath -w "$1"; }
  sep=';' wild='\*'
  java="$(cygpath -u "$JAVA_HOME")/bin/java"
else
  win() { printf '%s' "$1"; }
  sep=':' wild='/*'
  java="$JAVA_HOME/bin/java"
fi

conf="$home/conf"
mkdir -p "$home/data" "$home/logs"

# mmap keeps files open on Windows, which then cannot be deleted or renamed.
if ! grep -q '^disk_access_mode:' "$conf/cassandra.yaml"; then
  printf '\ndisk_access_mode: standard\n' >>"$conf/cassandra.yaml"
fi

opts=()
while IFS= read -r line; do
  line=${line%$'\r'}
  case "$line" in
    # Touches every page of the heap at start-up: slow, and not needed here.
    -XX:+AlwaysPreTouch) ;;
    # "--add-exports a=b" is two arguments, as bin/cassandra's word splitting makes it.
    -*) read -ra words <<<"$line"; opts+=("${words[@]}") ;;
  esac
done < <(cat "$conf/jvm-server.options" "$conf/jvm17-server.options")

jamm=$(ls "$home"/lib/jamm-*.jar | head -n 1)
opts+=(
  "-Xms$heap" "-Xmx$heap"
  "-XX:CompileCommandFile=$(win "$conf/hotspot_compiler")"
  "-javaagent:$(win "$jamm")"
  "-Dcassandra.jmx.local.port=7199"
  "-Dlogback.configurationFile=logback.xml"
  "-Dcassandra.logdir=$(win "$home/logs")"
  "-Dcassandra.storagedir=$(win "$home/data")"
  "-Dcassandra-foreground=yes"
)

cp="$(win "$conf")$sep$(win "$home/lib")$wild"

# Cassandra 5.0 has no Windows native layer: it loads the Linux one, which
# needs a C library called "c" through JNA, and refuses to start without it
# (a startup check that cannot be turned off). The Windows C runtime under
# that name satisfies the load; the calls it lacks (mlockall, fadvise) are
# optional, and Cassandra carries on without them.
if command -v cygpath >/dev/null 2>&1; then
  mkdir -p "$home/jna"
  cp "$(cygpath -u "${SYSTEMROOT:-C:\Windows}")/System32/msvcrt.dll" "$home/jna/c.dll"
  opts+=("-Djna.library.path=$(win "$home/jna")")
fi

cd "$home"
nohup "$java" "${opts[@]}" -cp "$cp" org.apache.cassandra.service.CassandraDaemon >"$log" 2>&1 &
pid=$!
echo "cassandra: pid $pid, log $log"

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
