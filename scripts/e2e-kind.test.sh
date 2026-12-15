#!/usr/bin/env bash
# Tests for the exit-code contract of e2e-kind.sh, with stub tools so no cluster is made:
#   a chart with no Moot CRD exits 3 and prints "SKIP: <reason>" (never 0),
#   the chart version lands in E2E_TARGET_FILE as "kubemoot <version>" and in the job summary,
#   a missing tool exits 2,
#   with E2E_PINNED_TOOLS=1 a helm or kind on PATH exits 2,
#   the architecture checks (a node, a loaded image) pass for the machine's own architecture and fail for another.
# Run: scripts/e2e-kind.test.sh
set -euo pipefail

script="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/e2e-kind.sh"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
failures=0

pass() { echo "ok - $1"; }
fail() {
  echo "not ok - $1" >&2
  failures=$((failures + 1))
}

# check NAME COMMAND...: pass when COMMAND succeeds.
check() {
  local name="$1"
  shift
  if "$@"; then pass "${name}"; else fail "${name}"; fi
}

# stub_tools DIR CRDS: kind, kubectl, docker, go and a helm that reports chart version 0.97.0 and CRDS.
stub_tools() {
  local dir="$1" crds="$2" t
  mkdir -p "${dir}"
  for t in kind kubectl docker go; do printf '#!/bin/sh\nexit 0\n' >"${dir}/${t}"; done
  cat >"${dir}/helm" <<STUB
#!/bin/sh
case "\$1 \$2" in
  "show chart") printf 'name: kubemoot-operator\nversion: 0.97.0\n' ;;
  "show crds") printf '%s\n' '${crds}' ;;
esac
STUB
  chmod +x "${dir}"/*
}

# run_script DIR: run the script with only the stubs and system tools on PATH; sets rc and out.
run_script() {
  rc=0
  out="$(PATH="$1:/usr/bin:/bin" KMOOT_BIN=/bin/true E2E_TARGET_FILE="${work}/target.txt" \
    GITHUB_STEP_SUMMARY="${work}/summary.md" "${script}" 2>&1)" || rc=$?
}

summary="${work}/summary.md"
target="${work}/target.txt"
: >"${summary}"
stub_tools "${work}/old" "kind: CustomResourceDefinition"
run_script "${work}/old"
check "no Moot CRD exits 3 (got ${rc})" test "${rc}" = 3
check "the skip says SKIP: and the reason" grep -q '^SKIP: .*no Moot CRD' <<<"${out}"
check "a skip still records the target" test "$(cat "${target}")" = "kubemoot 0.97.0"
check "the job summary names the target" grep -q 'Kubemoot chart 0.97.0' "${summary}"
check "the job summary names the skip" grep -q 'SKIPPED' "${summary}"

# A chart with the Moot CRD passes the check and goes on to make a cluster, which the stub kind does
# not: the contract here is only that the gate does not skip.
stub_tools "${work}/new" "name: moots.kubemoot.ai"
run_script "${work}/new"
check "a chart with the Moot CRD is not skipped" test "$(grep -c '^SKIP: ' <<<"${out}")" = 0

rc=0
PATH="${work}/empty:/usr/bin:/bin" "${script}" >/dev/null 2>&1 || rc=$?
check "a missing tool exits 2 (got ${rc})" test "${rc}" = 2

# E2E_PINNED_TOOLS=1: the runner's own helm or kind on PATH is refused before anything else runs.
for tool in helm kind; do
  rc=0
  out="$(PATH="${work}/new:/usr/bin:/bin" E2E_PINNED_TOOLS=1 KMOOT_BIN=/bin/true "${script}" 2>&1)" || rc=$?
  case "${tool}" in helm) ;; kind) mv "${work}/new/helm" "${work}/helm.keep" ;; esac
  check "${tool} on PATH with E2E_PINNED_TOOLS=1 exits 2 (got ${rc})" test "${rc}" = 2
  check "the refusal names ${tool}" grep -q "e2e: .* is on PATH" <<<"${out}"
done
[ ! -e "${work}/helm.keep" ] || mv "${work}/helm.keep" "${work}/new/helm"

# The architecture checks, taken from the script itself: a stub uname, kubectl and docker answer.
arch_fns="${work}/arch-fns.sh"
{
  sed -n '/^machine_arch() {/,/^}/p' "${script}"
  sed -n '/^check_architecture() {/,/^}/p' "${script}"
  sed -n '/^check_image_platform() {/,/^}/p' "${script}"
} >"${arch_fns}"
check "the script holds the three architecture functions" test "$(grep -c '^[a-z_]*() {' "${arch_fns}")" = 3

# arch_run MACHINE NODES IMAGE_PLATFORM FUNCTION...: run a function with a machine, nodes and image of those architectures.
arch_run() {
  local machine="$1" nodes="$2" image="$3"
  shift 3
  mkdir -p "${work}/arch-bin"
  printf '#!/bin/sh\necho %s\n' "${machine}" >"${work}/arch-bin/uname"
  printf '#!/bin/sh\nprintf "%%s\\n" %s\n' "${nodes}" >"${work}/arch-bin/kubectl"
  printf '#!/bin/sh\necho %s\n' "${image}" >"${work}/arch-bin/docker"
  chmod +x "${work}"/arch-bin/*
  rc=0
  out="$(PATH="${work}/arch-bin:/usr/bin:/bin" bash -c 'summary() { :; }; fail() { echo "e2e FAILED: $*" >&2; exit 1; }; source "$1"; shift; "$@"' _ "${arch_fns}" "$@" 2>&1)" || rc=$?
}
arch_run x86_64 amd64 linux/amd64 machine_arch
check "x86_64 is amd64" test "${out}" = amd64
arch_run aarch64 arm64 linux/arm64 machine_arch
check "aarch64 is arm64" test "${out}" = arm64
arch_run aarch64 arm64 linux/arm64 check_architecture
check "an arm64 node on an arm64 machine passes" test "${rc}" = 0
check "the check prints uname -m and the nodes" grep -q 'uname -m aarch64, nodes: arm64' <<<"${out}"
arch_run aarch64 amd64 linux/arm64 check_architecture
check "an amd64 node on an arm64 machine fails" test "${rc}" = 1
check "the failure says the cluster is not native" grep -q 'not native to this runner' <<<"${out}"
arch_run x86_64 "amd64 arm64" linux/amd64 check_architecture
check "any node of another architecture fails" test "${rc}" = 1
arch_run x86_64 "" linux/amd64 check_architecture
check "no node architecture fails" test "${rc}" = 1
arch_run aarch64 arm64 linux/arm64 check_image_platform ghcr.io/kubemoot/x:1
check "an arm64 image on an arm64 machine passes" test "${rc}" = 0
check "the image check names the platform" grep -q 'ghcr.io/kubemoot/x:1 is linux/arm64' <<<"${out}"
arch_run aarch64 arm64 linux/amd64 check_image_platform ghcr.io/kubemoot/x:1
check "an amd64 image on an arm64 machine fails" test "${rc}" = 1
check "the failure names both platforms" grep -q 'is linux/amd64, this machine is linux/arm64' <<<"${out}"

[ "${failures}" = 0 ] || { echo "${failures} failed" >&2; exit 1; }
echo "all passed"
