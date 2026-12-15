#!/usr/bin/env bash
# Tests install-kubectl.sh with a local file in place of dl.k8s.io: each machine picks its own
# architecture's download, a wrong file fails its pinned sum, an unknown machine is refused.
# Run: .github/scripts/test-install-kubectl.sh
set -euo pipefail

script="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/install-kubectl.sh"
work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT
failures=0
check() { if [ "$2" = "$3" ]; then echo "ok - $1"; else echo "not ok - $1: want [$2] got [$3]" >&2; failures=$((failures + 1)); fi; }

# The sums the script pins, read from it, so a changed table is tested as written.
sum_of() { sed -n "s/^sum_$1=\"\\(.*\\)\"/\\1/p" "${script}"; }
version="$(sed -n 's/^version="\(.*\)"/\1/p' "${script}")"
check "the table names a version" "yes" "$([ -n "${version}" ] && echo yes || echo no)"
check "the two sums differ" "yes" "$([ "$(sum_of amd64)" != "$(sum_of arm64)" ] && echo yes || echo no)"

# A fake dl.k8s.io whose kubectl bytes hash to the pinned sum cannot be made, so a run with the real sum is only
# possible against the real file: the tests use the failure path, and the choice of URL, which the fake records.
base="${work}/dl"
mkdir -p "${base}/${version}/bin/linux/amd64" "${base}/${version}/bin/linux/arm64"
printf 'not kubectl\n' >"${base}/${version}/bin/linux/amd64/kubectl"
printf 'not kubectl either\n' >"${base}/${version}/bin/linux/arm64/kubectl"
mkdir -p "${work}/bin"
for m in x86_64 aarch64; do
  rc=0
  out="$(KUBECTL_MACHINE="${m}" KUBECTL_BASE="file://${base}" "${script}" "${work}/bin" 2>&1)" || rc=$?
  check "${m}: a file that is not the pinned kubectl is refused (exit 64)" "64" "${rc}"
  check "${m}: the refusal names the sum" "1" "$(grep -c 'does not match its pinned sha256' <<<"${out}")"
done
check "the refusal names the architecture of an arm64 machine" "1" \
  "$(KUBECTL_MACHINE=aarch64 KUBECTL_BASE="file://${base}" "${script}" "${work}/bin" 2>&1 | grep -c 'for arm64 does not match' || true)"
check "the refusal names the architecture of an amd64 machine" "1" \
  "$(KUBECTL_MACHINE=x86_64 KUBECTL_BASE="file://${base}" "${script}" "${work}/bin" 2>&1 | grep -c 'for amd64 does not match' || true)"
check "nothing is installed after a refusal" "0" "$(find "${work}/bin" -type f | wc -l | tr -d ' ')"

rc=0
out="$(KUBECTL_MACHINE=s390x "${script}" "${work}/bin" 2>&1)" || rc=$?
check "an unknown machine is refused (exit 64)" "64" "${rc}"
check "the refusal names the machine" "1" "$(grep -c 'no pinned kubectl for machine s390x' <<<"${out}")"

[ "${failures}" -eq 0 ] || { echo "${failures} failed" >&2; exit 1; }
echo "all passed"
