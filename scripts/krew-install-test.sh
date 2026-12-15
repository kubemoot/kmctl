#!/usr/bin/env bash
# Installs the plugin the way a krew user does, from a GoReleaser snapshot, and runs it:
#   1. renders .krew.yaml for the snapshot with the real sha256 of every archive (internal/krewtmpl, the renderer the
#      release dry run uses too),
#   2. installs krew (a pinned release, below) as the kubectl plugin `krew`, and kubectl when the machine has none,
#   3. kubectl krew install --manifest=... --archive=<this platform's archive>,
#   4. checks the installed directory holds the binary and LICENSE, `kubectl kmoot version --client` prints the stamped
#      version and `kubectl kmoot --help` shows the `kubectl kmoot` prefix,
#   5. kubectl krew uninstall kmoot, and checks nothing is left.
# Nothing leaves the machine except the downloads of krew and kubectl, and krew-index is never contacted: --manifest
# and --archive bypass it.
#
# Usage: scripts/krew-install-test.sh [DIST_DIR]    (default dist: goreleaser release --snapshot --skip=sign,publish,announce)
# Env: KREW_TEST_GOOS, KREW_TEST_GOARCH  the platform to install for (default: this machine's, from uname). Set them on a
#                                        runner where uname reports an emulated architecture (Windows on ARM).
#      KREW_TEST_BASE                    download base of krew (default https://github.com/kubernetes-sigs/krew/releases/download)
#      KREW_TEST_KREW                    a krew program to use instead of the download (a test)
#      KREW_TEST_RENDER                  the command that runs krewrender (default: go run ./internal/krewtmpl/cmd/krewrender)
#      KREW_TEST_INSTALL_KUBECTL         the command that installs kubectl when there is none (default: .github/scripts/install-kubectl.sh)
# Exit: 0 passed, 1 a check failed, 64 a platform or a checksum the script does not pin.
set -euo pipefail

krew_version="v0.5.0"
# The sha256 of each krew archive. krew publishes no Windows arm64 build: the amd64 one runs there under emulation, and
# KREW_OS and KREW_ARCH (below) tell it which plugin platform to install.
krew_sum_linux_amd64="5d5a221fffdf331d1c5c68d9917530ecd102e0def5b5a6d62eeed1c404efb28a"
krew_sum_linux_arm64="ab7a98b992424e76b6c162f8b67fb76c4b1e243598aa2807bdf226752f964548"
krew_sum_darwin_amd64="2d60559126452b57e3df0612f0475a473363f064da35f817290dbbcd877d1ea8"
krew_sum_darwin_arm64="cd6e58b4e954e301abd19001d772846997216d696bcaa58f0bcf04708339ece3"
krew_sum_windows_amd64="1fbbb665b61d8a42246818eca47b160f1eab20fe9a3673974d1f28a73bcaddf7"

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
dist="${1:-dist}"
fail() { echo "krew-install-test: $*" >&2; exit 1; }
unpinned() { echo "krew-install-test: $*" >&2; exit 64; }

# platform: the operating system and architecture the plugin is installed for.
detect_os() {
  case "$(uname -s)" in
    Linux) echo linux ;;
    Darwin) echo darwin ;;
    MINGW* | MSYS* | CYGWIN*) echo windows ;;
    *) echo "unknown" ;;
  esac
}
detect_arch() {
  case "$(uname -m)" in
    x86_64 | amd64 | AMD64) echo amd64 ;;
    aarch64 | arm64 | ARM64) echo arm64 ;;
    *) echo "unknown" ;;
  esac
}
goos="${KREW_TEST_GOOS:-$(detect_os)}"
goarch="${KREW_TEST_GOARCH:-$(detect_arch)}"
exe=""
if [ "${goos}" = windows ]; then exe=".exe"; fi

sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d ' ' -f 1; else shasum -a 256 "$1" | cut -d ' ' -f 1; fi
}

# native PATH: a Windows program is given Windows paths, a POSIX shell its own.
native_path() {
  if [ "${goos}" = windows ] && command -v cygpath >/dev/null 2>&1; then cygpath -w "$1"; else echo "$1"; fi
}

render() {
  if [ -n "${KREW_TEST_RENDER:-}" ]; then
    # shellcheck disable=SC2086 # the override is a command line of several words
    ${KREW_TEST_RENDER} "$@"
  else
    (cd "${root}" && go run ./internal/krewtmpl/cmd/krewrender "$@")
  fi
}

# krew_pin: sets krew_platform and krew_sum for this machine (krew has no Windows arm64 build: its amd64 one runs there).
krew_pin() {
  local krew_os="${goos}" krew_arch="${goarch}"
  if [ "${goos}" = windows ]; then krew_arch=amd64; fi
  case "${krew_os}_${krew_arch}" in
    linux_amd64) krew_sum="${krew_sum_linux_amd64}" ;;
    linux_arm64) krew_sum="${krew_sum_linux_arm64}" ;;
    darwin_amd64) krew_sum="${krew_sum_darwin_amd64}" ;;
    darwin_arm64) krew_sum="${krew_sum_darwin_arm64}" ;;
    windows_amd64) krew_sum="${krew_sum_windows_amd64}" ;;
    *) unpinned "no pinned krew for ${goos}/${goarch}" ;;
  esac
  krew_platform="${krew_os}_${krew_arch}"
}

