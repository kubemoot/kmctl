#!/usr/bin/env bash
# Installs kubectl, pinned by version and sha256 for each operating system and architecture of a hosted runner.
# The one table is below: a new version changes the version and every sum together.
#
# Usage: install-kubectl.sh [BIN_DIR]    (default /usr/local/bin; uses sudo when it cannot write there)
# Env: KUBECTL_OS       linux (default), darwin or windows
#      KUBECTL_MACHINE  the machine name to pick for (default `uname -m`; a test sets it)
#      KUBECTL_BASE     the download base (default https://dl.k8s.io/release; a test sets it)
# Exit: 0 installed, 64 an unknown system or machine or a checksum that does not match.
set -euo pipefail

version="v1.35.8"
sum_linux_amd64="874d5e72dbb819f43cff16bcd1e4f8bac5b7f2361fe1e55049b0a6c676fb0cbf"
sum_linux_arm64="cc749967b62f4422260bc9c0aa7a7c55f45175ae38cb8d95767b5d2b7e04c1fd"
sum_darwin_amd64="35c964c16432ea65eda6600d6ff4fea040d5eafcb6ad410297ba67d49b618148"
sum_darwin_arm64="b8be50ae0c6665b646fb009f904a52cad30806deee19ab3b4fe5af2d68bd82eb"
sum_windows_amd64="f675d70224b42b84e0442e8d7644efbe440e4451a4b02bdc5d95823a96316ba8"
sum_windows_arm64="dbe3ed7fe746c41040a57d180586d30d8a2afd9b9f8fc118783745f613176d50"

os="${KUBECTL_OS:-linux}"
case "${os}" in
  linux | darwin | windows) ;;
  *) echo "install-kubectl: no pinned kubectl for system ${os}" >&2; exit 64 ;;
esac
machine="${KUBECTL_MACHINE:-$(uname -m)}"
case "${machine}" in
  x86_64 | amd64 | AMD64) arch=amd64 ;;
  aarch64 | arm64 | ARM64) arch=arm64 ;;
  *) echo "install-kubectl: no pinned kubectl for machine ${machine}" >&2; exit 64 ;;
esac
case "${os}_${arch}" in
  linux_amd64) sum="${sum_linux_amd64}" ;;
  linux_arm64) sum="${sum_linux_arm64}" ;;
  darwin_amd64) sum="${sum_darwin_amd64}" ;;
  darwin_arm64) sum="${sum_darwin_arm64}" ;;
  windows_amd64) sum="${sum_windows_amd64}" ;;
  windows_arm64) sum="${sum_windows_arm64}" ;;
esac
exe=""
if [ "${os}" = windows ]; then exe=".exe"; fi

# sha256_of FILE: the hex sha256 (sha256sum where there is one, shasum on macOS).
sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d ' ' -f 1; else shasum -a 256 "$1" | cut -d ' ' -f 1; fi
}

dest="${1:-/usr/local/bin}"
tmp="$(mktemp -d)"
trap 'rm -rf "${tmp}"' EXIT
curl -fsSL --retry 3 -o "${tmp}/kubectl${exe}" "${KUBECTL_BASE:-https://dl.k8s.io/release}/${version}/bin/${os}/${arch}/kubectl${exe}"
if [ "$(sha256_of "${tmp}/kubectl${exe}")" != "${sum}" ]; then
  echo "install-kubectl: kubectl ${version} for ${arch} does not match its pinned sha256" >&2
  exit 64
fi
if [ -w "${dest}" ]; then install -m 0755 "${tmp}/kubectl${exe}" "${dest}/kubectl${exe}"; else sudo install -m 0755 "${tmp}/kubectl${exe}" "${dest}/kubectl${exe}"; fi
echo "kubectl ${version} (${os}/${arch}) installed in ${dest}"
