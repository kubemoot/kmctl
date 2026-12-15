#!/bin/sh
# shellcheck disable=SC2016,SC2034,SC2086  # check() evals single-quoted conditions; rc and out are read there; $combo splits on purpose
# Tests for download-kmoot.sh. Fake curl, uname, tar, sha256sum, cosign and sudo sit on a
# throwaway PATH and read a fake release directory, so no network or real install is used.
# Run: scripts/download-kmoot.test.sh
set -u

here=$(cd "$(dirname "$0")" && pwd)
script="$here/download-kmoot.sh"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

fail=0
count=0
check() {
  count=$((count + 1))
  if eval "$2"; then echo "ok   $1"; else echo "FAIL $1"; fail=$((fail + 1)); fi
}

# Real tools the script needs; everything else is a fake or absent.
real_tools="sh mktemp rm mkdir cp chmod mv ln awk cat grep dirname basename printf readlink"

# fresh_env NAME: a new bin dir, HOME, TMPDIR and release dir under $work/NAME.
fresh_env() {
  env_dir="$work/$1"
  bin="$env_dir/bin"
  home="$env_dir/home"
  tmpdir="$env_dir/tmp"
  rel="$env_dir/release"
  log="$env_dir/log"
  mkdir -p "$bin" "$home" "$tmpdir" "$rel"
  : >"$log"
  for t in $real_tools; do
    p=$(PATH=/usr/bin:/bin command -v "$t" 2>/dev/null)
    case "$p" in /*) ln -s "$p" "$bin/$t" ;; esac
  done
  cat >"$bin/uname" <<'EOF'
#!/bin/sh
case "$1" in
  -s) echo "${FAKE_OS:-Linux}" ;;
  -m) echo "${FAKE_CPU:-x86_64}" ;;
esac
EOF
  # curl: -w prints the redirect target of releases/latest; otherwise copies the named
  # asset from the release dir to the -o path, failing like curl -f when it is missing.
  cat >"$bin/curl" <<'EOF'
#!/bin/sh
out=""; url=""; wflag=0
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift ;;
    -w) wflag=1; shift ;;
    -*) ;;
    *) url="$1" ;;
  esac
  shift
done
echo "curl $url" >>"$FAKE_LOG"
if [ "$wflag" = 1 ]; then
  [ -n "${FAKE_LATEST:-}" ] || exit 22
  printf '%s' "https://github.com/kubemoot/kmoot/releases/tag/$FAKE_LATEST"
  exit 0
fi
f="$FAKE_REL/$(basename "$url")"
[ -f "$f" ] || exit 22
cp "$f" "$out"
EOF
  cat >"$bin/sha256sum" <<'EOF'
#!/bin/sh
echo "${FAKE_SUM:-GOODSUM}  $1"
EOF
  cat >"$bin/tar" <<'EOF'
#!/bin/sh
# tar -xzf ARCHIVE -C DIR kubectl-kmoot
dir="$4"
printf '#!/bin/sh\necho "kubectl-kmoot ran: $*" >>"$FAKE_LOG"\n' >"$dir/kubectl-kmoot"
chmod 755 "$dir/kubectl-kmoot"
EOF
  cat >"$bin/sudo" <<'EOF'
#!/bin/sh
echo "sudo $*" >>"$FAKE_LOG"
EOF
  chmod 755 "$bin/uname" "$bin/curl" "$bin/sha256sum" "$bin/tar" "$bin/sudo"
  make_release 0.22.0
}

# make_release VERSION: archives for every OS/CPU plus checksums.txt listing GOODSUM.
make_release() {
  : >"$rel/checksums.txt"
  for o in linux darwin; do
    for a in amd64 arm64; do
      f="kubectl-kmoot_v$1_${o}_${a}.tar.gz"
      echo archive >"$rel/$f"
      echo "GOODSUM  $f" >>"$rel/checksums.txt"
    done
  done
  echo bundle >"$rel/checksums.txt.sigstore.json"
}

add_cosign() {
  cat >"$bin/cosign" <<'EOF'
#!/bin/sh
echo "cosign $*" >>"$FAKE_LOG"
bundle=""
while [ $# -gt 0 ]; do
  [ "$1" = --bundle ] && bundle="$2"
  shift
done
[ "$(cat "$bundle" 2>/dev/null)" = bundle ] || exit 1
exit "${FAKE_COSIGN_RC:-0}"
EOF
  chmod 755 "$bin/cosign"
}

# run [VAR=value ...]: run the script on the fake PATH; sets out and rc.
run() {
  out=$(env -i PATH="$bin" HOME="$home" TMPDIR="$tmpdir" FAKE_LOG="$log" FAKE_REL="$rel" \
    FAKE_LATEST="${FAKE_LATEST-v0.22.0}" "$@" sh "$script" 2>&1)
  rc=$?
}

installed() { [ -x "$home/.kmoot/bin/kubectl-kmoot" ]; }

# Each OS and CPU picks the matching archive.
for combo in "Linux x86_64 linux amd64" "Linux aarch64 linux arm64" "Darwin arm64 darwin arm64" \
  "Darwin x86_64 darwin amd64" "Linux amd64 linux amd64" "Linux arm64 linux arm64"; do
  set -- $combo
  uos=$1 ucpu=$2 wos=$3 warch=$4
  fresh_env "plat-$uos-$ucpu"
  run FAKE_OS="$uos" FAKE_CPU="$ucpu"
  check "$uos $ucpu installs the $wos $warch archive" \
    '[ $rc = 0 ] && installed && grep -q "kubectl-kmoot_v0.22.0_${wos}_${warch}.tar.gz" "$log"'
done

# Unsupported platforms and Windows shells fail plainly and install nothing.
fresh_env os-unsupported
run FAKE_OS=FreeBSD
check "unsupported OS exits 1 with a plain message" \
  '[ $rc = 1 ] && echo "$out" | grep -q "unsupported operating system FreeBSD" && ! installed'
fresh_env cpu-unsupported
run FAKE_CPU=armv7l
check "unsupported CPU exits 1 with a plain message" \
  '[ $rc = 1 ] && echo "$out" | grep -q "unsupported CPU armv7l" && ! installed'
for sh_name in MINGW64_NT-10.0 MSYS_NT-10.0 CYGWIN_NT-10.0; do
  fresh_env "win-$sh_name"
  run FAKE_OS="$sh_name"
  check "$sh_name is told to use WSL" \
    '[ $rc = 1 ] && echo "$out" | grep -q "WSL" && ! installed'
done

# Version selection.
fresh_env version-latest
run FAKE_LATEST=v0.22.0
check "the latest release is used by default" '[ $rc = 0 ] && grep -q "download/v0.22.0/kubectl-kmoot_v0.22.0_linux_amd64" "$log"'
fresh_env version-pinned
make_release 0.20.1
run KMOOT_VERSION=0.20.1 FAKE_LATEST=v0.22.0
check "KMOOT_VERSION wins over the latest release" \
  '[ $rc = 0 ] && grep -q "download/v0.20.1/kubectl-kmoot_v0.20.1_linux_amd64" "$log" && ! grep -q "releases/latest" "$log"'
fresh_env version-old-name
run KMCTL_VERSION=0.20.1 FAKE_LATEST=v0.22.0
check "the old KMCTL_VERSION name has no effect" \
  '[ $rc = 0 ] && grep -q "download/v0.22.0/kubectl-kmoot_v0.22.0_linux_amd64" "$log" && ! grep -q "download/v0.20.1" "$log"'
fresh_env version-v-prefix
make_release 0.20.1
run KMOOT_VERSION=v0.20.1
check "KMOOT_VERSION accepts a leading v" '[ $rc = 0 ] && installed'
fresh_env version-lookup-fails
run FAKE_LATEST=
check "a failed latest lookup says so and installs nothing" \
  '[ $rc = 1 ] && echo "$out" | grep -q "latest release" && ! installed'
fresh_env version-missing-asset
run KMOOT_VERSION=9.9.9
check "a missing asset names the download, not a missing tool" \
  '[ $rc = 1 ] && echo "$out" | grep -q "could not download" && ! installed'

fresh_env target-override
run FAKE_OS=FreeBSD FAKE_CPU=armv7l TARGET_OS=darwin TARGET_ARCH=arm64
check "TARGET_OS and TARGET_ARCH override detection" \
  '[ $rc = 0 ] && grep -q "kubectl-kmoot_v0.22.0_darwin_arm64" "$log" && installed'

# Checksum.
fresh_env checksum-mismatch
run FAKE_SUM=BADSUM
check "a checksum mismatch is refused" \
  '[ $rc = 1 ] && echo "$out" | grep -q "checksum mismatch" && ! installed'
fresh_env checksum-unlisted
echo "GOODSUM  other.tar.gz" >"$rel/checksums.txt"
run
check "an archive missing from checksums.txt is refused" '[ $rc = 1 ] && ! installed'

# Missing tools are named as missing.
for tool in curl tar sha256sum; do
  fresh_env "missing-$tool"
  rm -f "$bin/$tool"
  run
  check "missing $tool is named" \
    '[ $rc = 1 ] && echo "$out" | grep -qE "(^|[ :])($tool|sha256sum or shasum) .*not found" && ! echo "$out" | grep -qi "version" && ! installed'
done
fresh_env shasum-fallback
rm -f "$bin/sha256sum"
printf '#!/bin/sh\necho "GOODSUM  $3"\n' >"$bin/shasum"
chmod 755 "$bin/shasum"
run
check "shasum -a 256 is used when sha256sum is absent" '[ $rc = 0 ] && installed'

# Signature.
fresh_env cosign-absent
run
check "without cosign one line gives the verify command" \
  '[ $rc = 0 ] && [ "$(echo "$out" | grep -c "cosign verify-blob")" = 1 ] && echo "$out" | grep -q "publish-release.*yaml@refs/heads/main" && installed'
fresh_env cosign-ok
add_cosign
run
check "with cosign the checksums signature is verified against the release workflow" \
  '[ $rc = 0 ] && grep -q "cosign verify-blob" "$log" && grep -q "certificate-identity-regexp .*(kmctl|kmoot).*publish-release.*yaml@refs/heads/main" "$log" && grep -q "certificate-oidc-issuer https://token.actions.githubusercontent.com" "$log" && installed'
fresh_env cosign-identities
add_cosign
run
check "the certificate identity pins the kubemoot org and the kmctl or kmoot repository" \
  'regexp="$(grep -o "certificate-identity-regexp [^ ]*" "$log" | head -1 | cut -d" " -f2)"; [ -n "$regexp" ] && echo "https://github.com/kubemoot/kmoot/.github/workflows/publish-release.yaml@refs/heads/main" | grep -Eq "$regexp" && ! echo "https://github.com/kubemoot/other/.github/workflows/publish-release.yaml@refs/heads/main" | grep -Eq "$regexp" && ! echo "https://github.com/otherorg/kmoot/.github/workflows/publish-release.yaml@refs/heads/main" | grep -Eq "$regexp" && ! echo "https://github.com/otherorg/other/.github/workflows/publish-release.yaml@refs/heads/main" | grep -Eq "$regexp"'
fresh_env cosign-fails
add_cosign
run FAKE_COSIGN_RC=1
check "a failing cosign verification is refused" \
  '[ $rc = 1 ] && echo "$out" | grep -q "signature" && ! installed'
fresh_env cosign-wrong-bundle
add_cosign
echo tampered >"$rel/checksums.txt.sigstore.json"
run
check "a wrong signature bundle is refused" \
  '[ $rc = 1 ] && echo "$out" | grep -q "did not verify" && ! installed'
fresh_env cosign-missing-bundle
add_cosign
rm "$rel/checksums.txt.sigstore.json"
run
check "a missing signature bundle is refused when cosign is present" \
  '[ $rc = 1 ] && echo "$out" | grep -q "could not download" && ! installed'

# Install location.
fresh_env install-path
run
check "installs to HOME/.kmoot/bin/kubectl-kmoot" '[ $rc = 0 ] && installed'
check "uses no sudo" '! grep -q "^sudo" "$log"'
check "prints the PATH line" 'echo "$out" | grep -qF "export PATH=\"\$HOME/.kmoot/bin:\$PATH\""'
check "edits no shell profile" '[ -z "$(ls -A "$home" | grep -v "^.kmoot$")" ]'
check "links kubectl_complete-kmoot to the binary so kubectl completes kubectl kmoot" \
  '[ "$(readlink "$home/.kmoot/bin/kubectl_complete-kmoot")" = kubectl-kmoot ] && [ -x "$home/.kmoot/bin/kubectl_complete-kmoot" ]'
fresh_env link-reinstall
run
run
check "a second install keeps the completion link" \
  '[ $rc = 0 ] && [ "$(readlink "$home/.kmoot/bin/kubectl_complete-kmoot")" = kubectl-kmoot ]'
fresh_env link-failed-install
run FAKE_SUM=BADSUM
check "a refused install leaves no completion link" '[ ! -e "$home/.kmoot/bin/kubectl_complete-kmoot" ]'
fresh_env link-over-file
mkdir -p "$home/.kmoot/bin" && echo mine > "$home/.kmoot/bin/kubectl_complete-kmoot"
run
check "a file named kubectl_complete-kmoot is left as it is, with a note" \
  '[ $rc = 0 ] && [ ! -L "$home/.kmoot/bin/kubectl_complete-kmoot" ] && [ "$(cat "$home/.kmoot/bin/kubectl_complete-kmoot")" = mine ] && echo "$out" | grep -q "not a link"'
fresh_env link-over-dir
mkdir -p "$home/.kmoot/bin/kubectl_complete-kmoot"
run
check "a directory named kubectl_complete-kmoot gets no link inside it" \
  '[ $rc = 0 ] && [ -d "$home/.kmoot/bin/kubectl_complete-kmoot" ] && [ ! -e "$home/.kmoot/bin/kubectl_complete-kmoot/kubectl-kmoot" ]'

# Next step. The terminal probe and the exec are functions; the tty cases source the
# script without its last line (the main call) and stub those two.
fresh_env next-nontty
run
check "without a terminal the next command is printed, not run" \
  '[ $rc = 0 ] && echo "$out" | grep -q "Next: kubectl kmoot install" && ! grep -q "kubectl-kmoot ran" "$log"'

# run_tty ARGS: main with attached_to_terminal true and run_installer logging its arguments.
run_tty() {
  sed '$d' "$script" >"$env_dir/lib.sh"
  out=$(env -i PATH="$bin" HOME="$home" TMPDIR="$tmpdir" FAKE_LOG="$log" FAKE_REL="$rel" \
    FAKE_LATEST=v0.22.0 sh -c '. "$1"; shift
attached_to_terminal() { return 0; }
run_installer() { shift; echo "kubectl-kmoot ran: install${*:+ $*}" >>"$FAKE_LOG"; }
main "$@"' sh "$env_dir/lib.sh" "$@" 2>&1)
  rc=$?
}
fresh_env next-tty
run_tty
check "with a terminal kubectl kmoot install runs" '[ $rc = 0 ] && grep -qx "kubectl-kmoot ran: install" "$log"'
check "no temp directory is left before the installer starts" '[ -z "$(ls -A "$tmpdir")" ]'
fresh_env next-args
run_tty --plain --yes
check "arguments after the script pass through to kubectl kmoot install" 'grep -qx "kubectl-kmoot ran: install --plain --yes" "$log"'

# A truncated download runs nothing: every cut of the script either fails to parse or
# stops before the main call.
fresh_env truncated
script_lines=$(awk 'END { print NR }' "$script")
cut=1
all_quiet=1
while [ "$cut" -lt "$script_lines" ]; do
  head -n "$cut" "$script" >"$env_dir/cut.sh"
  env -i PATH="$bin" HOME="$home" TMPDIR="$tmpdir" FAKE_LOG="$log" FAKE_REL="$rel" \
    FAKE_LATEST=v0.22.0 sh "$env_dir/cut.sh" >/dev/null 2>&1
  if [ -s "$log" ] || installed || [ -n "$(ls -A "$tmpdir")" ]; then all_quiet=0; fi
  cut=$((cut + 7))
done
check "a truncated script downloads and installs nothing" '[ $all_quiet = 1 ]'

# Hostile overrides are rejected before any download.
for bad in "/" ".." "?" "#" "a b" "../x" "1.2.3/../../x" "1.2.3?x=1" "1.2.3#y" "1.2" "v1.2.3 "; do
  for var in TARGET_OS TARGET_ARCH KMOOT_VERSION; do
    n=$((${n:-0} + 1))
    fresh_env "hostile-$n"
    run "$var=$bad"
    check "$var='$bad' is refused with no download" \
      '[ $rc = 1 ] && ! grep -q "^curl" "$log" && ! installed'
  done
done
fresh_env version-prerelease
make_release 0.23.0-rc.1
run KMOOT_VERSION=v0.23.0-rc.1
check "a prerelease version is accepted" '[ $rc = 0 ] && installed'
fresh_env os-other
run TARGET_OS=windows
check "TARGET_OS windows is refused" '[ $rc = 1 ] && ! installed'

# Output.
check "output is plain ASCII" '! printf "%s" "$out" | LC_ALL=C grep -q "[^[:print:][:space:]]"'
fresh_env no-color
run NO_COLOR=1
check "no escape codes when not on a terminal" '! printf "%s" "$out" | grep -q "$(printf "\033")"'

# Cleanup.
fresh_env cleanup-ok
run
check "the temp directory is removed after success" '[ -z "$(ls -A "$tmpdir")" ]'
fresh_env cleanup-fail
run FAKE_SUM=BADSUM
check "the temp directory is removed after a failure" '[ $rc = 1 ] && [ -z "$(ls -A "$tmpdir")" ]'

echo "$count checks, $fail failed"
[ "$fail" = 0 ]
