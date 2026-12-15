#!/usr/bin/env bash
# Tests pin-lib.sh: sha256_of and pin_sum.
# Usage: bash .github/scripts/test-pin-lib.sh   (exit 0 = all passed)
# shellcheck disable=SC2034 # the sums are read through pin_sum
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=SCRIPTDIR/pin-lib.sh
. "${here}/pin-lib.sh"
failures=0
check() { if [ "$2" = "$3" ]; then echo "ok   $1"; else echo "FAIL $1: want [$2] got [$3]"; failures=$((failures + 1)); fi; }

work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT
printf 'abc' > "${work}/f"
check "sha256_of a known file" "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" "$(sha256_of "${work}/f")"

t_sum_linux_amd64="aaa"
t_sum_windows_arm64="bbb"
check "a pinned sum is chosen by os and arch" "aaa" "$(pin_sum t_sum linux amd64)"
check "another cell of the table" "bbb" "$(pin_sum t_sum windows arm64)"
check "a missing cell is refused" "1" "$(pin_sum t_sum darwin arm64 >/dev/null 2>&1 && echo 0 || echo 1)"
check "an unsafe name is refused" "1" "$(pin_sum 'x;y' linux amd64 >/dev/null 2>&1 && echo 0 || echo 1)"
check "an empty os is refused" "1" "$(pin_sum t_sum '' amd64 >/dev/null 2>&1 && echo 0 || echo 1)"

[ "${failures}" -eq 0 ] || { echo "${failures} failed"; exit 1; }
echo "all passed"
