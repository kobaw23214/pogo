#!/usr/bin/env bash
# Lints what this branch changed, and only that: findings on lines changed since
# the branch left the base (sota/integration unless given) fail the run; older
# findings in the same files are counted, not reported. Go (go vet, the extra
# analyzers of cmd/lint-vet, gofmt) and the frontend (vue-tsc with
# web/ui/tsconfig.lint.json). See docs/lint.md.
#
# Usage: pogo/scripts/lint.sh [base] [-all] [-go=false] [-ui=false]
# Exit status: 0 clean, 1 problems on changed lines, 2 a tool failed.
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
cd "$HERE/.."
BASE="sota/integration"
if [ $# -gt 0 ] && [ "${1#-}" = "$1" ]; then BASE="$1"; shift; fi
BIN="$(mktemp -d)"
trap 'rm -rf "$BIN"' EXIT
go build -o "$BIN/lint-changed" ./cmd/lint-changed
"$BIN/lint-changed" -base "$BASE" "$@"
