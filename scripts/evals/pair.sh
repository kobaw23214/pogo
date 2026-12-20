#!/usr/bin/env bash
# Paired runs of assistant-eval: two builds, N rounds, one provider line.
# Each run is a throwaway container from a local image (never pulled); both
# builds of a round run side by side, so they share the provider's weather.
#
# Keys: a line's key file (~/.pogo-eval/<line>.env, one VAR=value line, readable
# only by its owner) goes into the container through --env-file and nowhere else:
# not printed, not on a command line, not copied. Each container gets only the
# key of its own line. A dry run gets no key and no network.
set -uo pipefail

usage() {
  cat >&2 <<'EOF'
usage: pair.sh -e EVAL_DIR -g GROUP -A LABEL=BIN -B LABEL=BIN [options]

  -e DIR       eval directory, mounted at /eval: bin/, out/, providers-<line>.json
  -g NAME      group name; run k of a build goes to EVAL_DIR/out/NAME/<label>-r<k>/
  -A L=BIN     first build: a label and the pogo binary. An absolute path is inside
               the image (/usr/local/bin/pogo is the image's own); a relative one is
               under EVAL_DIR (bin/pogo-7b7850ae)
  -B L=BIN     second build (may be the same binary with different -a/-b arguments)
  -w WORKLOAD  assistant-eval workload name (default baseline-v2), or a workload JSON file on
               this machine (e.g. workloads/escalate-v1.json here), copied into EVAL_DIR/workloads/
  -a ARGS      extra assistant-eval arguments for A only, e.g. -server-arg=-no-verify-finish
  -b ARGS      extra assistant-eval arguments for B only
  -x ARGS      extra assistant-eval arguments for both, e.g. "-target assistant"
  -n N         last round (default 3)
  -s K         first round (default 1). A run whose report.json exists is skipped,
               so re-running the same command fills in what is missing
  -l LINE      ds = deepseek-v4-pro (default); dsf = deepseek-flash (same key, the weaker model);
               ali = glm-5.3, refused outside 01:00-07:00
  -E BIN       assistant-eval binary under EVAL_DIR (default bin/assistant-eval)
  -i IMAGE     local image id (default 8b1c75e2bc39, the r53 image)
  -m MODE      deploy (default): the live compose file's security options, so bubblewrap
               and the per-session boundary work as they do in production;
               plain: no extra options (bubblewrap cannot start; commands run unconfined)
  -N 0|1       POGO_SANDBOX_NET in deploy mode (default 1, as the live compose file)
  -t DUR       assistant-eval -timeout (default 35m)
  -d           dry run: assistant-eval's scripted model, no key, no network, -speed 10
  -K KIND      assistant (default) or compact: then -A/-B name compact-eval binaries under
               EVAL_DIR (it links the compaction code, so each build has its own), each
               round is one trial (-repeats 1), and -w, -t and -d do not apply
EOF
  exit 2
}

HERE="$(cd "$(dirname "$0")" && pwd)"
SECCOMP="$(cd "$HERE/../../.." && pwd)/w_deploy/seccomp-bwrap.json"
EV="" GROUP="" A="" B="" WORKLOAD=baseline-v2 A_ARGS="" B_ARGS="" X_ARGS=""
ROUNDS=3 START=1 LINE=ds EVAL_BIN=bin/assistant-eval IMG=8b1c75e2bc39 MODE=deploy TIMEOUT=35m DRY=0 KIND=assistant NETOK=1
while getopts "e:g:A:B:w:a:b:x:n:s:l:E:i:m:N:t:dK:h" o; do
  case "$o" in
    e) EV="$OPTARG" ;; g) GROUP="$OPTARG" ;; A) A="$OPTARG" ;; B) B="$OPTARG" ;;
    w) WORKLOAD="$OPTARG" ;; a) A_ARGS="$OPTARG" ;; b) B_ARGS="$OPTARG" ;; x) X_ARGS="$OPTARG" ;;
    n) ROUNDS="$OPTARG" ;; s) START="$OPTARG" ;; l) LINE="$OPTARG" ;; E) EVAL_BIN="$OPTARG" ;;
    i) IMG="$OPTARG" ;; m) MODE="$OPTARG" ;; t) TIMEOUT="$OPTARG" ;; d) DRY=1 ;; K) KIND="$OPTARG" ;; N) NETOK="$OPTARG" ;; *) usage ;;
  esac
done
[ -n "$EV" ] && [ -n "$GROUP" ] && [ -n "$A" ] && [ -n "$B" ] || usage
case "$A$B" in *=*=*) ;; *) usage ;; esac
EV="$(cd "$EV" && pwd)" || exit 1
case "$KIND" in
  assistant) [ -x "$EV/$EVAL_BIN" ] || { echo "no assistant-eval at $EV/$EVAL_BIN" >&2; exit 1; } ;;
  compact) [ "$DRY" = 0 ] || { echo "compact-eval has no dry run" >&2; exit 2; } ;;
  *) echo "unknown kind $KIND" >&2; exit 2 ;;
esac

case "$LINE" in
  ds)  MODEL=deepseek-v4-pro; KEYFILE="$HOME/.pogo-eval/deepseek.env"; PROV=deepseek.json ;;
  dsf) MODEL=deepseek-flash;  KEYFILE="$HOME/.pogo-eval/deepseek.env"; PROV=deepseek-flash.json ;;
  ali) MODEL=glm-5.3;         KEYFILE="$HOME/.pogo-eval/aliyun.env";   PROV=aliyun.json ;;
  *) echo "unknown line $LINE" >&2; exit 2 ;;
