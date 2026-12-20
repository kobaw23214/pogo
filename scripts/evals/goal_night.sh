#!/usr/bin/env bash
# Goal mode on a real model: the six goal-*-v1 workloads (workloads/gen_goal_v1.py), two passes of each side
# by side (pair.sh with the same binary on both sides), one workload at a time, never past the night's stop line.
#
# Before each workload: the requests spent so far (goal_check.py --calls over this night's groups; a run
# without a report counts as a full -p) plus two more runs at their -p must stay within -c, or the night
# stops there. Each run is held to -p requests by assistant-eval -max-calls, counted on the conversation's
# feed: the run's own turns and retries, and the goal's judge.
set -uo pipefail

usage() {
  cat >&2 <<'USAGE'
usage: goal_night.sh -e EVAL_DIR -b BIN [options]

  -e DIR    eval directory, as pair.sh: bin/ holds the Linux binaries, out/ the results
  -b BIN    pogo binary under EVAL_DIR (bin/pogo-<sha>), the same on both sides; it must have goal mode
  -E BIN    assistant-eval under EVAL_DIR (default bin/assistant-eval); it must know -max-calls and goals
  -l LINE   pair.sh line (default ali: glm-5.3, 01:00-07:00 only)
  -c N      the night's stop line in model requests (default 300)
  -p N      -max-calls of each run (default 40)
  -t DUR    assistant-eval -timeout of each run (default 30m)
  -g NAME   group prefix (default goal-v1, with -d goal-dry-v1): groups are NAME-<task> under EVAL_DIR/out/.
            A dry run keeps to its own groups: pair.sh skips a run whose report exists, and the stop
            line counts every run under the prefix
  -w LIST   the tasks, in order (default "tz subdir cascade stale order layer")
  -d        dry run: pair.sh -d (the scripted model, no key, no network); green is added at the front
USAGE
  exit 2
}

HERE="$(cd "$(dirname "$0")" && pwd)"
EV="" BIN="" EVAL_BIN=bin/assistant-eval LINE=ali CAP=300 PER=40 TIMEOUT=30m PREFIX="" TASKS="tz subdir cascade stale order layer" DRY=0
while getopts "e:b:E:l:c:p:t:g:w:dh" o; do
  case "$o" in
    e) EV="$OPTARG" ;; b) BIN="$OPTARG" ;; E) EVAL_BIN="$OPTARG" ;; l) LINE="$OPTARG" ;; c) CAP="$OPTARG" ;;
    p) PER="$OPTARG" ;; t) TIMEOUT="$OPTARG" ;; g) PREFIX="$OPTARG" ;; w) TASKS="$OPTARG" ;; d) DRY=1 ;; *) usage ;;
  esac
done
[ -n "$EV" ] && [ -n "$BIN" ] || usage
EV="$(cd "$EV" && pwd)" || exit 1
[ -x "$EV/$BIN" ] || { echo "no pogo binary at $EV/$BIN" >&2; exit 1; }
[ "$DRY" = 1 ] && TASKS="green $TASKS"
if [ -z "$PREFIX" ]; then
  PREFIX=goal-v1
  [ "$DRY" = 1 ] && PREFIX=goal-dry-v1
fi
DRYFLAG=()
[ "$DRY" = 1 ] && DRYFLAG=(-d)

spent() {
  local dirs=()
  for d in "$EV/out/$PREFIX-"*; do [ -d "$d" ] && dirs+=("$d"); done
  if [ ${#dirs[@]} -eq 0 ]; then echo 0; return; fi
  python3 "$HERE/goal_check.py" --calls --per-run "$PER" "${dirs[@]}"
}

echo "[$(date '+%H:%M:%S')] goal night: tasks $TASKS; line $LINE; stop line $CAP requests, $PER per run; binary $BIN"
for t in $TASKS; do
  w="$HERE/workloads/goal-$t-v1.json"
  [ -f "$w" ] || { echo "no workload $w" >&2; exit 1; }
  used=$(spent)
  if [ $((used + 2 * PER)) -gt "$CAP" ]; then
    echo "[$(date '+%H:%M:%S')] stop line: $used requests spent, two more runs may take $((2 * PER)), the line is $CAP; $t and what follows are not run"
    break
  fi
  echo "[$(date '+%H:%M:%S')] $t ($used requests spent so far)"
  "$HERE/pair.sh" -e "$EV" -g "$PREFIX-$t" -w "$w" -A "p1=$BIN" -B "p2=$BIN" -n 1 -l "$LINE" -t "$TIMEOUT" -E "$EVAL_BIN" \
    -x "-max-calls $PER" ${DRYFLAG[@]+"${DRYFLAG[@]}"}
done
echo "[$(date '+%H:%M:%S')] done: $(spent) requests spent"
dirs=()
for d in "$EV/out/$PREFIX-"*; do [ -d "$d" ] && dirs+=("$d"); done
[ ${#dirs[@]} -gt 0 ] && python3 "$HERE/goal_check.py" "${dirs[@]}"
