#!/usr/bin/env bash
# Tests for e2e-target.sh, and for the candidate pick it relies on: the newest
# operator-chart-vX.Y.Z-rc.N tag, by version order (rc.10 above rc.9), from a throwaway repository.
# Run: bash .github/scripts/test-e2e-target.sh   (RELEASE_LIB and REQUIRE_PICK=1 add the candidate pick)
set -euo pipefail

script="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/e2e-target.sh"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
failures=0
prefix=operator-chart-v
none=",rc_tag=,version="
candidate=mode=candidate

pass() { echo "ok - $1"; }
fail() {
  echo "not ok - $1 (got: $2)" >&2
  failures=$((failures + 1))
}
expect() { # NAME WANT GOT
  if [ "$2" = "$3" ]; then pass "$1"; else fail "$1" "$3"; fi
}
target() { "${script}" "$@" | paste -sd, -; }

expect "empty means the newest candidate" "${candidate},rc_tag=latest,version=" "$(target "" "")"
expect "an rc pins that candidate" "${candidate},rc_tag=${prefix}0.99.0-rc.7,version=" "$(target 0.99.0-rc.7 "")"
expect "a final pins the published chart" "mode=published${none}0.97.0" "$(target 0.97.0 "")"
expect "final means the newest published final" "mode=published${none}" "$(target final "")"
expect "a chart overrides the version" "mode=custom${none}" "$(target 0.97.0 "oci://example/chart 1.0.0")"

for bad in "v0.99.0" "0.99" "0.99.0-rc" "0.99.0-beta.1" "0.99.0; rm"; do
  rc=0
  "${script}" "${bad}" "" >/dev/null 2>&1 || rc=$?
  expect "refuses '${bad}'" 64 "${rc}"
done

# The candidate pick: the release helpers' own function, on a repository with out-of-order tags.
lib="${RELEASE_LIB:-}"
if [ -n "${lib}" ] && [ -f "${lib}" ]; then
  git init -q "${work}/repo"
  cd "${work}/repo"
  git -c user.name=t -c user.email=t@example.com commit -q --allow-empty -m init
  head="$(git rev-parse HEAD)"
  for t in 0.98.0 0.99.0-rc.9 0.99.0-rc.10 0.99.0-rc.2; do git tag "${prefix}${t}"; done
  git tag agent-v1.0.0-rc.50
  # shellcheck source=/dev/null
  source "${lib}"
  expect "the newest candidate is rc.10, not rc.9" "${prefix}0.99.0-rc.10" "$(rl_latest_rc "${prefix}" "${head}")"
elif [ "${REQUIRE_PICK:-}" = 1 ]; then
  fail "the candidate pick needs RELEASE_LIB" "unset"
else
  echo "note: the candidate pick is tested in the Staging candidate job (RELEASE_LIB, REQUIRE_PICK=1)"
fi

[ "${failures}" = 0 ] || { echo "${failures} failed" >&2; exit 1; }
echo "all passed"
