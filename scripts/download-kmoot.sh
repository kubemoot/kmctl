#!/bin/sh
# Download kmoot, check it, install it under $HOME/.kmoot/bin and start `kubectl kmoot install`.
#
#   curl -fsSL https://kubemoot.org/get-kmoot | sh -
#   curl -fsSL https://kubemoot.org/get-kmoot | sh -s -- --plain     (flags go to kubectl kmoot install)
#
# Environment:
#   KMOOT_VERSION  release to install, for example 0.22.0 (default: the latest final release)
#   TARGET_OS      linux or darwin (default: detected with uname -s)
#   TARGET_ARCH    amd64 or arm64 (default: detected with uname -m)
#
# The archive is always checked against the release's checksums.txt. When cosign is on
# PATH the keyless Sigstore signature of checksums.txt is checked too. Nothing is
# installed outside $HOME/.kmoot, no sudo is used and no shell profile is edited.
set -eu

REPO="kubemoot/kmoot"
BASE="https://github.com/${REPO}/releases"
# The identity cosign saw when it signed: the release workflow, run from main. A release published
# before the repository was renamed was signed as kubemoot/kmctl, so both names are accepted.
IDENTITY='^https://github.com/kubemoot/(kmctl|kmoot)/\.github/workflows/publish-release\.yaml@refs/heads/main$'
ISSUER="https://token.actions.githubusercontent.com"

say() { printf '%s\n' "$*"; }
die() {
  printf 'kmoot download: %s\n' "$*" >&2
  exit 1
}

tmp=""
cleanup() {
  if [ -n "$tmp" ] && [ -d "$tmp" ]; then
    rm -rf "$tmp"
  fi
}

need() {
  command -v "$1" >/dev/null 2>&1 || die "$1 is required and was not found on PATH"
}

detect_os() {
  if [ -n "${TARGET_OS:-}" ]; then
    case "$TARGET_OS" in
      linux | darwin) printf '%s' "$TARGET_OS" ;;
      *) die "TARGET_OS must be linux or darwin" ;;
    esac
    return
  fi
  case "$(uname -s)" in
    Linux) printf 'linux' ;;
    Darwin) printf 'darwin' ;;
    MINGW* | MSYS* | CYGWIN*) die "Windows shells are not supported; run this script in WSL" ;;
    *) die "unsupported operating system $(uname -s); kmoot supports Linux and macOS" ;;
  esac
}

detect_arch() {
  if [ -n "${TARGET_ARCH:-}" ]; then
    case "$TARGET_ARCH" in
      amd64 | arm64) printf '%s' "$TARGET_ARCH" ;;
      *) die "TARGET_ARCH must be amd64 or arm64" ;;
    esac
    return
  fi
  case "$(uname -m)" in
    x86_64 | amd64) printf 'amd64' ;;
    arm64 | aarch64) printf 'arm64' ;;
    *) die "unsupported CPU $(uname -m); kmoot supports amd64 and arm64" ;;
  esac
}

# A version is v?X.Y.Z with an optional -prerelease; it ends up in a download address.
valid_version() {
  case "$1" in
    *"
"*) return 1 ;;
  esac
  printf '%s\n' "$1" | grep -Eq '^v?[0-9]+\.[0-9]+\.[0-9]+(-[A-Za-z0-9.]+)?$'
}

latest_version() {
  url=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "${BASE}/latest") ||
    die "could not look up the latest release; check the network or set KMOOT_VERSION"
  tag=${url##*/tag/}
  case "$tag" in
    v[0-9]*) printf '%s' "${tag#v}" ;;
    *) die "could not read a version from the latest release address; set KMOOT_VERSION" ;;
  esac
}

sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

fetch() {
  curl -fsSL -o "$2" "$1" || die "could not download $1"
}

verify_checksum() {
  want=$(WANT_FILE="$2" awk 'BEGIN { f = ENVIRON["WANT_FILE"] } $2 == f { print $1 }' "$1/checksums.txt")
  [ -n "$want" ] || die "checksums.txt does not list $2"
  got=$(sha256_of "$1/$2")
  if [ "$want" != "$got" ]; then
    die "checksum mismatch for $2 (expected $want, got $got); nothing was installed"
  fi
  say "Checksum ok: $2"
}

