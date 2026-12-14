#!/usr/bin/env bash
# Rule: tools-pinned-not-path
# ADL: ASSERT [tools-pinned-not-path] kmoot runs only its pinned, checksum-checked helm and kind, or the program named in KUBEMOOT_HELM or KUBEMOOT_KIND used as given, and never runs one found on PATH (finding one only to mention it is allowed), in five promises, each proven by the named tests passing. Promise 1, never run from PATH: no Go file outside the tests calls LookPath with helm or kind, by name or by the toolHelm and toolKind constants, and neither tool is a missing tool the machine must have; a helm or kind found on PATH is only mentioned, in one plan line that names the pinned version and the override variable and no version of the local copy, never run, and not mentioned when the override variable is set; the first half (no lookup, no requirement) is proven by TestNoCodeLooksForHelmOrKindOnPath and TestHelmAndKindAreNeverMissingTools, the second half (the mention, and that a decoy on PATH is never run) by TestHelmAndKindOnPATHAreMentionedAndNeverExecuted and TestNoNoteForAToolTheEnvironmentVariableNames. Promise 2, the resolver ignores a helm on PATH: with a helm on PATH the resolver answers with the cached pinned program, and a tool it does not pin keeps its name; proven by TestPinnedToolIgnoresAHelmOnPATH. Promise 3, a dry run runs neither: a whole dry run starts no program named helm or kind (a docker command that only mentions kind in its arguments does not count) and prints the pinned versions, and the dry-run runner refuses both; proven by TestDryRunRunsNeitherHelmNorKindAndNamesTheirVersions and TestDryRunRunnerBlocksOnlyThePinnedTools. Promise 4, an override is used as given, as an absolute path: a relative override is made absolute against the current directory before it is checked and run, so a bare name is never searched for on PATH, and the person's own program runs unchanged; proven by TestOverrideRunsAsAnAbsolutePath and TestOverrideIsAbsoluteAndABareNameNeverResolvesThroughPATH. Promise 5, every pin is an HTTPS URL with a SHA-256: for every tool and platform the URL starts with https:// and the checksum is 64 hexadecimal digits, both halves checked; proven by TestCompiledInPinsAreHTTPSAndWellFormed
# Generated from adl/ by prompts/generate-fitness.md. Regenerate; never hand-edit.
# Engine: grep over the non-test Go files for a LookPath of helm or kind, then, for each named test,
# grep that it still exists and go test -run it, requiring a PASS line (a skipped or missing test fails).
# Every failure names its promise ("promise N").
set -uo pipefail
# shellcheck source=lib/lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib/lib.sh"
arch_init tools-pinned-not-path "${1:-}"

# test:promise
tests="TestNoCodeLooksForHelmOrKindOnPath:1 TestHelmAndKindAreNeverMissingTools:1
  TestHelmAndKindOnPATHAreMentionedAndNeverExecuted:1 TestNoNoteForAToolTheEnvironmentVariableNames:1
  TestPinnedToolIgnoresAHelmOnPATH:2
  TestDryRunRunsNeitherHelmNorKindAndNamesTheirVersions:3 TestDryRunRunnerBlocksOnlyThePinnedTools:3
  TestOverrideRunsAsAnAbsolutePath:4 TestOverrideIsAbsoluteAndABareNameNeverResolvesThroughPATH:4
  TestCompiledInPinsAreHTTPSAndWellFormed:5"

# Promise 1, no lookup: no non-test Go file calls LookPath with helm or kind, by name or by constant.
while IFS= read -r hit; do
  [ -z "${hit}" ] || arch_fail "promise 1: a lookup of helm or kind on PATH outside the tests: ${hit}"
done <<<"$(find internal -name '*.go' ! -name '*_test.go' -exec grep -Hn 'LookPath(.*\("helm"\|"kind"\|toolHelm\|toolKind\)' {} + 2>/dev/null)"

# Every named test must still exist; remember the package directory that holds each.
declare -A pkg_tests
for pair in ${tests}; do
  t="${pair%%:*}"
  file="$(grep -rl --include='*_test.go' "func ${t}(" internal 2>/dev/null | head -n 1)"
  if [ -z "${file}" ]; then
    arch_fail "promise ${pair##*:}: the test ${t} no longer exists"
    continue
  fi
  d="$(dirname "${file}")"
  pkg_tests[${d}]="${pkg_tests[${d}]:-} ${pair}"
done

# Each named test must run and report PASS.
if [ "${FAILURES}" -eq 0 ]; then
  log="$(mktemp)"
  trap 'rm -f "${log}"' EXIT
  for d in "${!pkg_tests[@]}"; do
    names=""
    for pair in ${pkg_tests[${d}]}; do names="${names}|${pair%%:*}"; done
    go test -short -count=1 -v -run "^(${names#|})\$" "./${d}/" >"${log}" 2>&1
    for pair in ${pkg_tests[${d}]}; do
      grep -q -- "^--- PASS: ${pair%%:*} " "${log}" || arch_fail "promise ${pair##*:}: ${pair%%:*} did not run and pass in ${d} (a skipped, failing or missing test does not count)"
    done
  done
fi
arch_done
