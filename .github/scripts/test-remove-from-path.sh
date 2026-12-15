#!/usr/bin/env bash
# Tests remove-from-path.sh with fake programs in directories on a private PATH.
set -euo pipefail
script="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/remove-from-path.sh"
work="$(mktemp -d)"
trap 'chmod -R u+w "${work}"; rm -rf "${work}"' EXIT
failures=0
check() { if [ "$2" = "$3" ]; then echo "ok - $1"; else echo "not ok - $1: want [$2] got [$3]" >&2; failures=$((failures + 1)); fi; }
base="/usr/bin:/bin"

mkdir -p "${work}/a" "${work}/b"
for d in a b; do for t in kind helm; do printf '#!/bin/sh\n' >"${work}/${d}/${t}"; chmod +x "${work}/${d}/${t}"; done; done
rc=0
PATH="${work}/a:${work}/b:${base}" SUDO='' bash "${script}" kind helm >/dev/null 2>&1 || rc=$?
check "copies in two directories are all removed (exit 0)" "0" "${rc}"
check "nothing is left" "0" "$(find "${work}/a" "${work}/b" -type f | wc -l | tr -d ' ')"

rc=0
PATH="${work}/a:${base}" SUDO='' bash "${script}" kind helm >/dev/null 2>&1 || rc=$?
check "a program that is not there is fine" "0" "${rc}"

# A copy that cannot be removed fails the run.
mkdir -p "${work}/c"
printf '#!/bin/sh\n' >"${work}/c/kind"; chmod +x "${work}/c/kind"; chmod a-w "${work}/c"
rc=0
out="$(PATH="${work}/c:${base}" SUDO='' bash "${script}" kind 2>&1)" || rc=$?
if [ "$(id -u)" = 0 ]; then echo "ok - (root can remove it; skipped)"; else
  check "a copy that remains fails (exit 1)" "1" "${rc}"
  check "the failure names the copy" "1" "$(grep -c 'kind is still on PATH at' <<<"${out}")"
fi
rc=0
bash "${script}" >/dev/null 2>&1 || rc=$?
check "no tool is a usage error" "64" "${rc}"
[ "${failures}" -eq 0 ] || exit 1
echo "all passed"
