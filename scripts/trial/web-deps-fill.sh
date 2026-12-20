#!/usr/bin/env bash
# Filling in dependencies across two throwaway installations, in a browser:
# one without a network, whose builds miss things, and one that reaches a set
# of fake repositories (web-deps-fill-upstream.py). The list goes from the first
# to the second, the package that the fill makes goes back, and is imported.
#
# The second proxy runs in a container named claude-deps-online-<port-base>
# (alpine, with the proxy of this checkout built for Linux): a proxy never takes
# a repository at its own machine's addresses, so the fake repositories, on
# this machine, are reached as host.docker.internal. Nothing of the live
# installation is used; all of it is stopped and removed when the walk ends.
#
# Usage: web-deps-fill.sh <port-base> <workdir>
#   the first installation uses port-base+1 … +4, the second port-base+21 … +26
set -euo pipefail
BASE="${1:?usage: web-deps-fill.sh <port-base> <workdir>}"
WORK="${2:?usage: web-deps-fill.sh <port-base> <workdir>}"
HERE="$(cd "$(dirname "$0")" && pwd)"
POGO="$(cd "$HERE/../.." && pwd)"
OFF="$BASE" ON=$((BASE + 20))
OFF_BUILDS=$((BASE + 4)) ON_BUILDS=$((ON + 4)) ON_ADMIN=$((ON + 5)) UPSTREAM=$((ON + 6))
CONTAINER="claude-deps-online-$BASE"
# Real paths: the app refuses folders of its controls that are reached through a link.
mkdir -p "$WORK"; WORK="$(cd "$WORK" && pwd -P)"
SOCKETS="$(cd "$(mktemp -d /tmp/pgd.XXXXXX)" && pwd -P)"
# The proxies' tokens are in folders of their own: the app hides those from
# commands, and they must not hold a workspace.
rm -rf "$WORK/offline" "$WORK/online" "$WORK/online-deps" "$WORK/project" "$WORK/handoff" "$WORK/shots" "$WORK/bin"
mkdir -p "$WORK/offline" "$WORK/online" "$WORK/online-deps" "$WORK/bin" "$WORK/handoff"

echo "building the dependency proxy, for here and for Linux…"
(cd "$POGO" && go build -o "$WORK/bin/pogo-web-deps-here" ./cmd/pogo-web-deps)
(cd "$POGO" && CGO_ENABLED=0 GOOS=linux GOARCH="$(docker version --format '{{.Server.Arch}}')" go build -o "$WORK/bin/pogo-web-deps" ./cmd/pogo-web-deps)

python3 -I "$HERE/web-deps-fill-upstream.py" "$UPSTREAM" "$WORK/project" "http://host.docker.internal:$UPSTREAM" >"$WORK/upstream.log" 2>&1 &
UPSTREAM_PID=$!
nohup "$WORK/bin/pogo-web-deps-here" -listen "127.0.0.1:$OFF_BUILDS" -admin-listen "unix:$SOCKETS/a.sock" -admin-token-file "$SOCKETS/token" \
  -state-dir "$WORK/offline/state" -cache-mib 256 >"$WORK/offline/deps.log" 2>&1 </dev/null &
OFF_PID=$!
cleanup() {
  kill "$UPSTREAM_PID" "$OFF_PID" 2>/dev/null || true
  docker rm -f "$CONTAINER" >/dev/null 2>&1 || true
  "$HERE/down.sh" "$OFF" >/dev/null 2>&1 || true
  "$HERE/down.sh" "$ON" >/dev/null 2>&1 || true
  rm -rf "$SOCKETS"
}
trap cleanup EXIT
docker rm -f "$CONTAINER" >/dev/null 2>&1 || true
docker run -d --rm --name "$CONTAINER" -v "$WORK/bin:/opt/deps:ro" -v "$WORK/online-deps:/state" \
  -p "127.0.0.1:$ON_BUILDS:8090" -p "127.0.0.1:$ON_ADMIN:8091" alpine:latest \
  sh -c 'exec /opt/deps/pogo-web-deps -listen 0.0.0.0:8090 -admin-listen "$(hostname -i):8091" -admin-token-file /state/token -state-dir /state/data -cache-mib 512' >/dev/null
for _ in $(seq 1 80); do [ -S "$SOCKETS/a.sock" ] && [ -s "$WORK/online-deps/token" ] && nc -z 127.0.0.1 "$UPSTREAM" 2>/dev/null && break; sleep 0.25; done

# Both are account-mode instances (settings are an account-mode page). Their
# runner and gateway are named but not there: the walk answers for them.
start() { # base, work, deps address, token file
  POGO_WEB_SERVICE_ENABLED=1 POGO_WEB_SERVICE_ROOT="$2/ws-root" POGO_WEB_SERVICE_INSTALLATION=trial \
    POGO_WEB_SERVICE_RUNNER_URL=http://127.0.0.1:9 POGO_WEB_SERVICE_RUNNER_TOKEN=trial-runner-token-not-a-real-one \
    POGO_WEB_SERVICE_GATEWAY_SOCKET="$SOCKETS/gateway-$1.sock" POGO_WEB_SERVICE_DEPS_URL="$3" POGO_WEB_SERVICE_DEPS_TOKEN_FILE="$4" \
    "$HERE/up.sh" "$1" "$2/trial" --accounts alice >"$2/up.log" 2>&1 || { tail -20 "$2/up.log" >&2; exit 1; }
}
echo "starting the installation without a network…"
start "$OFF" "$WORK/offline" "unix:$SOCKETS/a.sock" "$SOCKETS/token"
echo "starting the one that reaches the repositories…"
start "$ON" "$WORK/online" "http://127.0.0.1:$ON_ADMIN" "$WORK/online-deps/token"

node "$HERE/web-deps-fill.cjs" "$OFF" "$WORK/offline/trial" "$ON" "$WORK/online/trial" "$WORK/project" "$WORK/handoff" "$WORK/shots" \
  "http://127.0.0.1:$OFF_BUILDS" "http://host.docker.internal:$UPSTREAM"
