#!/usr/bin/env bash
# Tests of the checks themselves: the ADL linter, the traceability check and the fixture runner
# must reject what they are meant to reject.
# Usage: verify/test-verify.sh    exit 0 = every case behaved
set -uo pipefail
arch="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
repo="$(cd "${arch}/.." && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT
failures=0 n=0

expect() { # name, want (pass|fail), command...
  local name="$1" want="$2"
  shift 2
  n=$((n + 1))
  if "$@" >"${work}/log" 2>&1; then got=pass; else got=fail; fi
  if [ "${got}" = "${want}" ]; then echo "ok   ${name}"; else
    echo "FAIL ${name}: wanted ${want}, got ${got}" >&2; sed 's/^/       /' "${work}/log" >&2; failures=$((failures + 1)); fi
}

# --- the linter ---
adl() { # dir, content: one component with the given body
  mkdir -p "$1"; printf '%s\n' "$2" >"$1/t.adl"
}
head_lines='DEFINE COMPONENT t
DESCRIPTION a test component
PATHS scripts'
expect "lint accepts the real ADL" pass bash "${arch}/verify/lint-adl.sh"
adl "${work}/ok" "${head_lines}
ASSERT [one] a rule
WHEN [two] a state THEN an action
NEVER [three] a thing
CHECKED IN kubemoot"
expect "lint accepts every keyword" pass bash "${arch}/verify/lint-adl.sh" "${work}/ok" "${repo}"
adl "${work}/dup" "${head_lines}
ASSERT [one] a rule
NEVER [one] another rule"
expect "lint rejects a duplicate id" fail bash "${arch}/verify/lint-adl.sh" "${work}/dup" "${repo}"
adl "${work}/nopaths" "DEFINE COMPONENT t
DESCRIPTION a test component
ASSERT [one] a rule"
expect "lint rejects a rule without PATHS" fail bash "${arch}/verify/lint-adl.sh" "${work}/nopaths" "${repo}"
adl "${work}/gone" "DEFINE COMPONENT t
DESCRIPTION a test component
PATHS does/not/exist
ASSERT [one] a rule"
expect "lint rejects a component that does not exist" fail bash "${arch}/verify/lint-adl.sh" "${work}/gone" "${repo}"
adl "${work}/dash" "${head_lines}
ASSERT [one] a rule $(printf '\342\200\224') with a dash"
expect "lint rejects an em dash" fail bash "${arch}/verify/lint-adl.sh" "${work}/dash" "${repo}"
adl "${work}/nothen" "${head_lines}
WHEN [one] a state and no action"
expect "lint rejects WHEN without THEN" fail bash "${arch}/verify/lint-adl.sh" "${work}/nothen" "${repo}"
adl "${work}/repo" "${head_lines}
ASSERT [one] a rule
CHECKED IN nowhere"
expect "lint rejects an unknown repository" fail bash "${arch}/verify/lint-adl.sh" "${work}/repo" "${repo}"
adl "${work}/badid" "${head_lines}
ASSERT [Bad_Id] a rule"
expect "lint rejects a malformed id" fail bash "${arch}/verify/lint-adl.sh" "${work}/badid" "${repo}"
adl "${work}/noid" "${head_lines}
ASSERT a rule with no id"
expect "lint rejects a rule without an id" fail bash "${arch}/verify/lint-adl.sh" "${work}/noid" "${repo}"
adl "${work}/norule" "${head_lines}"
expect "lint rejects a component with no rule" fail bash "${arch}/verify/lint-adl.sh" "${work}/norule" "${repo}"
adl "${work}/junk" "${head_lines}
ASSERT [one] a rule
this is prose"
expect "lint rejects an unknown statement" fail bash "${arch}/verify/lint-adl.sh" "${work}/junk" "${repo}"

# --- traceability, on a copy of this directory ---
copy() { rm -rf "${work}/arch"; mkdir "${work}/arch"; cp -r "${arch}/adl" "${arch}/fitness" "${arch}/fixtures" "${work}/arch/"; }
copy
expect "traceability accepts the real tree" pass bash "${arch}/verify/traceability.sh"
rm "${work}/arch/fitness/memory-kmctl-commands.sh"
expect "traceability rejects a rule with no function" fail bash "${arch}/verify/traceability.sh" "${work}/arch"
copy; sed -i 's/^# Rule: .*/# Rule: no-such-rule/' "${work}/arch/fitness/memory-kmctl-commands.sh"
expect "traceability rejects a function naming no rule" fail bash "${arch}/verify/traceability.sh" "${work}/arch"
copy; sed -i 's/^# ADL: .*/# ADL: NEVER [memory-kmctl-commands] something softer/' "${work}/arch/fitness/memory-kmctl-commands.sh"
expect "traceability rejects a stale quote of the ADL" fail bash "${arch}/verify/traceability.sh" "${work}/arch"
copy; rm -r "${work}/arch/fixtures/memory-kmctl-commands"
expect "traceability rejects a rule with no violation fixture" fail bash "${arch}/verify/traceability.sh" "${work}/arch"
copy; cp "${work}/arch/fitness/memory-kmctl-commands.sh" "${work}/arch/fitness/extra.sh"
expect "traceability rejects a function that is not named for its rule" fail bash "${arch}/verify/traceability.sh" "${work}/arch"
copy; mkdir -p "${work}/arch/fixtures/orphan/c"
expect "traceability rejects a fixture of no rule" fail bash "${arch}/verify/traceability.sh" "${work}/arch"

# --- the fixtures runner rejects a function that passes its own violation ---
copy; printf '#!/usr/bin/env bash\n# Rule: memory-kmctl-commands\n# ADL: x\necho PASS\nexit 0\n' >"${work}/arch/fitness/memory-kmctl-commands.sh"
mkdir -p "${work}/arch/verify"; cp "${arch}/verify/run-fixtures.sh" "${work}/arch/verify/"
find "${work}/arch/fixtures" -mindepth 1 -maxdepth 1 ! -name memory-kmctl-commands -exec rm -rf {} +
expect "fixtures reject a function that passes its violation" fail bash "${work}/arch/verify/run-fixtures.sh" "${work}/arch"

copy; printf '#!/usr/bin/env bash\n# Rule: memory-kmctl-commands\n# ADL: x\necho "FAIL [memory-kmctl-commands] it does not build" >&2\nexit 1\n' >"${work}/arch/fitness/memory-kmctl-commands.sh"
mkdir -p "${work}/arch/verify"; cp "${arch}/verify/run-fixtures.sh" "${work}/arch/verify/"
find "${work}/arch/fixtures" -mindepth 1 -maxdepth 1 ! -name memory-kmctl-commands -exec rm -rf {} +
find "${work}/arch/fixtures/memory-kmctl-commands" -mindepth 1 -maxdepth 1 ! -name import-command-removed -exec rm -rf {} +
case_expect="${work}/arch/fixtures/memory-kmctl-commands/import-command-removed/.expect"
echo "it does not build" >"${case_expect}"
expect "fixtures accept a failure that is the one the case names" pass bash "${work}/arch/verify/run-fixtures.sh" "${work}/arch"
echo "the import command is gone" >"${case_expect}"
expect "fixtures reject a failure for another reason than the case names" fail bash "${work}/arch/verify/run-fixtures.sh" "${work}/arch"

if [ "${failures}" -gt 0 ]; then echo "test-verify: ${failures} of ${n} cases failed" >&2; exit 1; fi
echo "test-verify: all ${n} cases behaved"
