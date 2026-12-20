#!/usr/bin/env bash
# Runs Go tests on Linux, in a throwaway container built like the deployment.
#
#   pogo/scripts/test-linux.sh [flags] [packages]
#
# Packages default to ./... (relative to pogo/). Flags, as for go test:
#   -run REGEXP  -skip REGEXP  -v  -count N  -timeout D (default 40m)  -short  -failfast
# and three of its own:
#   --image IMAGE    the local image to run in (default: $POGO_TEST_IMAGE, else
#                    the newest pogo:local-*); it is never pulled
#   --env NAME=VALUE an extra variable inside the container (repeatable), for
#                    the opt-in tests (POGO_ESCAPE_EXPERIMENT=1, POGO_READONLY_DIFF=1)
#   --rev COMMIT     test that commit's tree instead of the working tree
#
# Output and exit status follow go test: "ok", "FAIL" or "[no test files]" per
# package, a failing package's output in full, and a final FAIL with status 1
# when any package failed. Status 2 means the run itself could not be set up
# and nothing was tested.
#
# How: the working tree under pogo/ (without node_modules), or the tree of
# --rev, is copied to a temporary directory; each package's test binary is
# cross-compiled from that copy for the image's architecture; one container
# runs them in turn, each from its own package directory as go test does. The
# container is the deployment's (same seccomp profile, no capabilities,
# read-only root, bubblewrap available), has no network, mounts only the
# temporary copy, and is removed when the run ends, however it ends. The rules
# it keeps: docs/sota-program.md, section 2, rule 13. Usage: scripts/README.md.
set -euo pipefail

die() { echo "test-linux: $*" >&2; exit 2; }

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
pogo="$(cd "$here/.." && pwd)"

run="" skip="" verbose=0 count="1" timeout="40m" short=0 failfast=0 image="${POGO_TEST_IMAGE:-}" rev=""
envs=() pkgs=()
while [ $# -gt 0 ]; do
  case "$1" in
    -run) run="$2"; shift 2 ;;
    -run=*) run="${1#*=}"; shift ;;
    -skip) skip="$2"; shift 2 ;;
    -skip=*) skip="${1#*=}"; shift ;;
    -v) verbose=1; shift ;;
    -count) count="$2"; shift 2 ;;
    -count=*) count="${1#*=}"; shift ;;
    -timeout) timeout="$2"; shift 2 ;;
    -timeout=*) timeout="${1#*=}"; shift ;;
    -short) short=1; shift ;;
    -failfast) failfast=1; shift ;;
    --image) image="$2"; shift 2 ;;
    --image=*) image="${1#*=}"; shift ;;
    --env) envs+=("$2"); shift 2 ;;
    --env=*) envs+=("${1#*=}"); shift ;;
    --rev) rev="$2"; shift 2 ;;
    --rev=*) rev="${1#*=}"; shift ;;
    -h|--help) sed -n '2,27p' "$0"; exit 0 ;;
    -*) die "unknown flag $1" ;;
    *) pkgs+=("$1"); shift ;;
  esac
