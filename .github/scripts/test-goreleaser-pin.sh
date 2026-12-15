#!/usr/bin/env bash
# Tests that Publish Release and the Staging krew job install the same GoReleaser, by version, through the one
# installer action, and that renovate.json has a manager for the version lines.
# Usage: bash .github/scripts/test-goreleaser-pin.sh   (exit 0 = all passed)
set -euo pipefail
root="$(cd "$(dirname "$0")/../.." && pwd)"
failures=0
check() { if [ "$2" = "$3" ]; then echo "ok   $1"; else echo "FAIL $1: want [$2] got [$3]"; failures=$((failures + 1)); fi; }

versions() { grep -A1 'depName=goreleaser/goreleaser' "$1" | sed -n -E 's/^ *(version|GORELEASER_VERSION): //p' | sort -u; }
publish="$(versions "${root}/.github/workflows/publish-release.yaml")"
staging="$(versions "${root}/.github/workflows/staging.yaml")"
check "Publish Release pins one GoReleaser version" "1" "$(grep -c '^v[0-9]' <<<"${publish}")"
check "the Staging krew job pins the same version" "${publish}" "${staging}"
check "Publish Release installs GoReleaser with its action, never go install" "0" "$(grep -c 'go install .*goreleaser' "${root}/.github/workflows/publish-release.yaml")"
check "the Staging krew job builds the pinned GoReleaser version" "1" "$(grep -c 'go install "github.com/goreleaser/goreleaser/v2@${GORELEASER_VERSION}"' "${root}/.github/workflows/staging.yaml")"
check "no GoReleaser version is latest" "0" "$(grep -c 'version: latest' "${root}/.github/workflows/publish-release.yaml" "${root}/.github/workflows/staging.yaml" | awk -F: '{n+=$2} END {print n+0}')"
check "renovate.json has a manager for the version lines" "1" "$(grep -c 'GoReleaser version in Publish Release' "${root}/renovate.json")"
# every pinned line has the renovate comment above it, so the manager finds it
for f in publish-release staging; do
  check "${f}: every GoReleaser version line follows the renovate comment" "$(grep -cE '(version|GORELEASER_VERSION): v2\.' "${root}/.github/workflows/${f}.yaml")" "$(grep -c 'depName=goreleaser/goreleaser' "${root}/.github/workflows/${f}.yaml")"
done

[ "${failures}" -eq 0 ] || { echo "${failures} failed"; exit 1; }
echo "all passed"
