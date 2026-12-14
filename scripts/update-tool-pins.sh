#!/usr/bin/env bash
# Keeps the checksum table of kmoot's pinned helm and kind (internal/toolcache/pins.go) equal to the checksums
# the publishers' release files carry.
#
#   scripts/update-tool-pins.sh          rewrite every checksum in the table from the published checksum file
#   scripts/update-tool-pins.sh --check  change nothing; exit 1 when a checksum in the table differs from the published one
#
# The versions are the two constants in pins.go (Renovate bumps them); this script never changes a version. Each
# checksum is read over HTTPS from the release's own .sha256sum file: get.helm.sh for helm, the GitHub release for kind.
#
# Renovate bumps the two version constants but cannot rewrite checksums (the hosted Renovate app runs no
# postUpgradeTasks, so renovate.json does not name this script). The CI check fails the Renovate pull request until a
# maintainer checks out its branch, runs scripts/update-tool-pins.sh, and pushes the commit it leaves. The script
# matches the literal shape of the helmSource( and kindSource( lines in pins.go; keep each pin on one line.
#
# Environment (for tests): TOOL_PINS_FILE is the pins file; TOOL_PINS_HELM_BASE and TOOL_PINS_KIND_BASE replace the
# two download bases, so a test can serve saved checksum files from a local directory (file:// URLs).
set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
pins=${TOOL_PINS_FILE:-$root/internal/toolcache/pins.go}
helm_base=${TOOL_PINS_HELM_BASE:-https://get.helm.sh/}
kind_base=${TOOL_PINS_KIND_BASE:-https://github.com/kubernetes-sigs/kind/releases/download/}

mode=update
case "${1:-}" in
  "") ;;
  --check) mode=check ;;
  *) echo "usage: $0 [--check]" >&2; exit 2 ;;
esac

# published_sum prints the SHA-256 the publisher states for the file whose .sha256sum is at the URL.
published_sum() {
  local url=$1 body sum
  body=$(curl --fail --silent --show-error --location --proto '=https,file' --retry 3 "$url") || {
    echo "cannot read $url" >&2
    return 1
  }
  sum=${body%%[[:space:]]*}
  if [[ ! $sum =~ ^[0-9a-f]{64}$ ]]; then
    echo "$url does not start with a SHA-256: $body" >&2
    return 1
  fi
  printf '%s\n' "$sum"
}

# sum_url is where the checksum of a table line is published.
sum_url() {
  local tool=$1 platform=$2 archive=$3
  if [[ $tool == helm ]]; then
    local ext=tar.gz
    [[ $archive == archiveZip ]] && ext=zip
    printf '%shelm-%s-%s.%s.sha256sum\n' "$helm_base" "$helm_version" "$platform" "$ext"
  else
    printf '%s%s/kind-%s.sha256sum\n' "$kind_base" "$kind_version" "$platform"
  fi
}

helm_version=""
kind_version=""
version_re='^[[:space:]]*(helm|kind)Version[[:space:]]*=[[:space:]]*"(v[0-9][^"]*)"'
helm_re='helmSource\("([a-z0-9-]+)", (archive[A-Za-z]+), "([0-9a-f]{64})"\)'
kind_re='kindSource\("([a-z0-9-]+)", "([0-9a-f]{64})"\)'

out=$(mktemp)
trap 'rm -f "$out"' EXIT
checked=0
stale=0

while IFS= read -r line || [[ -n $line ]]; do
  tool="" platform="" archive="" have=""
  if [[ $line =~ $version_re ]]; then
    if [[ ${BASH_REMATCH[1]} == helm ]]; then helm_version=${BASH_REMATCH[2]}; else kind_version=${BASH_REMATCH[2]}; fi
  elif [[ $line =~ $helm_re ]]; then
    tool=helm platform=${BASH_REMATCH[1]} archive=${BASH_REMATCH[2]} have=${BASH_REMATCH[3]}
  elif [[ $line =~ $kind_re ]]; then
    tool=kind platform=${BASH_REMATCH[1]} have=${BASH_REMATCH[2]}
  fi
  if [[ -n $tool ]]; then
    version_of=${tool}_version
    if [[ -z ${!version_of} ]]; then
      echo "$pins: a $tool checksum comes before the ${tool}Version constant" >&2
      exit 2
    fi
    want=$(published_sum "$(sum_url "$tool" "$platform" "$archive")")
    checked=$((checked + 1))
    if [[ $want != "$have" ]]; then
      stale=$((stale + 1))
      echo "$tool ${!version_of} $platform: the table has $have, the release publishes $want" >&2
      line=${line/$have/$want}
    fi
  fi
  printf '%s\n' "$line" >>"$out"
done <"$pins"

if [[ $checked -eq 0 ]]; then
  echo "$pins holds no checksum table lines" >&2
  exit 2
fi

if [[ $mode == check ]]; then
  if [[ $stale -gt 0 ]]; then
    echo "$stale of $checked checksums differ from the releases' published ones; run scripts/update-tool-pins.sh" >&2
    exit 1
  fi
  echo "all $checked checksums match the published ones"
  exit 0
fi

if [[ $stale -gt 0 ]]; then
  cat "$out" >"$pins"
  echo "rewrote $stale of $checked checksums in $pins"
else
  echo "all $checked checksums already match the published ones"
fi
