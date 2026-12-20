#!/usr/bin/env bash
# Starts or stops the back end of a trial instance (the pogo process on
# <port-base>+2) the way up.sh starts it, without touching the scripted model
# or the front end. up.sh uses it to start the back end; e2e.cjs uses it to
# take the back end away and bring it back (the "connection" case).
# Usage: backend.sh <port-base> <workdir> start|stop|restart [--down-for seconds]
set -euo pipefail
BASE="${1:?usage: backend.sh <port-base> <workdir> start|stop|restart [--down-for seconds]}"
WORK="${2:?usage: backend.sh <port-base> <workdir> start|stop|restart [--down-for seconds]}"
WHAT="${3:?usage: backend.sh <port-base> <workdir> start|stop|restart [--down-for seconds]}"
DOWN_FOR=0
if [ "${4:-}" = "--down-for" ]; then DOWN_FOR="${5:?--down-for needs seconds}"; fi
WORK="$(cd "$WORK" && pwd)"
UI_PORT=$((BASE + 1)); APP_PORT=$((BASE + 2))

alive() {
  local pid
  for pid in "$@"; do kill -0 "$pid" 2>/dev/null && return 0; done
  return 1
}

# Stopped is when the process is gone, not when its port is: until then it has
# the leases that the next one needs.
stop() {
  local pids
  pids="$(lsof -nP -t -iTCP:"$APP_PORT" -sTCP:LISTEN 2>/dev/null || true)"
  [ -n "$pids" ] && kill $pids 2>/dev/null || true
  for _ in $(seq 1 80); do
    nc -z 127.0.0.1 "$APP_PORT" 2>/dev/null || alive $pids || return 0
    sleep 0.25
  done
  echo "the back end on port $APP_PORT did not stop" >&2; return 1
}

start() {
  # A fresh start writes a new log; a restart adds to it, so what happened
  # before the outage is still there.
  local log=">"; [ "${1:-}" = "append" ] && log=">>"
  # Account mode is the instance's own state: accounts.cjs leaves accounts.json.
  local users=""; [ -f "$WORK/accounts.json" ] && users="$WORK/home/users.json"
  # A case that needs the server started differently writes its flags here,
  # one per line, and removes the file when it is done (e2e/next.cjs
  # "unattended-steps": -unattended, -gate-timeout). A NAME=value line is an
  # environment variable instead ("return-recap": POGO_RECAP_AWAY_AFTER=0).
  # Absent: the usual flags.
  local extra=() envs=()
  # The POGO_* variables the instance was started with (`POGO_RECAP_AWAY_AFTER=0
  # up.sh …`): up.sh keeps them in backend-env, so a start or restart from any
  # other shell (an e2e case, a person) starts the same server; one used to
  # drop them. backend-flags still has the last word.
  if [ -f "$WORK/backend-env" ]; then
    while IFS= read -r kv; do [ -n "$kv" ] || continue; envs+=("$kv"); done <"$WORK/backend-env"
  fi
  if [ -f "$WORK/backend-flags" ]; then
    while IFS= read -r flag; do
      [ -n "$flag" ] || continue
      if [[ "$flag" =~ ^[A-Z_][A-Z0-9_]*= ]]; then envs+=("$flag"); else extra+=("$flag"); fi
    done <"$WORK/backend-flags"
  fi
  (
    export HOME="$WORK/home" MOCK_API_KEY=x POGO_WEB_TOKEN="$(cat "$WORK/token.txt")"
    if [ -n "$users" ]; then export POGO_USERS_FILE="$users"; else unset POGO_USERS_FILE; fi
    for kv in ${envs[@]+"${envs[@]}"}; do export "$kv"; done
    # Each throwaway server creates a private key outside its workspace.
    unset POGO_AGENT_DELETE_KEY_SHA256
    export POGO_AGENT_DELETE_KEY_FILE="$WORK/agent-delete.key"
    if [ "$log" = ">>" ]; then
      nohup "$WORK/pogo-bin" -web -listen "127.0.0.1:${APP_PORT}" -web-dev "http://127.0.0.1:${UI_PORT}" -C "$WORK/workspace" ${extra[@]+"${extra[@]}"} >>"$WORK/logs/pogo.log" 2>&1 </dev/null &
    else
      nohup "$WORK/pogo-bin" -web -listen "127.0.0.1:${APP_PORT}" -web-dev "http://127.0.0.1:${UI_PORT}" -C "$WORK/workspace" ${extra[@]+"${extra[@]}"} >"$WORK/logs/pogo.log" 2>&1 </dev/null &
    fi
  )
  for _ in $(seq 1 160); do
    nc -z 127.0.0.1 "$APP_PORT" 2>/dev/null && return 0
    sleep 0.25
  done
  echo "the back end on port $APP_PORT did not come up; see $WORK/logs/pogo.log" >&2; return 1
}

case "$WHAT" in
  start) start ;;
  stop) stop ;;
  restart) stop; sleep "$DOWN_FOR"; start append ;;
  *) echo "unknown action: $WHAT (start, stop or restart)" >&2; exit 1 ;;
esac
