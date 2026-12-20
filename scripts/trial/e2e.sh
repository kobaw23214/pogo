#!/usr/bin/env bash
# The end-to-end walk-through on a fresh trial instance, in one command:
# a new working directory, up.sh, e2e.cjs, down.sh. The exit code is e2e.cjs's
# (0 nothing failed, 1 a case failed, 2 the run could not start).
#
# Usage: e2e.sh <port-base> [workdir] [--keep-up] [e2e.cjs options: --only a,b --skip a,b --out dir …]
#   workdir defaults to /private/tmp/pg-e2e-<port-base>. Keep it short: the
#   back end makes Unix sockets under it.
#
# The directory is wiped and made again on every run, but only when this
# script made it (it leaves a .e2e-fresh mark); any other existing path is
# refused. When the account-mode trial scripts are present (accounts.cjs), a
# second instance in account mode runs at <port-base>+4 (ports +5…+7) in
# <workdir>-acc for the account-mode cases.
set -uo pipefail
BASE="${1:?usage: e2e.sh <port-base> [workdir] [--keep-up] [e2e.cjs options]}"
shift
WORK="/private/tmp/pg-e2e-${BASE}"
if [ $# -gt 0 ] && [ "${1#--}" = "$1" ]; then WORK="$1"; shift; fi
KEEP_UP=""
PASS=()
while [ $# -gt 0 ]; do
  case "$1" in
    --keep-up) KEEP_UP=1; shift ;;
    *) PASS+=("$1"); shift ;;
  esac
done
HERE="$(cd "$(dirname "$0")" && pwd)"

fresh() {
  local dir="$1"
  if [ -e "$dir" ] && [ ! -f "$dir/.e2e-fresh" ]; then
    echo "$dir exists and was not made by e2e.sh; give another working directory" >&2
    return 1
  fi
  rm -rf "$dir"
  mkdir -p "$dir" && touch "$dir/.e2e-fresh"
}

ACC_ARGS=()
ACC_BASE=$((BASE + 4))
cleanup() {
  if [ -z "$KEEP_UP" ]; then
    "$HERE/down.sh" "$BASE" >/dev/null 2>&1 || true
    [ ${#ACC_ARGS[@]} -gt 0 ] && "$HERE/down.sh" "$ACC_BASE" >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT

fresh "$WORK" || exit 2
# A compaction's summary takes two seconds, so the compaction case sees
# "正在整理前面的对话" while it runs (mock_model.py; nothing else summarises).
export MOCK_COMPACT_DELAY="${MOCK_COMPACT_DELAY:-2}"
echo "starting a fresh instance in $WORK (log: $WORK/up.log)…"
if ! "$HERE/up.sh" "$BASE" "$WORK" >"$WORK/up.log" 2>&1; then tail -20 "$WORK/up.log" >&2; exit 2; fi

if [ -f "$HERE/accounts.cjs" ]; then
  ACC="${WORK}-acc"
  fresh "$ACC" || exit 2
  echo "starting an account-mode instance in ${ACC}…"
  if "$HERE/up.sh" "$ACC_BASE" "$ACC" --accounts alice,bob >"$ACC/up.log" 2>&1; then
    ACC_ARGS=(--accounts "${ACC_BASE}:${ACC}")
  else
    echo "the account-mode instance did not start (see $ACC/up.log); its cases will be skipped" >&2
  fi
fi

node "$HERE/e2e.cjs" "$BASE" "$WORK" ${ACC_ARGS[@]+"${ACC_ARGS[@]}"} ${PASS[@]+"${PASS[@]}"}
