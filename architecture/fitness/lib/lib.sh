# shellcheck shell=bash
# Shared by every fitness function. Generated from adl/ by prompts/generate-fitness.md.
# A function is `bash fitness/<rule-id>.sh [root]`: exit 0 = the rule holds in root (default: the
# repository), exit 1 = a violation, each printed with the rule's ADL line.

ARCH_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
ARCH_REPO="$(cd "${ARCH_DIR}/.." && pwd)"

# arch_init <rule-id> [root]: enter root and load the rule's ADL line.
arch_init() {
  RULE="$1"
  ROOT="$(cd "${2:-${ARCH_REPO}}" && pwd)"
  FAILURES=0
  ADL_LINE="$(grep -h "\[${RULE}\]" "${ARCH_DIR}"/adl/*.adl | head -n 1)"
  [ -n "${ADL_LINE}" ] || { echo "FAIL [${RULE}] no such rule in architecture/adl" >&2; exit 2; }
  cd "${ROOT}" || exit 2
}

arch_fail() {
  echo "FAIL [${RULE}] $*" >&2
  FAILURES=$((FAILURES + 1))
}

arch_done() {
  if [ "${FAILURES}" -gt 0 ]; then
    echo "[${RULE}] ${FAILURES} violation(s) of: ${ADL_LINE}" >&2
    exit 1
  fi
  echo "PASS [${RULE}]"
}
