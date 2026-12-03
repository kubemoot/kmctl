#!/usr/bin/env bash
# Rule: memory-kmctl-ompi-compliance
# ADL: ASSERT [memory-kmctl-ompi-compliance] kmctl keeps its OMPI export and import compliance tests and the spec fixtures, and they pass
# Generated from adl/ by prompts/generate-fitness.md. Regenerate; never hand-edit.
# Engine: go test on the named tests, after checking that each still exists.
set -uo pipefail
# shellcheck source=lib/lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib/lib.sh"
arch_init memory-kmctl-ompi-compliance "${1:-}"
dir=internal/cmd
need() { # file test-name
  grep -q "func $2(" "${dir}/$1" 2>/dev/null || arch_fail "${dir}/$1 no longer holds $2"
}
need memory_compliance_test.go TestOMPICompliance_PinnedToTheSpecVersion
need memory_compliance_test.go TestOMPICompliance_TheSpecsOwnExamplesPassTheSchemaKmctlChecksWith
need memory_import_test.go TestOMPICompliance_ImportSendsTheSpecsOwnExamplesUntouched
need memory_import_test.go TestOMPICompliance_ExportThenImportSendsTheSameObjects
for fixture in appendix-a-memory.json appendix-b-memory.json appendix-a-manifest.json; do
  [ -s "${dir}/testdata/ompi/${fixture}" ] || arch_fail "the spec fixture ${dir}/testdata/ompi/${fixture} is missing or empty"
done
if [ "${FAILURES}" -eq 0 ]; then
  log="$(mktemp)"
  trap 'rm -f "${log}"' EXIT
  go test -short -count=1 -v -run '^TestOMPICompliance_' "./${dir}/" >"${log}" 2>&1 || arch_fail "the OMPI compliance tests do not pass"
  # A test that was emptied or skipped does not count: each named test must report PASS.
  for t in TestOMPICompliance_PinnedToTheSpecVersion TestOMPICompliance_TheSpecsOwnExamplesPassTheSchemaKmctlChecksWith \
    TestOMPICompliance_ImportSendsTheSpecsOwnExamplesUntouched TestOMPICompliance_ExportThenImportSendsTheSameObjects; do
    grep -q -- "^--- PASS: ${t} " "${log}" || arch_fail "${t} did not run and pass (a skipped or missing test does not count)"
  done
fi
arch_done
