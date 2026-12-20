#!/bin/sh
# Online test downloads is-odd and its transitive npm dependency, plus
# digest-pinned Debian tools. Offline test starts from a new empty volume.
set -eu
cd "$(dirname "$0")/.."
image=${1:-pogo-plugin-runtime:integration-test}
dir=$(mktemp -d)
trap 'rm -f "$dir/plugin.zip"; rmdir "$dir"' EXIT
run_test() {
  docker run --rm --init --read-only --cap-drop ALL --security-opt no-new-privileges:true \
    --security-opt "seccomp=$PWD/../seccomp-bwrap.json" --security-opt systempaths=unconfined \
    --tmpfs /tmp:rw,nosuid,noexec,nodev,size=512m --mount type=volume,dst=/var/lib/pogo-plugins \
    --cpus 2 --memory 1g -v "$PWD/test:/checks:ro" --entrypoint node "$@"
}
run_test "$image" /checks/roundtrip.mjs "${2:-npm}" > "$dir/plugin.zip"
run_test --network none -v "$dir/plugin.zip:/tmp/import.zip:ro" "$image" /checks/roundtrip.mjs offline
