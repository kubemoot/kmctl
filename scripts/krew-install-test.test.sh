#!/usr/bin/env bash
# Tests krew-install-test.sh with fakes in place of kubectl, krew and the download: no network, no krew-index.
#   a good install passes and is run for the platform it was asked for,
#   an install that leaves out the binary or the LICENSE, a version that is not the stamped one, a help without the
#   kubectl kmoot prefix, an uninstall that leaves files, a missing archive and an archive the manifest names but the
#   build did not make each fail,
#   a platform krew is not pinned for and a krew download that does not match its sum exit 64,
#   a machine without kubectl gets the pinned one for its own system and architecture.
# Run: scripts/krew-install-test.test.sh
set -euo pipefail

script="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/krew-install-test.sh"
root="$(cd "$(dirname "${script}")/.." && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT
failures=0
tag="v7.8.9"
version="7.8.10-SNAPSHOT-abc1234"

pass() { echo "ok - $1"; }
fail() { echo "not ok - $1" >&2; failures=$((failures + 1)); }
# check NAME WANT GOT: pass when they are equal.
check() { if [ "$2" = "$3" ]; then pass "$1"; else fail "$1: want [$2] got [$3]"; fi; }

# The renderer is built once; the script runs it through KREW_TEST_RENDER.
(cd "${root}" && go build -o "${work}/krewrender" ./internal/krewtmpl/cmd/krewrender)

# make_dist DIR: a GoReleaser dist with the metadata and one archive per platform of the template, named as it names them.
make_dist() {
  local dir="$1" os arch ext
  mkdir -p "${dir}"
  printf '{"project_name":"kmoot","tag":"%s","version":"%s"}\n' "${tag}" "${version}" >"${dir}/metadata.json"
  for os in linux darwin windows; do
    for arch in amd64 arm64; do
      ext=tar.gz
      if [ "${os}" = windows ]; then ext=zip; fi
      printf 'archive %s %s\n' "${os}" "${arch}" >"${dir}/kubectl-kmoot_${tag}_${os}_${arch}.${ext}"
    done
  done
}

# A fake kubectl that answers `krew install|uninstall` and `kmoot version|--help`, as FAKE_MODE says.
fake="${work}/fake"
mkdir -p "${fake}"
cat >"${fake}/kubectl" <<'FAKE'
#!/usr/bin/env bash
mode="${FAKE_MODE:-ok}"
exe=""
if [ "${KREW_OS:-}" = windows ]; then exe=".exe"; fi
case "$1 $2" in
  "krew install")
    manifest="${3#--manifest=}"
    t="$(sed -n 's/^  version: "\(.*\)"/\1/p' "${manifest}")"
    echo "${KREW_OS}/${KREW_ARCH}" >"${FAKE_LOG}"
    d="${KREW_ROOT}/store/kmoot/${t}"
    mkdir -p "${d}"
    if [ "${mode}" != no-binary ]; then : >"${d}/kubectl-kmoot${exe}"; fi
    if [ "${mode}" != no-license ]; then : >"${d}/LICENSE"; fi
    ;;
  "krew uninstall")
    if [ "${mode}" != keeps ]; then rm -rf "${KREW_ROOT}/store/kmoot"; fi
    ;;
  "kmoot version")
    if [ "${mode}" = old-version ]; then echo "Client Version: kmoot 0.0.1"; else echo "Client Version: kmoot ${FAKE_VERSION}"; fi
    ;;
  "kmoot --help")
    if [ "${mode}" = no-prefix ]; then echo "kmoot is a tool"; else echo "kubectl kmoot is the command-line tool"; fi
    ;;
  *) echo "fake kubectl: unexpected $*" >&2; exit 2 ;;
esac
FAKE
chmod +x "${fake}/kubectl"
printf '#!/bin/sh\nexit 0\n' >"${work}/krew-program"
chmod +x "${work}/krew-program"

dist="${work}/dist"
make_dist "${dist}"
export FAKE_LOG="${work}/fake.log" FAKE_VERSION="${version}"

# run_script MODE [ENV=VALUE...] -- [DIST]: runs the script on PATH with the fake kubectl; sets rc and out.
run_script() {
  local mode="$1"
  shift
  rc=0
  out="$(env FAKE_MODE="${mode}" PATH="${fake}:/usr/bin:/bin" KREW_TEST_RENDER="${work}/krewrender" KREW_TEST_KREW="${work}/krew-program" \
    KREW_TEST_GOOS=linux KREW_TEST_GOARCH=amd64 "$@" 2>&1)" || rc=$?
}

run_script ok "${script}" "${dist}"
check "a good install passes" "0" "${rc}"
check "a good install says so" "1" "$(grep -c 'krew install test passed: linux/amd64' <<<"${out}")"
check "krew is told the platform it installs for" "linux/amd64" "$(cat "${FAKE_LOG}")"

