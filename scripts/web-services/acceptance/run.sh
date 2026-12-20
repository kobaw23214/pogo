#!/usr/bin/env bash
# Runs the acceptance items; see run.py and README.md.
exec python3 "$(cd "$(dirname "$0")" && pwd)/run.py" "$@"
