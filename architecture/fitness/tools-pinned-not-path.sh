#!/usr/bin/env bash
# Rule: tools-pinned-not-path
# ADL: ASSERT [tools-pinned-not-path] kmoot runs only its pinned, checksum-checked helm and kind, or the program named in KUBEMOOT_HELM or KUBEMOOT_KIND used as given, and never one found on PATH, in five promises, each proven by the named tests passing. Promise 1, no lookup: no Go file outside the tests calls LookPath with helm or kind, by name or by the toolHelm and toolKind constants, and neither tool is a missing tool the machine must have; proven by TestNoCodeLooksForHelmOrKindOnPath and TestHelmAndKindAreNeverMissingTools. Promise 2, the resolver ignores a helm on PATH: with a helm on PATH the resolver answers with the cached pinned program, and a tool it does not pin keeps its name; proven by TestPinnedToolIgnoresAHelmOnPATH. Promise 3, a dry run runs neither: a whole dry run starts no program named helm or kind (a docker command that only mentions kind in its arguments does not count) and prints the pinned versions, and the dry-run runner refuses both; proven by TestDryRunRunsNeitherHelmNorKindAndNamesTheirVersions and TestDryRunRunnerBlocksOnlyThePinnedTools. Promise 4, an override is used as given, as an absolute path: a relative override is made absolute against the current directory before it is checked and run, so a bare name is never searched for on PATH, and the person's own program runs unchanged; proven by TestOverrideRunsAsAnAbsolutePath and TestOverrideIsAbsoluteAndABareNameNeverResolvesThroughPATH. Promise 5, every pin is an HTTPS URL with a SHA-256: for every tool and platform the URL starts with https:// and the checksum is 64 hexadecimal digits, both halves checked; proven by TestCompiledInPinsAreHTTPSAndWellFormed
# Generated from adl/ by prompts/generate-fitness.md. Regenerate; never hand-edit.
# Engine: go test on the named tests of each promise, after checking that each still exists. A test that was
# emptied, skipped or removed does not count: each named test must report PASS.
set -uo pipefail
# shellcheck source=lib/lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib/lib.sh"
arch_init tools-pinned-not-path "${1:-}"
install_dir=internal/install
cache_dir=internal/toolcache
log="$(mktemp)"
trap 'rm -f "${log}"' EXIT

# promise <number> <what it says> <file:Test> ...: each named test must exist, then all must pass.
promise() {
  local n="$1" what="$2" spec file name
  shift 2
  for spec in "$@"; do
    file="${spec%%:*}" name="${spec#*:}"
    grep -q "func ${name}(" "${file}" 2>/dev/null || arch_fail "promise ${n} (${what}): ${file} no longer holds ${name}"
  done
}

# run_promise <number> <what it says> <test name> ...: go test runs the names in both packages; each must report PASS.
run_promise() {
  local n="$1" what="$2" name pattern
  shift 2
  pattern="^($(IFS='|'; echo "$*"))\$"
  go test -short -count=1 -v -run "${pattern}" "./${install_dir}/" "./${cache_dir}/" >"${log}" 2>&1 ||
    arch_fail "promise ${n} (${what}): the named tests do not pass"
  for name in "$@"; do
    grep -q -- "^--- PASS: ${name} " "${log}" || arch_fail "promise ${n} (${what}): ${name} did not run and pass (a skipped or missing test does not count)"
  done
}

# Promise 1, no lookup.
promise 1 "no lookup" "${install_dir}/fetchedtools_test.go:TestNoCodeLooksForHelmOrKindOnPath" "${install_dir}/tools_test.go:TestHelmAndKindAreNeverMissingTools"
# Promise 2, the resolver ignores a helm on PATH.
promise 2 "the resolver ignores PATH" "${install_dir}/fetchedtools_test.go:TestPinnedToolIgnoresAHelmOnPATH"
# Promise 3, a dry run runs neither.
promise 3 "a dry run runs neither" "${install_dir}/fetchedtools_test.go:TestDryRunRunsNeitherHelmNorKindAndNamesTheirVersions" "${install_dir}/fetchedtools_test.go:TestDryRunRunnerBlocksOnlyThePinnedTools"
# Promise 4, an override is used as given, as an absolute path.
promise 4 "an override is used as given" "${install_dir}/fetchedtools_test.go:TestOverrideRunsAsAnAbsolutePath" "${cache_dir}/guard_test.go:TestOverrideIsAbsoluteAndABareNameNeverResolvesThroughPATH"
# Promise 5, every pin is an HTTPS URL with a SHA-256.
promise 5 "every pin is HTTPS with a SHA-256" "${cache_dir}/fetch_test.go:TestCompiledInPinsAreHTTPSAndWellFormed"

if [ "${FAILURES}" -eq 0 ]; then
  run_promise 1 "no lookup" TestNoCodeLooksForHelmOrKindOnPath TestHelmAndKindAreNeverMissingTools
  run_promise 2 "the resolver ignores PATH" TestPinnedToolIgnoresAHelmOnPATH
  run_promise 3 "a dry run runs neither" TestDryRunRunsNeitherHelmNorKindAndNamesTheirVersions TestDryRunRunnerBlocksOnlyThePinnedTools
  run_promise 4 "an override is used as given" TestOverrideRunsAsAnAbsolutePath TestOverrideIsAbsoluteAndABareNameNeverResolvesThroughPATH
  run_promise 5 "every pin is HTTPS with a SHA-256" TestCompiledInPinsAreHTTPSAndWellFormed
fi
arch_done
