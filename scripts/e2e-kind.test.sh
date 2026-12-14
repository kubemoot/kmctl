#!/usr/bin/env bash
# Tests for the exit-code contract of e2e-kind.sh, with stub tools so no cluster is made:
#   a chart with no Moot CRD exits 3 and prints "SKIP: <reason>" (never 0),
#   the chart version lands in E2E_TARGET_FILE as "kubemoot <version>" and in the job summary,
#   a missing tool exits 2.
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

[ "${failures}" = 0 ] || { echo "${failures} failed" >&2; exit 1; }
echo "all passed"
