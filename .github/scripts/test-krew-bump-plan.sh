#!/usr/bin/env bash
# Tests krew-bump-plan.sh: when Publish Release opens the krew-index version bump.
# Usage: bash .github/scripts/test-krew-bump-plan.sh   (exit 0 = all passed)
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
script="${here}/krew-bump-plan.sh"
failures=0
check() { if [ "$2" = "$3" ]; then echo "ok   $1"; else echo "FAIL $1: want [$2] got [$3]"; failures=$((failures + 1)); fi; }
run_of() { bash "${script}" "$@" | sed -n 's/^run=//p'; }
reason_of() { bash "${script}" "$@" | sed -n 's/^reason=//p'; }

check "a real run of a final tag with krew_bump runs the bot" "true" "$(run_of false true v0.99.0)"
check "krew_bump false (the default) does not run it" "false" "$(run_of false false v0.99.0)"
check "the reason names the first manual pull request" "1" "$(reason_of false false v0.99.0 | grep -c 'first krew-index pull request')"
check "a dry run never runs it, even with krew_bump" "false" "$(run_of true true v0.99.0)"
check "the dry-run reason says so" "a dry run never opens a krew-index pull request" "$(reason_of true true v0.99.0)"
for tag in v0.99.0-rc.1 v0.99.0-rc.12 v1.0.0-beta v0.99 0.99.0 v0.99.0.1 v0.99.0+build "" latest; do
  check "tag [${tag}] is not a final release" "false" "$(run_of false true "${tag}")"
done
check "the reason names a tag that is not final" "1" "$(reason_of false true v0.99.0-rc.1 | grep -c 'is not a final vX.Y.Z')"
check "a double-digit final tag runs" "true" "$(run_of false true v10.20.30)"
check "a dry run with krew_bump false and an rc tag is not run" "false" "$(run_of true false v0.99.0-rc.1)"
check "a bad dry_run flag is a usage error" 64 "$(bash "${script}" maybe true v1.0.0 >/dev/null 2>&1 && echo 0 || echo $?)"
check "a bad krew_bump flag is a usage error" 64 "$(bash "${script}" false "" v1.0.0 >/dev/null 2>&1 && echo 0 || echo $?)"
check "no arguments is a usage error" 64 "$(bash "${script}" >/dev/null 2>&1 && echo 0 || echo $?)"

[ "${failures}" -eq 0 ] || { echo "${failures} failed"; exit 1; }
echo "all passed"