# install_krew BIN_DIR: krew as kubectl-krew in BIN_DIR, from the pinned release archive.
install_krew() {
  local bin="$1"
  if [ -n "${KREW_TEST_KREW:-}" ]; then cp "${KREW_TEST_KREW}" "${bin}/kubectl-krew${exe}"; return; fi
  krew_pin
  local base="${KREW_TEST_BASE:-https://github.com/kubernetes-sigs/krew/releases/download}"
  local archive="${work}/krew-${krew_platform}.tar.gz"
  curl -fsSL --retry 3 -o "${archive}" "${base}/${krew_version}/krew-${krew_platform}.tar.gz"
  if [ "$(sha256_of "${archive}")" != "${krew_sum}" ]; then
    unpinned "krew ${krew_version} for ${krew_platform} does not match its pinned sha256"
  fi
  mkdir -p "${work}/krew-archive"
  tar -xzf "${archive}" -C "${work}/krew-archive"
  cp "${work}/krew-archive/krew-${krew_platform}${exe}" "${bin}/kubectl-krew${exe}"
  chmod +x "${bin}/kubectl-krew${exe}"
}

# ensure_kubectl BIN_DIR: kubectl is on PATH, or the pinned one is installed in BIN_DIR.
ensure_kubectl() {
  if command -v kubectl >/dev/null 2>&1; then return; fi
  echo "No kubectl on this machine: installing the pinned one"
  # shellcheck disable=SC2086 # the override is a command line of several words
  KUBECTL_OS="${goos}" KUBECTL_MACHINE="${goarch}" ${KREW_TEST_INSTALL_KUBECTL:-bash "${root}/.github/scripts/install-kubectl.sh"} "$1"
}

# find_archive: the one archive of this platform in the snapshot.
find_archive() {
  local found=() f
  for f in "${dist}"/kubectl-kmoot_*_"${goos}_${goarch}".tar.gz "${dist}"/kubectl-kmoot_*_"${goos}_${goarch}".zip; do
    if [ -f "${f}" ]; then found+=("${f}"); fi
  done
  if [ "${#found[@]}" -ne 1 ]; then fail "want one ${goos}/${goarch} archive in ${dist}, found ${#found[@]}"; fi
  echo "${found[0]}"
}

# The platform must be one the plugin is built for before anything else is done.
case "${goos}_${goarch}" in
  linux_amd64 | linux_arm64 | darwin_amd64 | darwin_arm64 | windows_amd64 | windows_arm64) ;;
  *) unpinned "no krew test for ${goos}/${goarch}" ;;
esac

work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT
mkdir -p "${work}/bin"

tag="$(render metadata -dist "${dist}" tag)"
version="$(render metadata -dist "${dist}" version)"
archive="$(find_archive)"
render render -template "${root}/.krew.yaml" -dist "${dist}" -out "${work}/kmoot.yaml"
if ! grep -qF "/$(basename "${archive}")" "${work}/kmoot.yaml"; then
  fail "the manifest does not point at $(basename "${archive}"): the template and .goreleaser.yaml disagree"
fi
echo "Manifest rendered for ${tag}; installing $(basename "${archive}") through krew on ${goos}/${goarch}"

install_krew "${work}/bin"
ensure_kubectl "${work}/bin"

krew_root="${work}/krew-root"
mkdir -p "${krew_root}"
export KREW_ROOT KREW_OS KREW_ARCH
KREW_ROOT="$(native_path "${krew_root}")"
KREW_OS="${goos}"
KREW_ARCH="${goarch}"
export PATH="${work}/bin:${krew_root}/bin:${PATH}"

kubectl krew install --manifest="$(native_path "${work}/kmoot.yaml")" --archive="$(native_path "${archive}")"

installed="${krew_root}/store/kmoot/${tag}"
for file in "kubectl-kmoot${exe}" LICENSE; do
  if [ ! -f "${installed}/${file}" ]; then fail "krew did not install ${file} in ${installed}"; fi
done

# --client: no cluster is contacted. The stamped version is the snapshot's, which differs from the tag.
out="$(kubectl kmoot version --client)"
echo "${out}"
if ! grep -qF "${version}" <<<"${out}"; then fail "kubectl kmoot version does not print ${version}"; fi
help="$(kubectl kmoot --help)"
if ! grep -qF "kubectl kmoot" <<<"${help}"; then fail "kubectl kmoot --help does not show the kubectl kmoot prefix"; fi

# krew's other commands refuse to run without a local index, which `install --manifest` did not need: an empty one
# (an empty git repository, no clone of krew-index, no network) is enough to uninstall.
mkdir -p "${krew_root}/index/default/plugins"
git -C "${krew_root}/index/default" init -q
kubectl krew uninstall kmoot
if [ -e "${installed}" ]; then fail "krew uninstall left ${installed}"; fi
echo "krew install test passed: ${goos}/${goarch} ${version}"
