#!/bin/sh
# Independent network with no external gateway, no user data or credentials.
set -eu
cd "$(dirname "$0")/.."
image="${1:-pogo-plugin-runtime:integration-test}"
if [ "$#" -eq 0 ]; then docker build -t "$image" .; fi
network="pogo-runtime-net-arli-$$"
mock=""
runtime=""
cleanup() {
  if [ -n "$runtime" ]; then docker rm -fv "$runtime" >/dev/null; fi
  if [ -n "$mock" ]; then docker rm -fv "$mock" >/dev/null; fi
  docker network rm "$network" >/dev/null
}
docker network create --internal "$network" >/dev/null
trap cleanup EXIT
mock=$(docker run -d --network "$network" --network-alias pogo-runtime-mock-arli --read-only \
  --cap-drop ALL --security-opt no-new-privileges:true \
  -v "$PWD/test/mock.mjs:/mock.mjs:ro" --entrypoint node "$image" /mock.mjs)
case "${2:-standard}" in
  standard) set -- --security-opt systempaths=unconfined ;;
  masked-proc) set -- ;; # Leave Docker's default masked system paths in place.
  *) echo "Expected standard or masked-proc" >&2; exit 2 ;;
esac
runtime=$(docker run -d --init --network "$network" --read-only --cap-drop ALL \
  --security-opt no-new-privileges:true --security-opt "seccomp=$PWD/../seccomp-bwrap.json" \
  "$@" --tmpfs /tmp:rw,nosuid,noexec,nodev,size=512m \
  --mount type=volume,dst=/run/pogo-plugins --mount type=volume,dst=/var/lib/pogo-plugins \
  --pids-limit 128 --cpus 2 --memory 1g -v "$PWD/test/client.mjs:/client.mjs:ro" -v "$PWD/test/zip.mjs:/zip.mjs:ro" "$image")
for _ in 1 2 3 4 5; do
  docker exec "$runtime" test -S /run/pogo-plugins/runtime.sock && break
  sleep 1
done
if ! docker exec "$runtime" node /client.mjs; then
  docker logs "$runtime"
  docker logs "$mock"
  exit 1
fi
