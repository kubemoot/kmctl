# shellcheck shell=bash
# Sourced by the scripts that fetch a pinned download (install-kubectl.sh, scripts/krew-install-test.sh): the sha256 of
# a file, and the choice of a pinned sum by operating system and architecture. Not run on its own.
#
# A script keeps its table as variables named PREFIX_OS_ARCH (kubectl_sum_linux_amd64, ...) and asks pin_sum for one.
# Tested by test-pin-lib.sh.

# sha256_of FILE: the hex sha256 (sha256sum where there is one, shasum on macOS).
sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d ' ' -f 1; else shasum -a 256 "$1" | cut -d ' ' -f 1; fi
}

# pin_sum PREFIX OS ARCH: prints the value of the variable PREFIX_OS_ARCH; returns 1 when there is none.
pin_sum() {
  local name="${1}_${2}_${3}"
  [[ "${name}" =~ ^[A-Za-z_][A-Za-z0-9_]*$ ]] || return 1
  [ -n "${!name:-}" ] || return 1
  printf '%s\n' "${!name}"
}