done
[ ${#pkgs[@]} -gt 0 ] || pkgs=(./...)

command -v docker >/dev/null || die "docker is not available"
command -v go >/dev/null || die "go is not available"

# The image: given, or the newest local pogo:local-* build. Never pulled.
if [ -z "$image" ]; then
  image="$(docker images --format '{{.CreatedAt}}|{{.Repository}}:{{.Tag}}' pogo \
    | grep '|pogo:local-' | sort -r | head -1 | cut -d'|' -f2)" || true
fi
if [ -z "$image" ] || ! docker image inspect "$image" >/dev/null 2>&1; then
  die "no local image to run in (looked for ${image:-pogo:local-*}); build one, or pass --image"
fi
arch="$(docker image inspect -f '{{.Architecture}}' "$image")" || die "cannot read the image's architecture"
uid="$(docker image inspect -f '{{.Config.User}}' "$image")" || die "cannot read the image's user"
case "$uid" in ''|pogo) uid=1000 ;; esac

tmp="${TMPDIR:-/tmp}"
work="$(mktemp -d "${tmp%/}/pogo-test-linux.XXXXXX")" || die "cannot make a temporary directory"
name="pogo-sota-exp-test-linux-$$-$RANDOM"
cleanup() {
  docker rm -f "$name" >/dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

# The tree to test: the working tree as it is now, uncommitted changes
# included, or the tree of --rev; never node_modules or .git.
src="$work/src"
mkdir -p "$src" "$work/bin" || die "cannot fill $work"
if [ -n "$rev" ]; then
  # From the top of the repository: run in a subdirectory, git archive would
  # look for that subdirectory again inside the tree it is given.
  top="$(git -C "$pogo" rev-parse --show-toplevel)" || die "pogo/ is not in a git repository"
  prefix="$(git -C "$pogo" rev-parse --show-prefix)" || die "pogo/ is not in a git repository"
  git -C "$top" archive --format=tar "$rev:${prefix%/}" > "$work/tree.tar" || die "cannot read the tree of $rev"
  (cd "$src" && tar -xf "$work/tree.tar") || die "cannot unpack the tree of $rev"
  rm -f "$work/tree.tar"
else
  (cd "$pogo" && tar --exclude='node_modules' --exclude='.git' -cf - .) | (cd "$src" && tar -xf -) \
    || die "cannot copy the working tree"
fi
[ -f "$src/go.mod" ] && [ -f "$src/seccomp-bwrap.json" ] || die "the tree has no go.mod or seccomp-bwrap.json"
cp "$src/seccomp-bwrap.json" "$work/seccomp.json" || die "cannot copy the seccomp profile"

# Packages with tests, as Linux sees them. The directory a test binary runs in
# comes from its import path, which does not depend on how the temporary
# directory is spelled.
module="$(cd "$src" && go list -m)" || die "go list -m failed"
(cd "$src" && GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go list \
  -f '{{if or .TestGoFiles .XTestGoFiles}}T{{else}}N{{end}} {{.ImportPath}}' "${pkgs[@]}") > "$work/packages" \
  || die "go list failed for: ${pkgs[*]}"

status=0
: > "$work/plan"
while read -r kind path; do
  rel="${path#"$module"}"; rel="${rel#/}"; [ -n "$rel" ] || rel="."
  if [ "$kind" = N ]; then
    printf '?   \t%s\t[no test files]\n' "$path"
    continue
  fi
  bin="$(printf '%s' "$rel" | sed 's#/#__#g')"; [ "$bin" != "." ] || bin="_root"
  if ! (cd "$src" && GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go test -c -o "$work/bin/$bin.test" "$path") > "$work/build.log" 2>&1; then
    cat "$work/build.log"
    printf 'FAIL\t%s [build failed]\n' "$path"
    status=1
    continue
  fi
  printf '%s %s %s\n' "$path" "$rel" "$bin" >> "$work/plan"
done < "$work/packages"

# A few tests drive the real program as a child process and would build it
# with the go command, which the image does not have: build it here for them.
if grep -q "^$module/tools " "$work/plan"; then
  if ! (cd "$src" && GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go build -o "$work/bin/pogo" .) > "$work/build.log" 2>&1; then
    cat "$work/build.log"
    printf 'FAIL\t%s [build failed]\n' "$module"
    status=1
  fi
fi

# The runner inside the container: each package from its own directory.
flags=("-test.count=$count" "-test.timeout=$timeout")
[ -n "$run" ] && flags+=("-test.run=$run")
[ -n "$skip" ] && flags+=("-test.skip=$skip")
[ "$verbose" = 1 ] && flags+=("-test.v")
[ "$short" = 1 ] && flags+=("-test.short")
[ "$failfast" = 1 ] && flags+=("-test.failfast")
{
  echo 'set -u'
  printf 'flags=('; printf '%q ' "${flags[@]}"; echo ')'
  printf 'verbose=%s\n' "$verbose"
  cat <<'RUNNER'
failed=0
while read -r path rel bin; do
  [ -n "$path" ] || continue
  start=$(date +%s.%N)
  out=/tmp/pogo-test-output
  # Stdin from /dev/null, as under go test: a test that reads it must not
  # eat the rest of this list.
  ( cd "/work/src/$rel" && "/work/bin/$bin.test" "${flags[@]}" ) < /dev/null > "$out" 2>&1
  code=$?
  secs=$(awk -v s="$start" -v e="$(date +%s.%N)" 'BEGIN { printf "%.3f", e - s }')
  if [ $code -eq 0 ]; then
    if [ "$verbose" = 1 ]; then cat "$out"; fi
    printf 'ok  \t%s\t%ss\n' "$path" "$secs"
  else
    cat "$out"
    printf 'FAIL\t%s\t%ss\n' "$path" "$secs"
    failed=1
  fi
done < /work/plan
exit $failed
RUNNER
} > "$work/run.sh"

if [ -s "$work/plan" ]; then
  envflags=()
  for e in "${envs[@]+"${envs[@]}"}"; do envflags+=(-e "$e"); done
  set +e
  docker run --rm --pull=never --name "$name" --network none --init \
    --security-opt no-new-privileges:true --security-opt "seccomp=$work/seccomp.json" \
    --security-opt systempaths=unconfined --cap-drop ALL --read-only \
    --tmpfs /tmp:size=4g,exec --tmpfs "/home/pogo:size=1g,exec,uid=$uid,gid=$uid" \
    -v "$work:/work:ro" -w /tmp -e HOME=/home/pogo -e TMPDIR=/tmp -e SCOPE_REQUIRE_SANDBOX=1 \
    -e POGO_SUBAGENT_TEST_BINARY=/work/bin/pogo \
    "${envflags[@]+"${envflags[@]}"}" \
    --entrypoint /bin/bash "$image" /work/run.sh
  code=$?
  set -e
  [ $code -eq 0 ] || status=1
fi
[ $status -eq 0 ] || echo FAIL
exit $status
