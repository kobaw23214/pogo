#!/usr/bin/env bash
# Starts the isolated acceptance environment from this checkout.
#   up.sh [--stack core|product|all] [--rev COMMIT] [--java yes|no|broken]
# Run again on a running environment it replaces the programs and keeps the
# websites, their data and their addresses, the way an upgrade does.
exec python3 "$(cd "$(dirname "$0")" && pwd)/env.py" up "$@"
