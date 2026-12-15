#!/usr/bin/env bash
# Removes every copy of the named programs from PATH (the first copy found, up to five times each) and fails when a
# copy remains: a hosted runner's own kind and helm must not be what the end-to-end test runs.
# Usage: remove-from-path.sh TOOL...      Env: SUDO (default sudo; a test sets it empty)
set -euo pipefail

sudo_cmd="${SUDO-sudo}"
[ "$#" -gt 0 ] || { echo "usage: remove-from-path.sh TOOL..." >&2; exit 64; }
for t in "$@"; do
  for _ in 1 2 3 4 5; do
    p="$(command -v "${t}" || true)"
    [ -n "${p}" ] || break
    ${sudo_cmd} rm -f "${p}" || true
  done
  if p="$(command -v "${t}" || true)"; [ -n "${p}" ]; then
    echo "::error::${t} is still on PATH at ${p}" >&2
    exit 1
  fi
done
