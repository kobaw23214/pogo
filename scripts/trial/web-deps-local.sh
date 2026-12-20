#!/usr/bin/env bash
# The dependency settings as boards 62–64 have them, walked in a browser on a
# throwaway trial instance whose proxy is built from this checkout: the three
# cards, an import in three steps with files that differ compared one by one,
# local repositories (Maven's, Go's, folders of Python packages), refusals and
# what to do about them, filling in from a list of misses that says its
# machine, and the states of a proxy that does not answer or is older, at
# desktop and phone width (web-deps-local.cjs). No Docker, no network, nothing
# of the live instance. Stops what it started when it ends.
# Usage: web-deps-local.sh <port-base> <workdir>   (uses port-base+1 … +4)
set -euo pipefail
BASE="${1:?usage: web-deps-local.sh <port-base> <workdir>}"
WORK="${2:?usage: web-deps-local.sh <port-base> <workdir>}"
HERE="$(cd "$(dirname "$0")" && pwd)"
POGO="$(cd "$HERE/../.." && pwd)"
DEPS_PORT=$((BASE + 4))
# Real paths: the app refuses folders of its controls that are reached through a
# symbolic link, as /tmp is on macOS.
mkdir -p "$WORK"; WORK="$(cd "$WORK" && pwd -P)"
# A socket's path must be short.
SOCKETS="$(cd "$(mktemp -d /tmp/pgd.XXXXXX)" && pwd -P)"

echo "building the dependency proxy…"
(cd "$POGO" && go build -o "$WORK/pogo-web-deps" ./cmd/pogo-web-deps)
rm -rf "$WORK/deps-state" "$WORK/shots" "$WORK/archives"; mkdir -p "$WORK/deps-state" "$WORK/archives"
python3 -I "$HERE/web-deps-local-archives.py" "$WORK/archives" >/dev/null
nohup "$WORK/pogo-web-deps" -listen "127.0.0.1:$DEPS_PORT" -admin-listen "unix:$SOCKETS/a.sock" -admin-token-file "$SOCKETS/token" \
  -state-dir "$WORK/deps-state" -cache-mib 64 >"$WORK/deps.log" 2>&1 </dev/null &
DEPS_PID=$!
trap 'kill "$DEPS_PID" 2>/dev/null || true; "$HERE/down.sh" "$BASE" >/dev/null 2>&1 || true; rm -rf "$SOCKETS"' EXIT
for _ in $(seq 1 40); do [ -S "$SOCKETS/a.sock" ] && break; sleep 0.25; done

# Settings are an account-mode page. The runner and the gateway are named but
# not there: their answers are the walk's own. These are test values only.
echo "starting the trial instance (up.sh)…"
POGO_WEB_SERVICE_ENABLED=1 POGO_WEB_SERVICE_ROOT="$WORK/ws-root" POGO_WEB_SERVICE_INSTALLATION=trial \
  POGO_WEB_SERVICE_RUNNER_URL=http://127.0.0.1:9 POGO_WEB_SERVICE_RUNNER_TOKEN=trial-runner-token-not-a-real-one \
  POGO_WEB_SERVICE_GATEWAY_SOCKET="$SOCKETS/gateway.sock" \
  POGO_WEB_SERVICE_DEPS_URL="unix:$SOCKETS/a.sock" POGO_WEB_SERVICE_DEPS_TOKEN_FILE="$SOCKETS/token" \
  "$HERE/up.sh" "$BASE" "$WORK/trial" --accounts alice >"$WORK/up.log" 2>&1 || { tail -20 "$WORK/up.log" >&2; exit 1; }

node "$HERE/web-deps-local.cjs" "$BASE" "$WORK/trial" "$WORK/archives" "$WORK/shots" "http://127.0.0.1:$DEPS_PORT"