verify_signature() {
  if command -v cosign >/dev/null 2>&1; then
    fetch "${BASE_DL}/checksums.txt.sigstore.json" "$1/checksums.txt.sigstore.json"
    cosign verify-blob "$1/checksums.txt" \
      --bundle "$1/checksums.txt.sigstore.json" \
      --certificate-identity-regexp "$IDENTITY" \
      --certificate-oidc-issuer "$ISSUER" >/dev/null 2>&1 ||
      die "the signature of checksums.txt did not verify; nothing was installed"
    say "Signature ok: checksums.txt"
  else
    say "cosign not found, signature not checked. To check by hand: cosign verify-blob checksums.txt --bundle checksums.txt.sigstore.json --certificate-identity-regexp '${IDENTITY}' --certificate-oidc-issuer ${ISSUER}"
  fi
}

# stdout is the terminal when run as `curl ... | sh -`; stdin is the script, so the
# installer reads the keyboard from /dev/tty.
attached_to_terminal() {
  [ -t 1 ] && ( : </dev/tty ) 2>/dev/null
}

run_installer() {
  bin=$1
  shift
  exec "$bin" install "$@" </dev/tty
}

install_binary() {
  dest="${HOME}/.kmoot/bin"
  mkdir -p "$dest"
  cp "$1" "$dest/.kmoot.$$"
  chmod 755 "$dest/.kmoot.$$"
  mv -f "$dest/.kmoot.$$" "$dest/kubectl-kmoot"
  link_completion "$dest"
}

# kubectl completes `kubectl kmoot <Tab>` by running kubectl_complete-kmoot from PATH; the binary
# answers as that when started under the name. A file or directory of that name that is not a link
# is the user's and stays as it is.
link_completion() {
  link="$1/kubectl_complete-kmoot"
  if [ -e "$link" ] && [ ! -L "$link" ]; then
    say "Left ${link} as it is: it is not a link, so kubectl kmoot completion is not set up"
    return 0
  fi
  rm -f "$link"
  ln -s kubectl-kmoot "$link"
}

main() {
  if [ -t 1 ] && [ -z "${NO_COLOR:-}" ]; then
    BOLD=$(printf '\033[1m')
    RESET=$(printf '\033[0m')
  else
    BOLD=""
    RESET=""
  fi
  trap cleanup EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM

  need curl
  need tar
  if ! command -v sha256sum >/dev/null 2>&1 && ! command -v shasum >/dev/null 2>&1; then
    die "sha256sum or shasum is required and was not found on PATH"
  fi

  os=$(detect_os)
  arch=$(detect_arch)
  version=${KMOOT_VERSION:-}
  if [ -z "$version" ]; then
    version=$(latest_version)
  fi
  valid_version "$version" || die "KMOOT_VERSION must look like 1.2.3 or v1.2.3-rc.1"
  version=${version#v}

  archive="kubectl-kmoot_v${version}_${os}_${arch}.tar.gz"
  BASE_DL="${BASE}/download/v${version}"

  say "Downloading kmoot ${version} for ${os}/${arch}"
  tmp=$(mktemp -d "${TMPDIR:-/tmp}/kmoot.XXXXXX") || die "could not create a temporary directory"
  fetch "${BASE_DL}/${archive}" "$tmp/$archive"
  fetch "${BASE_DL}/checksums.txt" "$tmp/checksums.txt"

  verify_checksum "$tmp" "$archive"
  verify_signature "$tmp"

  mkdir "$tmp/x"
  tar -xzf "$tmp/$archive" -C "$tmp/x" kubectl-kmoot || die "could not unpack $archive"
  install_binary "$tmp/x/kubectl-kmoot"

  say "Installed kmoot ${version} to ${HOME}/.kmoot/bin/kubectl-kmoot"
  say "Add it to your PATH:"
  say "  export PATH=\"\$HOME/.kmoot/bin:\$PATH\""
  say "${BOLD}Next: kubectl kmoot install${RESET}"
  if attached_to_terminal; then
    cleanup # exec replaces this shell, so the EXIT trap would not run
    run_installer "${HOME}/.kmoot/bin/kubectl-kmoot" "$@"
  fi
}

# The whole body is a function and this is the last line: a download cut short either
# fails to parse or never reaches this call, so a truncated script runs nothing.
main "$@"
