#!/usr/bin/env bash
# Starts a throwaway local Pogo with a scripted model, so real pages can be looked at
# without the live instance and without a real model.
# Usage: up.sh <port-base> <workdir> [--accounts alice,bob]
#        (uses port-base+1, +2, +3 on 127.0.0.1)
# --accounts starts the instance in account mode with these test accounts, which
# group conversations need; see accounts.cjs.
set -euo pipefail
BASE="${1:?usage: up.sh <port-base> <workdir> [--accounts name,name]}"
WORK="${2:?usage: up.sh <port-base> <workdir> [--accounts name,name]}"
ACCOUNTS=""
shift 2
while [ $# -gt 0 ]; do
  case "$1" in
    --accounts) ACCOUNTS="${2:?--accounts needs a list of names}"; shift 2 ;;
    *) echo "unknown option: $1" >&2; exit 1 ;;
  esac
done
HERE="$(cd "$(dirname "$0")" && pwd)"
POGO="$(cd "$HERE/../.." && pwd)"
UI_PORT=$((BASE + 1)); APP_PORT=$((BASE + 2)); MOCK_PORT=$((BASE + 3))

mkdir -p "$WORK"; WORK="$(cd "$WORK" && pwd)"
mkdir -p "$WORK/logs" "$WORK/home/.pogo" "$WORK/workspace"

if [ ! -e "$POGO/web/ui/node_modules" ]; then
  echo "pogo/web/ui/node_modules is missing." >&2
  echo "In a worktree, link the main checkout's copy:  ln -s <main checkout>/pogo/web/ui/node_modules $POGO/web/ui/node_modules" >&2
  exit 1
fi

"$HERE/down.sh" "$BASE" >/dev/null 2>&1 || true

echo "building the front end…"
if ! (cd "$POGO/web/ui" && npx vite build --outDir "$WORK/ui-dist" --emptyOutDir >"$WORK/logs/vite-build.log" 2>&1); then
  tail -20 "$WORK/logs/vite-build.log" >&2; exit 1
fi
echo "building the back end…"
if ! (cd "$POGO" && go build -o "$WORK/pogo-bin" . >"$WORK/logs/go-build.log" 2>&1); then
  tail -20 "$WORK/logs/go-build.log" >&2; exit 1
fi
# The fake MCP server e2e/mcp.cjs starts on its own (a server that asks the
# person something in the middle of a call). Built here, run by the case.
if ! (cd "$POGO" && go build -o "$WORK/fakemcp" ./scripts/trial/fakemcp >>"$WORK/logs/go-build.log" 2>&1); then
  tail -20 "$WORK/logs/go-build.log" >&2; exit 1
fi

# The only provider is the scripted model on this machine; no real key is involved.
# demo-small has a window small enough for automatic compaction to start after
# a few long answers (e2e's compaction case): -web compacts at nine tenths of
# the window or the window less a 16,384 reserve, whichever is lower, so
# 28,000 arms at 11,616 tokens, about 2,700 above an empty conversation's
# request. A window under about 16,400 turns automatic compaction off.
cat >"$WORK/home/.pogo/providers.json" <<JSON
{
  "default": "demo-model",
  "providers": {
    "mock": { "base_url": "http://127.0.0.1:${MOCK_PORT}/v1", "key_env": "MOCK_API_KEY", "allow_insecure_http": true }
  },
  "models": [
    { "id": "demo-model", "provider": "mock", "context_window": 200000, "max_tokens": 8192 },
    { "id": "demo-fast", "provider": "mock", "context_window": 128000, "max_tokens": 8192 },
    { "id": "demo-small", "provider": "mock", "context_window": 28000, "max_tokens": 2048 }
  ]
}
JSON

# A test value for this throwaway instance only. Scripts read it from the file.
if [ ! -s "$WORK/token.txt" ]; then (umask 077; openssl rand -hex 16 >"$WORK/token.txt"); fi
if [ ! -f "$WORK/workspace/README.md" ]; then cp -R "$HERE/sample-workspace/." "$WORK/workspace/"; fi

# Account mode: the test accounts and their tokens, made with the binary's own helpers.
if [ -n "$ACCOUNTS" ]; then
  node "$HERE/accounts.cjs" "$WORK" "$ACCOUNTS"
  export POGO_USERS_FILE="$WORK/home/users.json"
else
  unset POGO_USERS_FILE
  rm -f "$WORK/accounts.json"
fi

MOCK_LOG="$WORK/logs/mock-requests.jsonl" nohup python3 "$HERE/mock_model.py" "$MOCK_PORT" >"$WORK/logs/mock.log" 2>&1 </dev/null &
(cd "$POGO/web/ui" && nohup npx vite preview --outDir "$WORK/ui-dist" --port "$UI_PORT" --strictPort --host 127.0.0.1 >"$WORK/logs/preview.log" 2>&1 </dev/null &)
# The back end: backend.sh knows how to start it (e2e.cjs also stops and restarts it).
# The POGO_* variables this instance is started with are kept for backend.sh,
# which may later restart the back end from a shell that does not have them.
env | grep -E '^POGO_[A-Z0-9_]*=' | grep -v -E '^POGO_(WEB_TOKEN|USERS_FILE|PLAYWRIGHT|AGENT_DELETE_KEY_FILE|AGENT_DELETE_KEY_SHA256)=' >"$WORK/backend-env" || true
"$HERE/backend.sh" "$BASE" "$WORK" start

for port in "$MOCK_PORT" "$UI_PORT" "$APP_PORT"; do
  up=""
  for _ in $(seq 1 80); do
    if nc -z 127.0.0.1 "$port" 2>/dev/null; then up=1; break; fi
    sleep 0.5
  done
  if [ -z "$up" ]; then echo "port $port did not come up; see $WORK/logs" >&2; exit 1; fi
done

node "$HERE/seed.cjs" "$BASE" "$WORK"
echo "ready: http://127.0.0.1:${APP_PORT}/manage"
echo "the access token for this throwaway instance is in $WORK/token.txt (the scripts read it from there)"
