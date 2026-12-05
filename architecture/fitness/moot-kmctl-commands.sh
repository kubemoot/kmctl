#!/usr/bin/env bash
# Rule: moot-kmctl-commands
# ADL: ASSERT [moot-kmctl-commands] kmctl keeps its moot commands: list (with --output), get (with --output), describe, create (with --namespace-pattern and --dry-run) and delete (with --yes and --dry-run)
# Generated from adl/ by prompts/generate-fitness.md. Regenerate; never hand-edit.
# Engine: the built binary's own help, which needs no cluster. A command or a documented flag that is
# gone from the help is gone from the tool.
set -uo pipefail
# shellcheck source=lib/lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib/lib.sh"
arch_init moot-kmctl-commands "${1:-}"
work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT
if ! (go build -o "${work}/kmctl" . >"${work}/build.log" 2>&1); then
  arch_fail "kmctl does not build: $(head -3 "${work}/build.log" | tr '\n' ' ')"
  arch_done
fi
help_of() { "${work}/kmctl" "$@" --help 2>&1; }
# command:flags (a flag is its long name)
spec=(
  "list:output"
  "get:output"
  "describe:"
  "create:namespace-pattern dry-run"
  "delete:yes dry-run"
)
parent="$(help_of moot)"
for entry in "${spec[@]}"; do
  cmd="${entry%%:*}"
  grep -qE "^[[:space:]]+${cmd}[[:space:]]" <<<"${parent}" || { arch_fail "kmctl moot no longer has the command ${cmd}"; continue; }
  text="$(help_of moot "${cmd}")"
  for flag in ${entry#*:}; do
    grep -qE -- "--${flag}( |\[|$)" <<<"${text}" || arch_fail "kmctl moot ${cmd} no longer has the flag --${flag}"
  done
done
arch_done
