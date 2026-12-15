#!/usr/bin/env bash
# Rule: memory-kmoot-ompi-compliance
# ADL: ASSERT [memory-kmoot-ompi-compliance] kmoot keeps its OMPI export and import compliance tests and the spec fixtures, and they pass
# Generated from adl/ by prompts/generate-fitness.md. Regenerate; never hand-edit.
# Engine: grep that each named test and each spec fixture is still there, then go test -run the tests,
# requiring a PASS line for each (a skipped, failing or missing test fails).
set -uo pipefail
# shellcheck source=lib/lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib/lib.sh"
arch_init memory-kmoot-ompi-compliance "${1:-}"

dir=internal/cmd
tests="${dir}/memory_compliance_test.go:TestOMPICompliance_PinnedToTheSpecVersion
  ${dir}/memory_compliance_test.go:TestOMPICompliance_TheSpecsOwnExamplesPassTheSchemaKmootChecksWith
  ${dir}/memory_import_test.go:TestOMPICompliance_ImportSendsTheSpecsOwnExamplesUntouched
  ${dir}/memory_import_test.go:TestOMPICompliance_ExportThenImportSendsTheSameObjects"

names=""
for pair in ${tests}; do
  file="${pair%%:*}"; t="${pair#*:}"
  if ! grep -q "func ${t}(" "${file}" 2>/dev/null; then
    arch_fail "${file} no longer holds ${t}"
  fi
  names="${names}|${t}"
done
for f in appendix-a-manifest.json appendix-a-memory.json appendix-b-memory.json; do
  [ -s "${dir}/testdata/ompi/${f}" ] || arch_fail "the spec fixture ${f} is missing or empty in ${dir}/testdata/ompi"
done

if [ "${FAILURES}" -eq 0 ]; then
  log="$(mktemp)"
  trap 'rm -f "${log}"' EXIT
  go test -short -count=1 -v -run "^(${names#|})\$" "./${dir}/" >"${log}" 2>&1 || arch_fail "the OMPI compliance tests do not pass: $(grep -m3 -E '^(--- FAIL|FAIL|panic)' "${log}" | tr '\n' ' ')"
  for pair in ${tests}; do
    t="${pair#*:}"
    grep -q -- "^--- PASS: ${t} " "${log}" || arch_fail "${t} did not run and pass (a skipped, failing or missing test does not count)"
  done
fi
arch_done
