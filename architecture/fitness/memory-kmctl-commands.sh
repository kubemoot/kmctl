#!/usr/bin/env bash
# Rule: memory-kmctl-commands
# ADL: ASSERT [memory-kmctl-commands] kmctl keeps its memory commands: export (crew, Moot, person), import, add, edit, delete and clear
# Generated from adl/ by prompts/generate-fitness.md. Regenerate; never hand-edit.
# Engine: the built binary's own help, which needs no cluster. A command or a documented flag that is
# gone from the help is gone from the tool.
set -uo pipefail
# shellcheck source=lib/lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib/lib.sh"
arch_init memory-kmctl-commands "${1:-}"
work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT
if ! (go build -o "${work}/kmctl" . >"${work}/build.log" 2>&1); then
  arch_fail "kmctl does not build: $(head -3 "${work}/build.log" | tr '\n' ' ')"
  arch_done
fi
help_of() { "${work}/kmctl" "$@" --help 2>&1; }
# command:flags (a flag is its long name; the scope values a flag documents follow after =)
spec=(
  "export:scope dir report origin"
  "import:file scope dry-run"
  "add:scope from-file dry-run"
  "edit:scope from-file dry-run"
  "delete:scope dry-run yes"
  "clear:scope dry-run yes"
)
parent="$(help_of memory)"
for entry in "${spec[@]}"; do
  cmd="${entry%%:*}"
  grep -qE "^[[:space:]]+${cmd}[[:space:]]" <<<"${parent}" || { arch_fail "kmctl memory no longer has the command ${cmd}"; continue; }
  text="$(help_of memory "${cmd}")"
  for flag in ${entry#*:}; do
    grep -qE -- "--${flag}( |\[|$)" <<<"${text}" || arch_fail "kmctl memory ${cmd} no longer has the flag --${flag}"
  done
done
# export names all three scopes: crew, Moot and person.
scope_line="$(help_of memory export | grep -E -- '^[[:space:]]+--scope ' | head -n 1)"
for scope in crew moot person; do
  grep -qE -- "(^|[^a-z])${scope}([^a-z]|$)" <<<"${scope_line}" || arch_fail "kmctl memory export no longer documents the scope ${scope} on its --scope flag"
done
arch_done
