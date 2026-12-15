#!/usr/bin/env bash
# Runs the krew-release-bot image pinned by digest, in place of the rajatjindal/krew-release-bot action.
#
# The action's action.yml names the image by tag (docker://ghcr.io/rajatjindal/krew-release-bot:v0.0.50 at
# c970b8a8f6dc, the v0.0.51 action), and a tag can move. This runs the same image the same way a docker action does
# (the workspace mounted at /github/workspace, the GITHUB_* variables and the INPUT_ variable the action passes), but
# by the digest of that tag.
#
# Trust boundary: the image sends the release tag and repository to the bot service, which opens the krew-index pull
# request under its own account. No credential of ours is passed: GITHUB_TOKEN is optional in the bot (it only
# authenticates the bot's own reads of our public repository) and this script never passes it.
#
# Usage: run-krew-release-bot.sh RELEASE_TAG   (env: GITHUB_REPOSITORY, GITHUB_ACTOR, GITHUB_SHA, GITHUB_WORKSPACE)
# Tested by test-run-krew-release-bot.sh; KREW_BOT_DOCKER names the docker program for the test.
set -euo pipefail

# ghcr.io/rajatjindal/krew-release-bot:v0.0.50, resolved with an anonymous registry read (crane digest).
readonly BOT_IMAGE="ghcr.io/rajatjindal/krew-release-bot@sha256:6932be48286bacb7a7e45d375ded48a97e7edc36959cd693473b8d08730d62ba"

tag="${1:-}"
if ! [[ "${tag}" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "usage: run-krew-release-bot.sh vX.Y.Z (a final release tag)" >&2
  exit 64
fi
: "${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is not set}"
: "${GITHUB_ACTOR:?GITHUB_ACTOR is not set}"
: "${GITHUB_SHA:?GITHUB_SHA is not set}"
: "${GITHUB_WORKSPACE:?GITHUB_WORKSPACE is not set}"

# The bot reads GITHUB_REF for the tag when the input is empty; the input is what the action sets.
exec "${KREW_BOT_DOCKER:-docker}" run --rm \
  --workdir /github/workspace \
  --volume "${GITHUB_WORKSPACE}:/github/workspace" \
  --env GITHUB_REPOSITORY="${GITHUB_REPOSITORY}" \
  --env GITHUB_ACTOR="${GITHUB_ACTOR}" \
  --env GITHUB_SHA="${GITHUB_SHA}" \
  --env GITHUB_REF="refs/tags/${tag}" \
  --env GITHUB_WORKSPACE=/github/workspace \
  --env INPUT_KREW_PLUGIN_RELEASE_TAG="${tag}" \
  "${BOT_IMAGE}"
