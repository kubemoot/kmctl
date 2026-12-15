#!/usr/bin/env bash
# Tests run-krew-release-bot.sh with a fake docker: the image is by digest, no credential is passed, bad input is refused.
# Usage: bash .github/scripts/test-run-krew-release-bot.sh   (exit 0 = all passed)
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
script="${here}/run-krew-release-bot.sh"
work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT
failures=0
check() { if [ "$2" = "$3" ]; then echo "ok   $1"; else echo "FAIL $1: want [$2] got [$3]"; failures=$((failures + 1)); fi; }

printf '#!/usr/bin/env bash\nprintf "%%s\\n" "$@" > "%s/args"\n' "${work}" > "${work}/docker"
chmod +x "${work}/docker"
export KREW_BOT_DOCKER="${work}/docker" GITHUB_REPOSITORY=kubemoot/kmctl GITHUB_ACTOR=someone GITHUB_SHA=abc123 GITHUB_WORKSPACE=/w
# A token in the environment must not reach the container.
export GITHUB_TOKEN=secret-value

bash "${script}" v0.99.0
args="$(cat "${work}/args")"
image="$(tail -1 "${work}/args")"
check "the image is named by digest" "1" "$(grep -cE '^ghcr\.io/rajatjindal/krew-release-bot@sha256:[0-9a-f]{64}$' <<<"${image}")"
check "no tag-pinned image is named" "0" "$(grep -cE 'krew-release-bot:' <<<"${args}")"
check "the release tag is the input" "1" "$(grep -c '^INPUT_KREW_PLUGIN_RELEASE_TAG=v0.99.0$' <<<"${args}")"
check "the tag is the ref" "1" "$(grep -c '^GITHUB_REF=refs/tags/v0.99.0$' <<<"${args}")"
check "the repository is passed" "1" "$(grep -c '^GITHUB_REPOSITORY=kubemoot/kmctl$' <<<"${args}")"
check "the workspace is mounted" "1" "$(grep -c '^/w:/github/workspace$' <<<"${args}")"
check "no token is passed" "0" "$(grep -ci 'token\|secret' <<<"${args}")"

for bad in "" v0.99.0-rc.1 latest 0.99.0 "v1.0.0; rm"; do
  check "tag [${bad}] is refused" 64 "$(bash "${script}" "${bad}" >/dev/null 2>&1 && echo 0 || echo $?)"
done
check "a missing repository is refused" 1 "$(env -u GITHUB_REPOSITORY bash "${script}" v0.99.0 >/dev/null 2>&1 && echo 0 || echo $?)"

wf="${here}/../workflows/publish-release.yaml"
check "the workflow does not use the krew-release-bot action (its image is tag-pinned)" "0" "$(grep -c 'uses: rajatjindal/krew-release-bot' "${wf}" || true)"
check "the krew-bump job runs the digest-pinned script" "1" "$(grep -c 'run: bash .github/scripts/run-krew-release-bot.sh' "${wf}")"
check "the krew-bump job states success() of publish" "1" "$(grep -c "if: \${{ success() && needs.prepare.outputs.krew_bump == 'true' }}" "${wf}")"

[ "${failures}" -eq 0 ] || { echo "${failures} failed"; exit 1; }
echo "all passed"
