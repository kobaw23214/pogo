#!/usr/bin/env bash
# Removes everything the acceptance suite created in Docker: the names that begin
# with ACCEPT_PREFIX (claude-accept- unless it is set).
#   down.sh [--stack core|product|all] [--keep-images]
exec python3 "$(cd "$(dirname "$0")" && pwd)/env.py" down "$@"
