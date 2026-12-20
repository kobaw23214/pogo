#!/usr/bin/env bash
# The company's own model service, simulated (docs/design/offline-readiness.md, C1).
#
# Pogo runs in a Linux container the way an installation runs it. The scripted
# model answers at https://llm.corp.internal:8443/v1 inside a Docker network,
# with a certificate from a throwaway "company" CA that no public trust store
# knows. The walk (intranet-model.cjs) adds the service through the page the
# way an administrator would, twice:
#   untrusted  Pogo has not been given the CA: the connection test names the
#              certificate problem.
#   trusted    the CA is mounted and SSL_CERT_DIR names it, the key comes from
#              the environment (what deploy.env does): the test lists the
#              model, it is added and saved, and a conversation runs on it.
# Everything is a test value made here. Nothing of the live instance is read or
# touched; Docker names start with claude-l5- and `down` removes them.
#
# Usage: intranet-model.sh <port-base> <workdir> [all|up|shots|hints|down] [--keep]
#   port-base+1: the page's front end (vite preview on 127.0.0.1)
#   port-base+2: Pogo in the container, published on 127.0.0.1
# `shots` walks board 65 (first run, a company's own model) instead and keeps
# the pictures in <workdir>/shots: firstrun-shots.cjs, in two halves — before
# the company CA is mounted, single-user; after, with an ordinary account
# "member" beside the administrator and the key not in the environment.
# `hints` draws two of what a company network meets afterwards
# (offline-hints-shots.cjs): the company's model connected but not answering
# (the failure card's way to the Models page), and an MCP connection started
# with npx, which the main image does not even have.
set -euo pipefail
BASE="${1:?usage: intranet-model.sh <port-base> <workdir> [all|up|shots|hints|down] [--keep]}"
WORK="${2:?usage: intranet-model.sh <port-base> <workdir> [all|up|shots|hints|down] [--keep]}"
WHAT="${3:-all}"
KEEP="${4:-}"
HERE="$(cd "$(dirname "$0")" && pwd)"
POGO="$(cd "$HERE/../.." && pwd)"
UI_PORT=$((BASE + 1)); APP_PORT=$((BASE + 2))
NET=claude-l5-intranet; MODEL=claude-l5-model; APP=claude-l5-pogo
SERVICE_HOST=llm.corp.internal
mkdir -p "$WORK"; WORK="$(cd "$WORK" && pwd -P)"

wait_port() {
  for _ in $(seq 1 120); do nc -z 127.0.0.1 "$1" 2>/dev/null && return 0; sleep 0.5; done
  echo "port $1 did not come up; see $WORK/logs" >&2; return 1
}

down() {
  docker rm -f "$APP" "$MODEL" >/dev/null 2>&1 || true
  docker network rm "$NET" >/dev/null 2>&1 || true
  # Only what listens on this script's own front-end port.
  local pids; pids="$(lsof -nP -t -iTCP:"$UI_PORT" -sTCP:LISTEN 2>/dev/null || true)"
  [ -n "$pids" ] && kill $pids 2>/dev/null || true
  return 0
}