esac
if [ "$DRY" = 0 ]; then
  [ -s "$KEYFILE" ] || { echo "no key file for line $LINE" >&2; exit 1; }
  if [ "$LINE" = ali ]; then
    # The Aliyun plan may share its quota with the live instance: night hours only.
    h=$((10#$(date +%H)))
    # POGO_EVAL_ALI_ANYTIME=1 only for a daytime run the coordinator asked for by name.
    if [ "${POGO_EVAL_ALI_ANYTIME:-0}" != 1 ] && { [ "$h" -lt 1 ] || [ "$h" -ge 7 ]; }; then echo "line ali runs only between 01:00 and 07:00 local time" >&2; exit 1; fi
  fi
  cp "$HERE/providers/$PROV" "$EV/providers-$LINE.json"
fi

SEC=()
case "$MODE" in
  deploy)
    [ -s "$SECCOMP" ] || { echo "no seccomp profile at $SECCOMP" >&2; exit 1; }
    # As w_deploy/compose.yml's pogo service (security part; not the resource limits).
    SEC=(--init --security-opt no-new-privileges:true --security-opt "seccomp=$SECCOMP"
         --security-opt systempaths=unconfined --cap-drop ALL --read-only
         --tmpfs /tmp:size=2g,exec -e POGO_SANDBOX=enforce -e "POGO_SANDBOX_NET=$NETOK") ;;
  plain) ;;
  *) echo "unknown mode $MODE" >&2; exit 2 ;;
esac

if [ -f "$WORKLOAD" ]; then
  mkdir -p "$EV/workloads"
  cp "$WORKLOAD" "$EV/workloads/$(basename "$WORKLOAD")"
  WORKLOAD="/eval/workloads/$(basename "$WORKLOAD")"
fi

OUT="$EV/out/$GROUP"
mkdir -p "$OUT"
NET=pogo-sota-exp-er-net
ensure_net() {
  # Another group of ours may have just removed it, or be creating it right now; either is fine.
  [ "$DRY" = 1 ] && return 0
  docker network inspect "$NET" >/dev/null 2>&1 || docker network create "$NET" >/dev/null 2>&1 ||
    docker network inspect "$NET" >/dev/null 2>&1
}
ensure_net || exit 1

{
  echo "date: $(date '+%Y-%m-%d %H:%M:%S %z')"
  echo "image: $IMG  mode: $MODE (sandbox net $NETOK)  line: $LINE ($MODEL)  dry: $DRY  timeout: $TIMEOUT"
  echo "kind: $KIND  workload: $WORKLOAD  rounds: $START..$ROUNDS  eval: $EVAL_BIN  common args: $X_ARGS"
  echo "A: $A  args: $A_ARGS"
  echo "B: $B  args: $B_ARGS"
  for side in "$A" "$B"; do
    b="${side#*=}"; case "$b" in /*) echo "  ${side%%=*}: $b (inside the image)" ;; *) echo "  ${side%%=*}: $(shasum -a 256 "$EV/$b" | cut -c1-12) $b" ;; esac
  done
} >> "$OUT/manifest.txt"

run_one() { # side (L=BIN), its extra args, round
  local label="${1%%=*}" bin="${1#*=}" extra="$2" k="$3"
  local name="$label-r$k" dir="$OUT/$label-r$k" rc
  if [ -s "$dir/report.json" ]; then echo "[$(date '+%H:%M:%S')] skip $name: report exists"; return 0; fi
  # Leftovers of an interrupted run are kept aside, not deleted.
  [ -e "$dir" ] && mv "$dir" "$dir.partial-$(date +%s)"
  case "$bin" in /*) ;; *) bin="/eval/$bin" ;; esac
  local cname="pogo-sota-exp-er-$(printf '%s' "$GROUP-$name" | tr -c 'A-Za-z0-9_.-' '-')"
  local -a run=(docker run --rm --name "$cname" --user 1000:1000 ${SEC[@]+"${SEC[@]}"} -v "$EV:/eval")
  local entry="/eval/$EVAL_BIN"
  local -a args=(-pogo "$bin" -workload "$WORKLOAD" -timeout "$TIMEOUT" -output "/eval/out/$GROUP/$name" -label "$GROUP $name")
  if [ "$KIND" = compact ]; then
    entry="$bin"; args=(-output "/eval/out/$GROUP/$name" -label "$GROUP $name" -repeats 1)
  fi
  if [ "$DRY" = 1 ]; then
    run+=(--network none); args+=(-dry-run -speed 10)
  else
    run+=(--network "$NET" --env-file "$KEYFILE"); args+=(-providers "/eval/providers-$LINE.json" -model "$MODEL")
  fi
  local -a more=() more2=()
  read -r -a more <<<"$X_ARGS"
  read -r -a more2 <<<"$extra"
  "${run[@]}" --entrypoint "$entry" "$IMG" "${args[@]}" ${more[@]+"${more[@]}"} ${more2[@]+"${more2[@]}"} >"$OUT/$name.log" 2>&1
  rc=$?
  echo "[$(date '+%H:%M:%S')] done $name exit=$rc: $(tail -n 1 "$OUT/$name.log")"
}

for k in $(seq "$START" "$ROUNDS"); do
  echo "[$(date '+%H:%M:%S')] $GROUP round $k start"
  ensure_net || { echo "cannot create network $NET" >&2; exit 1; }
  run_one "$A" "$A_ARGS" "$k" &
  run_one "$B" "$B_ARGS" "$k" &
  wait
done
# Our own network; still in use by another group of ours, it stays (and this fails quietly).
[ "$DRY" = 0 ] && docker network rm "$NET" >/dev/null 2>&1
echo "[$(date '+%H:%M:%S')] $GROUP all done; summary: python3 $HERE/summarize.py $OUT"
