#!/usr/bin/env bash
# Installs kubectl, pinned by version and sha256 for each architecture of a hosted runner.
# The one table is below: a new version changes the version and both sums together.
#
# Usage: install-kubectl.sh [BIN_DIR]    (default /usr/local/bin; uses sudo when it cannot write there)
# Env: KUBECTL_MACHINE  the machine name to pick for (default `uname -m`; a test sets it)
#      KUBECTL_BASE     the download base (default https://dl.k8s.io/release; a test sets it)
# Exit: 0 installed, 64 an unknown machine or a checksum that does not match.
set -euo pipefail

version="v1.35.8"
sum_amd64="874d5e72dbb819f43cff16bcd1e4f8bac5b7f2361fe1e55049b0a6c676fb0cbf"
sum_arm64="cc749967b62f4422260bc9c0aa7a7c55f45175ae38cb8d95767b5d2b7e04c1fd"

machine="${KUBECTL_MACHINE:-$(uname -m)}"
case "${machine}" in
  x86_64 | amd64) arch=amd64 sum="${sum_amd64}" ;;
  aarch64 | arm64) arch=arm64 sum="${sum_arm64}" ;;
  *) echo "install-kubectl: no pinned kubectl for machine ${machine}" >&2; exit 64 ;;
esac

dest="${1:-/usr/local/bin}"
tmp="$(mktemp -d)"
trap 'rm -rf "${tmp}"' EXIT
curl -fsSL --retry 3 -o "${tmp}/kubectl" "${KUBECTL_BASE:-https://dl.k8s.io/release}/${version}/bin/linux/${arch}/kubectl"
if ! echo "${sum}  ${tmp}/kubectl" | sha256sum --check --strict --status -; then
  echo "install-kubectl: kubectl ${version} for ${arch} does not match its pinned sha256" >&2
  exit 64
fi
if [ -w "${dest}" ]; then install -m 0755 "${tmp}/kubectl" "${dest}/kubectl"; else sudo install -m 0755 "${tmp}/kubectl" "${dest}/kubectl"; fi
echo "kubectl ${version} (${arch}) installed in ${dest}"