prepare() {
  mkdir -p "$WORK/logs" "$WORK/home/.pogo" "$WORK/workspace" "$WORK/ca" "$WORK/ca-private" "$WORK/tls" "$WORK/shots"
  echo "building the front end…"
  (cd "$POGO/web/ui" && npx vite build --outDir "$WORK/ui-dist" --emptyOutDir >"$WORK/logs/vite-build.log" 2>&1) || { tail -20 "$WORK/logs/vite-build.log" >&2; exit 1; }
  echo "building the back end for Linux…"
  (cd "$POGO" && CGO_ENABLED=0 GOOS=linux GOARCH="$(go env GOARCH)" go build -o "$WORK/pogo-linux" . >"$WORK/logs/go-build.log" 2>&1) || { tail -20 "$WORK/logs/go-build.log" >&2; exit 1; }
  # Test values for this throwaway setup only; scripts read them from the files.
  [ -s "$WORK/token.txt" ] || (umask 077; openssl rand -hex 16 >"$WORK/token.txt")
  [ -s "$WORK/corp-key.txt" ] || (umask 077; printf 'corp-test-%s' "$(openssl rand -hex 8)" >"$WORK/corp-key.txt")
  if [ ! -s "$WORK/ca/company-ca.pem" ]; then
    echo "making a throwaway company CA and a certificate for $SERVICE_HOST…"
    openssl req -x509 -newkey rsa:2048 -nodes -days 7 -subj "/CN=Pogo test company CA" \
      -keyout "$WORK/ca-private/ca.key" -out "$WORK/ca/company-ca.pem" >/dev/null 2>&1
    openssl req -newkey rsa:2048 -nodes -subj "/CN=$SERVICE_HOST" \
      -keyout "$WORK/tls/server.key" -out "$WORK/tls/server.csr" >/dev/null 2>&1
    printf 'subjectAltName=DNS:%s\nextendedKeyUsage=serverAuth\n' "$SERVICE_HOST" >"$WORK/tls/ext.cnf"
    openssl x509 -req -in "$WORK/tls/server.csr" -CA "$WORK/ca/company-ca.pem" -CAkey "$WORK/ca-private/ca.key" \
      -CAcreateserial -days 7 -extfile "$WORK/tls/ext.cnf" -out "$WORK/tls/server.pem" >/dev/null 2>&1
    chmod 644 "$WORK/tls/server.key"  # read by the model container's user
  fi
  # A fresh installation. Pogo will not start on a file without a model, nor
  # when the default model's key_env names a variable that is not set, so the
  # offline package ships a placeholder service that needs no key, marked as
  # one ("placeholder": true, board 65), on a name that never resolves: the
  # pages say no model is connected, and the administrator replaces it. The
  # same file lane 2's package carries (config/file_test.go pins it).
  if [ ! -f "$WORK/home/.pogo/providers.json" ]; then
    cat >"$WORK/home/.pogo/providers.json" <<'JSON'
{"providers": {"intranet": {"base_url": "https://model.invalid/v1", "placeholder": true}}, "models": [{"id": "intranet-model", "provider": "intranet", "context_window": 131072, "max_tokens": 8192}], "default": "intranet-model"}
JSON
  fi
  [ -f "$WORK/workspace/README.md" ] || cp -R "$HERE/sample-workspace/." "$WORK/workspace/"
}

start_front() {
  (cd "$POGO/web/ui" && nohup npx vite preview --outDir "$WORK/ui-dist" --port "$UI_PORT" --strictPort --host 127.0.0.1 >"$WORK/logs/preview.log" 2>&1 </dev/null &)
  wait_port "$UI_PORT"
}

start_model() {
  docker network inspect "$NET" >/dev/null 2>&1 || docker network create "$NET" >/dev/null
  docker rm -f "$MODEL" >/dev/null 2>&1 || true
  docker run -d --name "$MODEL" --network "$NET" --network-alias "$SERVICE_HOST" \
    -e MOCK_LOG=/logs/mock-requests.jsonl -e "MOCK_MODELS=${MOCK_MODELS:-}" \
    -v "$HERE/mock_model.py:/srv/mock_model.py:ro" -v "$HERE/intranet-model-server.py:/srv/serve.py:ro" \
    -v "$WORK/tls:/tls:ro" -v "$WORK/logs:/logs" \
    python:3.13-slim python3 /srv/serve.py /srv/mock_model.py 8443 /tls/server.pem /tls/server.key >/dev/null
}

# $1: untrusted (no CA, no key in the environment), trusted (both, as an
# administrator would put them in deploy.env and the compose file), or ca (the
# CA only: a key pasted on the page is all there is). With accounts, the test
# accounts accounts.cjs made sign in beside the administrator's key.
start_app() {
  docker rm -f "$APP" >/dev/null 2>&1 || true
  (umask 077
    { echo "POGO_WEB_TOKEN=$(cat "$WORK/token.txt")"
      [ "$1" = trusted ] && echo "CORP_LLM_KEY=$(cat "$WORK/corp-key.txt")"
      true; } >"$WORK/app.env")
  local extra=()
  if [ "$1" = trusted ] || [ "$1" = ca ]; then extra=(-e "SSL_CERT_DIR=/etc/ssl/certs:/etc/pogo-ca" -v "$WORK/ca:/etc/pogo-ca:ro"); fi
  if [ "${2:-}" = accounts ]; then extra+=(-e "POGO_USERS_FILE=/work/home/users.json"); fi
  docker run -d --name "$APP" --network "$NET" -p "127.0.0.1:$APP_PORT:7777" --env-file "$WORK/app.env" -e HOME=/work/home \
    ${extra[@]+"${extra[@]}"} \
    -v "$WORK/pogo-linux:/usr/local/bin/pogo:ro" -v "$WORK/home:/work/home" -v "$WORK/workspace:/work/workspace" \
    debian:bookworm-slim pogo -web -listen 0.0.0.0:7777 -web-dev "http://host.docker.internal:$UI_PORT" -C /work/workspace ${APP_ARGS:-} >/dev/null
  # Docker holds the published port before Pogo listens, and Pogo can stop at
  # once (a configuration it refuses): wait for an answer, not for the port.
  for _ in $(seq 1 120); do
    if [ "$(docker inspect -f '{{.State.Running}}' "$APP" 2>/dev/null)" != true ]; then
      echo "Pogo stopped:" >&2; docker logs "$APP" 2>&1 | tail -5 >&2; return 1
    fi
    curl -fsS -o /dev/null "http://127.0.0.1:$APP_PORT/healthz" 2>/dev/null && return 0
    curl -sS -o /dev/null -w '%{http_code}' "http://127.0.0.1:$APP_PORT/manage" 2>/dev/null | grep -qE '^[1-4][0-9][0-9]$' && return 0
    sleep 0.5
  done
  echo "Pogo did not answer on $APP_PORT" >&2; return 1
}

