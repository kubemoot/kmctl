#!/usr/bin/env bash
# Rule: moot-kmoot-commands
# ADL: ASSERT [moot-kmoot-commands] kmoot keeps its moot commands: list (with --output), get (with --output), describe, create (with --namespace-pattern and --dry-run) and delete (with --yes and --dry-run)
# Generated from adl/ by prompts/generate-fitness.md. Regenerate; never hand-edit.
# Engine: build kmoot from the root and read its own --help (no cluster): each command must be listed
# by `moot` and each documented flag by its command.
set -uo pipefail
# shellcheck source=lib/lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib/lib.sh"
arch_init moot-kmoot-commands "${1:-}"

bin="$(mktemp -d)"
trap 'rm -rf "${bin}"' EXIT
if ! go build -o "${bin}/kmoot" . 2>"${bin}/build.log"; then
  arch_fail "kmoot does not build, so its help cannot be read: $(head -n 3 "${bin}/build.log" | tr '\n' ' ')"
  arch_done
fi
helptext() { "${bin}/kmoot" "$@" --help 2>&1; }

parent="$(helptext moot)"
for c in list get describe create delete; do
  grep -Eq "^  ${c} " <<<"${parent}" || arch_fail "kmoot moot no longer has the command ${c}"
done

# command:flags
for spec in list:output get:output describe: create:namespace-pattern,dry-run delete:yes,dry-run; do
  c="${spec%%:*}"
  out="$(helptext moot "${c}")"
  for f in $(tr ',' ' ' <<<"${spec#*:}"); do
    grep -Eq -- "^ +(-[a-z], )?--${f}( |$)" <<<"${out}" || arch_fail "kmoot moot ${c} no longer has the flag --${f}"
  done
done
arch_done
