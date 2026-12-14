#!/usr/bin/env bash
# Rule: tools-pinned-not-path
# ADL: ASSERT [tools-pinned-not-path] kmoot runs only its pinned, checksum-checked helm and kind, or the program named in KUBEMOOT_HELM or KUBEMOOT_KIND used as given, and never one found on PATH: no code looks them up there, the resolver answers with the cached pinned copy whatever PATH holds, a dry run fetches and runs neither, and every pin is an HTTPS URL with a SHA-256
# Generated from adl/ by prompts/generate-fitness.md. Regenerate; never hand-edit.
# Engine: go test on the named tests, after checking that each still exists. A test that was emptied or
# skipped does not count: each named test must report PASS.
set -uo pipefail
# shellcheck source=lib/lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib/lib.sh"
arch_init tools-pinned-not-path "${1:-}"
install_dir=internal/install
cache_dir=internal/toolcache
need() { # directory file test-name
  grep -q "func $3(" "$1/$2" 2>/dev/null || arch_fail "$1/$2 no longer holds $3"
}
need "${install_dir}" fetchedtools_test.go TestNoCodeLooksForHelmOrKindOnPath
need "${install_dir}" fetchedtools_test.go TestPinnedToolIgnoresAHelmOnPATH
need "${install_dir}" fetchedtools_test.go TestDryRunRunnerBlocksOnlyThePinnedTools
need "${install_dir}" tools_test.go TestHelmAndKindAreNeverMissingTools
need "${cache_dir}" fetch_test.go TestCompiledInPinsAreHTTPSAndWellFormed
if [ "${FAILURES}" -eq 0 ]; then
  log="$(mktemp)"
  trap 'rm -f "${log}"' EXIT
  go test -short -count=1 -v -run '^(TestNoCodeLooksForHelmOrKindOnPath|TestPinnedToolIgnoresAHelmOnPATH|TestDryRunRunnerBlocksOnlyThePinnedTools|TestHelmAndKindAreNeverMissingTools|TestCompiledInPinsAreHTTPSAndWellFormed)$' \
    "./${install_dir}/" "./${cache_dir}/" >"${log}" 2>&1 || arch_fail "the pinned-tool tests do not pass"
  for t in TestNoCodeLooksForHelmOrKindOnPath TestPinnedToolIgnoresAHelmOnPATH TestDryRunRunnerBlocksOnlyThePinnedTools \
    TestHelmAndKindAreNeverMissingTools TestCompiledInPinsAreHTTPSAndWellFormed; do
    grep -q -- "^--- PASS: ${t} " "${log}" || arch_fail "${t} did not run and pass (a skipped or missing test does not count)"
  done
fi
arch_done
