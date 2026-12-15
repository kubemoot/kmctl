#!/usr/bin/env bash
# Tests install-kubectl.sh with a local file in place of dl.k8s.io: each system and machine picks its own
# download (kubectl.exe on Windows), a wrong file fails its pinned sum, an unknown system or machine is refused.
# Run: .github/scripts/test-install-kubectl.sh
set -euo pipefail

script="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/install-kubectl.sh"
work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT
failures=0
check() { if [ "$2" = "$3" ]; then echo "ok - $1"; else echo "not ok - $1: want [$2] got [$3]" >&2; failures=$((failures + 1)); fi; }

# The sums the script pins, read from it, so a changed table is tested as written.
sum_of() { sed -n "s/^kubectl_sum_$1=\"\\(.*\\)\"/\\1/p" "${script}"; }
sum_linux() { sum_of "linux_$1"; }
version="$(sed -n 's/^version="\(.*\)"/\1/p' "${script}")"
check "the table names a version" "yes" "$([ -n "${version}" ] && echo yes || echo no)"
check "the two sums differ" "yes" "$([ "$(sum_linux amd64)" != "$(sum_linux arm64)" ] && echo yes || echo no)"
all_sums="$(for p in linux_amd64 linux_arm64 darwin_amd64 darwin_arm64 windows_amd64 windows_arm64; do sum_of "${p}"; done)"
check "the table pins six platforms, each with a 64-digit sum" "6" "$(grep -cE '^[0-9a-f]{64}$' <<<"${all_sums}")"
check "the six sums are all different" "6" "$(sort -u <<<"${all_sums}" | wc -l | tr -d ' ')"

# A fake dl.k8s.io whose kubectl bytes hash to the pinned sum cannot be made, so a run with the real sum is only
# possible against the real file: the tests use the failure path, and the choice of URL, which the fake records.
base="${work}/dl"
mkdir -p "${base}/${version}/bin/linux/amd64" "${base}/${version}/bin/linux/arm64"
printf 'not kubectl\n' >"${base}/${version}/bin/linux/amd64/kubectl"
printf 'not kubectl either\n' >"${base}/${version}/bin/linux/arm64/kubectl"
mkdir -p "${work}/bin"
# The other systems: darwin and windows (kubectl.exe) fetch their own file, and a wrong one is refused the same way.
for os in darwin windows; do
  exe=""
  if [ "${os}" = windows ]; then exe=".exe"; fi
  for arch in amd64 arm64; do
    mkdir -p "${base}/${version}/bin/${os}/${arch}"
    printf 'not kubectl %s %s\n' "${os}" "${arch}" >"${base}/${version}/bin/${os}/${arch}/kubectl${exe}"
  done
  for m in x86_64 arm64; do
    rc=0
    out="$(KUBECTL_OS="${os}" KUBECTL_MACHINE="${m}" KUBECTL_BASE="file://${base}" "${script}" "${work}/bin" 2>&1)" || rc=$?
    check "${os} ${m}: a file that is not the pinned kubectl is refused (exit 64)" "64" "${rc}"
    check "${os} ${m}: the refusal names the sum" "1" "$(grep -c 'does not match its pinned sha256' <<<"${out}")"
  done
done
check "a system that has no pinned kubectl is refused" "64" "$(KUBECTL_OS=plan9 "${script}" "${work}/bin" >/dev/null 2>&1; echo $?)"
check "a Windows runner's machine name AMD64 is amd64" "1" \
  "$(KUBECTL_OS=windows KUBECTL_MACHINE=AMD64 KUBECTL_BASE="file://${base}" "${script}" "${work}/bin" 2>&1 | grep -c 'for amd64 does not match' || true)"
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