case "$WHAT" in
  down) down; echo "removed $APP, $MODEL, $NET"; exit 0 ;;
  up|all|shots|hints) ;;
  *) echo "unknown: $WHAT (all, up, shots, hints or down)" >&2; exit 1 ;;
esac

down
prepare
if [ "$WHAT" = hints ]; then
  # The company's model is connected — its key in the environment, its CA
  # mounted — but on a port nothing listens on, so a message cannot reach it;
  # one retry, so the card comes at once. An MCP connection started with npx.
  cat >"$WORK/home/.pogo/providers.json" <<'JSON'
{"default": "qwen3-72b-instruct", "providers": {"公司模型": {"base_url": "https://llm.corp.internal:8444/v1", "key_env": "CORP_LLM_KEY"}}, "models": [{"id": "qwen3-72b-instruct", "provider": "公司模型", "context_window": 131072, "max_tokens": 8192}]}
JSON
  cat >"$WORK/home/.pogo/mcp.json" <<'JSON'
{"servers": {"filesystem": {"command": "npx", "args": ["-y", "@modelcontextprotocol/server-filesystem", "/work/workspace"]}}}
JSON
  APP_ARGS="-retries 1"
fi
start_front
if [ "$WHAT" = shots ]; then
  # The models a company's gateway might list: two to talk to, one that
  # only makes vectors.
  MOCK_MODELS="qwen3-72b-instruct,qwen3-32b,bge-m3"
  # The account helpers (accounts.cjs) run the binary on this machine.
  (cd "$POGO" && go build -o "$WORK/pogo-bin" . >>"$WORK/logs/go-build.log" 2>&1) || { tail -20 "$WORK/logs/go-build.log" >&2; exit 1; }
fi
start_model
if [ "$WHAT" = hints ]; then
  # Its default model reads its key from the environment: start as an
  # installation that put the key and the CA in place would.
  start_app trusted
  status=0
  node "$HERE/offline-hints-shots.cjs" "$BASE" "$WORK" || status=1
  docker logs "$APP" >"$WORK/logs/pogo.log" 2>&1 || true
  if [ "$KEEP" != "--keep" ]; then down; fi
  exit $status
fi
start_app untrusted
echo "Pogo (no company CA yet): http://127.0.0.1:$APP_PORT/manage (token in $WORK/token.txt)"
[ "$WHAT" = up ] && exit 0

if [ "$WHAT" = shots ]; then
  status=0
  node "$HERE/firstrun-shots.cjs" "$BASE" "$WORK" before-ca || status=1
  echo "restarting Pogo with the company CA, no key in its environment, and an ordinary account…"
  node "$HERE/accounts.cjs" "$WORK" member >/dev/null
  start_app ca accounts
  node "$HERE/firstrun-shots.cjs" "$BASE" "$WORK" with-ca || status=1
  docker logs "$APP" >"$WORK/logs/pogo.log" 2>&1 || true
  if [ "$KEEP" != "--keep" ]; then down; fi
  exit $status
fi

status=0
node "$HERE/intranet-model.cjs" "$BASE" "$WORK" untrusted || status=1
echo "restarting Pogo with the company CA (SSL_CERT_DIR) and the key in its environment…"
start_app trusted
node "$HERE/intranet-model.cjs" "$BASE" "$WORK" trusted || status=1
docker logs "$APP" >"$WORK/logs/pogo.log" 2>&1 || true
docker logs "$MODEL" >"$WORK/logs/model.log" 2>&1 || true
if [ "$KEEP" != "--keep" ]; then down; fi
exit $status