run_script ok KREW_TEST_GOOS=windows KREW_TEST_GOARCH=arm64 "${script}" "${dist}"
check "the Windows arm64 cell installs the zip and the .exe" "0" "${rc}"
check "krew is told windows/arm64 though it runs as amd64" "windows/arm64" "$(cat "${FAKE_LOG}")"

for case_ in "no-binary:did not install kubectl-kmoot" "no-license:did not install LICENSE" "old-version:does not print ${version}" \
  "no-prefix:does not show the kubectl kmoot prefix" "keeps:left "; do
  run_script "${case_%%:*}" "${script}" "${dist}"
  check "${case_%%:*} fails" "1" "${rc}"
  check "${case_%%:*} says why" "1" "$(grep -c -- "${case_#*:}" <<<"${out}")"
done

# A snapshot without this platform's archive, and without the others the manifest names.
partial="${work}/partial"
make_dist "${partial}"
rm "${partial}/kubectl-kmoot_${tag}_linux_amd64.tar.gz"
run_script ok "${script}" "${partial}"
check "a missing archive of this platform fails" "1" "${rc}"
check "a missing archive says which platform" "1" "$(grep -c 'want one linux/amd64 archive' <<<"${out}")"

other="${work}/other"
make_dist "${other}"
rm "${other}/kubectl-kmoot_${tag}_darwin_arm64.tar.gz"
run_script ok "${script}" "${other}"
check "an archive the manifest names but the build did not make fails" "1" "${rc}"

# Pins: an unknown platform and a download that is not the pinned krew.
run_script ok KREW_TEST_KREW= KREW_TEST_GOOS=plan9 "${script}" "${dist}"
check "a platform krew is not pinned for exits 64" "64" "${rc}"
krew_version="$(sed -n 's/^krew_version="\(.*\)"/\1/p' "${script}")"
base="${work}/base/${krew_version}"
mkdir -p "${base}"
printf 'not krew\n' >"${base}/krew-linux_amd64.tar.gz"
run_script ok KREW_TEST_KREW= KREW_TEST_BASE="file://${work}/base" "${script}" "${dist}"
check "a krew download that is not the pinned one exits 64" "64" "${rc}"
check "the refusal names the sum" "1" "$(grep -c 'does not match its pinned sha256' <<<"${out}")"

# The pinned sums are the table's: six platforms of krew minus Windows arm64, each 64 hex digits and all different.
sums="$(sed -n 's/^krew_sum_[a-z0-9_]*="\(.*\)"/\1/p' "${script}")"
check "five krew archives are pinned" "5" "$(grep -cE '^[0-9a-f]{64}$' <<<"${sums}")"
check "the krew sums are all different" "5" "$(sort -u <<<"${sums}" | wc -l | tr -d ' ')"

# No kubectl on the machine: the pinned one is installed for this system and architecture.
nokubectl="${work}/nokubectl"
mkdir -p "${nokubectl}"
cat >"${work}/install-kubectl-fake" <<FAKEINSTALL
#!/usr/bin/env bash
echo "\${KUBECTL_OS}/\${KUBECTL_MACHINE}" >"${work}/kubectl-install.log"
cp "${fake}/kubectl" "\$1/kubectl"
FAKEINSTALL
chmod +x "${work}/install-kubectl-fake"
# A PATH of its own: the system tools, linked in without any kubectl, krew or helm, so a program the host has (a hosted
# runner ships kubectl) never answers for the fake.
systools="${work}/systools"
mkdir -p "${systools}"
for d in /usr/bin /bin; do
  for f in "${d}"/*; do
    case "${f##*/}" in kubectl* | krew* | helm*) continue ;; esac
    if [ -x "${f}" ] && [ ! -e "${systools}/${f##*/}" ]; then ln -s "${f}" "${systools}/${f##*/}"; fi
  done
done
check "the test PATH holds no kubectl, krew or helm" "0" "$(PATH="${nokubectl}:${systools}" bash -c 'command -v kubectl krew helm kubectl-krew >/dev/null 2>&1 && echo 1 || echo 0')"
rc=0
out="$(env FAKE_MODE=ok PATH="${nokubectl}:${systools}" KREW_TEST_RENDER="${work}/krewrender" KREW_TEST_KREW="${work}/krew-program" \
  KREW_TEST_GOOS=darwin KREW_TEST_GOARCH=arm64 KREW_TEST_INSTALL_KUBECTL="${work}/install-kubectl-fake" "${script}" "${dist}" 2>&1)" || rc=$?
check "a machine without kubectl still passes" "0" "${rc}"
check "kubectl is installed for the system and architecture under test" "darwin/arm64" "$(cat "${work}/kubectl-install.log")"

[ "${failures}" -eq 0 ] || { echo "${failures} failed" >&2; exit 1; }
echo "all passed"
