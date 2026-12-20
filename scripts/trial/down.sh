#!/usr/bin/env bash
# Stops the three processes up.sh started. Usage: down.sh <port-base>
set -euo pipefail
BASE="${1:?usage: down.sh <port-base>}"
for port in $((BASE + 1)) $((BASE + 2)) $((BASE + 3)); do
  pids="$(lsof -nP -t -iTCP:"$port" -sTCP:LISTEN 2>/dev/null || true)"
  if [ -n "$pids" ]; then kill $pids 2>/dev/null || true; echo "stopped port $port"; fi
done
