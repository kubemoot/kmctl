#!/usr/bin/env bash
# Tests scripts/update-tool-pins.sh against saved checksum files served from a local directory (file:// URLs).
set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
script=$root/scripts/update-tool-pins.sh
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

fail() { echo "FAIL: $*" >&2; exit 1; }

zeros=$(printf '0%.0s' {1..64})
helm_version=$(sed -n 's/^[[:space:]]*helmVersion = "\(.*\)"/\1/p' "$root/internal/toolcache/pins.go")
kind_version=$(sed -n 's/^[[:space:]]*kindVersion = "\(.*\)"/\1/p' "$root/internal/toolcache/pins.go")
[[ -n $helm_version && -n $kind_version ]] || fail "the version constants are not in pins.go"

mkdir -p "$work/helm" "$work/kind/$kind_version"
# The published files: each platform's checksum is the SHA-256 of its own name, so a table that swaps two is caught.
fake_sum() { printf '%s' "$1" | sha256sum | cut -d' ' -f1; }
helm_re='helmSource\("([a-z0-9-]+)", (archive[A-Za-z]+)'
kind_re='kindSource\("([a-z0-9-]+)"'
expected=$work/expected.go
: >"$expected"
while IFS= read -r line; do
  if [[ $line =~ $helm_re ]]; then
    ext=tar.gz
    [[ ${BASH_REMATCH[2]} == archiveZip ]] && ext=zip
    sum=$(fake_sum "helm-${BASH_REMATCH[1]}")
    printf '%s  helm-%s-%s.%s\n' "$sum" "$helm_version" "${BASH_REMATCH[1]}" "$ext" >"$work/helm/helm-$helm_version-${BASH_REMATCH[1]}.$ext.sha256sum"
    line=$(sed -E "s/[0-9a-f]{64}/$sum/" <<<"$line")
  elif [[ $line =~ $kind_re ]]; then
    sum=$(fake_sum "kind-${BASH_REMATCH[1]}")
    printf '%s  kind-%s\n' "$sum" "${BASH_REMATCH[1]}" >"$work/kind/$kind_version/kind-${BASH_REMATCH[1]}.sha256sum"
    line=$(sed -E "s/[0-9a-f]{64}/$sum/" <<<"$line")
  fi
  printf '%s\n' "$line" >>"$expected"
done <"$root/internal/toolcache/pins.go"

# A pins file whose every checksum is wrong.
stale=$work/pins.go
sed -E "/(helm|kind)Source\(/ s/[0-9a-f]{64}/$zeros/" "$root/internal/toolcache/pins.go" >"$stale"

export TOOL_PINS_FILE=$stale TOOL_PINS_HELM_BASE=file://$work/helm/ TOOL_PINS_KIND_BASE=file://$work/kind/

run() { "$script" "$@" >"$work/stdout" 2>"$work/stderr"; }

# 1. --check fails on a table that differs, names the tool, version and platform, and changes nothing.
before=$(cat "$stale")
if run --check; then fail "--check passed on wrong checksums"; fi
grep -q "helm $helm_version linux-amd64" "$work/stderr" || fail "--check did not name the helm linux-amd64 line: $(cat "$work/stderr")"
grep -q "kind $kind_version windows-amd64" "$work/stderr" || fail "--check did not name the kind windows-amd64 line"
[[ $(cat "$stale") == "$before" ]] || fail "--check changed the file"

# 2. update rewrites every checksum, and only the checksums.
run || fail "update failed: $(cat "$work/stderr")"
cmp -s "$stale" "$expected" || fail "the rewritten table is not the published one: $(diff "$stale" "$expected" | head -5)"

# 3. --check passes after the update, and a second update changes nothing.
run --check || fail "--check failed after the update: $(cat "$work/stderr")"
run || fail "second update failed"
grep -q "already match" "$work/stdout" || fail "second update did not say nothing changed"

# 4. one wrong checksum is found alone.
sed -i -E "/helmSource\(\"linux-arm64\"/ s/[0-9a-f]{64}/$zeros/" "$stale"
if run --check; then fail "--check passed with one wrong checksum"; fi
grep -q "1 of 11 checksums differ" "$work/stderr" || fail "expected exactly one stale checksum: $(cat "$work/stderr")"

# 5. a release file that is missing, or is not a checksum, is an error and not a pass.
rm "$work/helm/helm-$helm_version-linux-amd64.tar.gz.sha256sum"
if run --check; then fail "--check passed with a checksum file missing"; fi
echo "not a checksum" >"$work/helm/helm-$helm_version-linux-amd64.tar.gz.sha256sum"
if run --check; then fail "--check passed with a malformed checksum file"; fi

# 6. a bumped version with no published files cannot pass.
sed -i -E "s/(helmVersion = \")[^\"]+/\1v9.9.9/" "$stale"
if run --check; then fail "--check passed for a version with no release files"; fi

# 7. an unknown argument is refused.
if "$script" --bogus >/dev/null 2>&1; then fail "an unknown argument was accepted"; fi

echo "update-tool-pins: ok"
