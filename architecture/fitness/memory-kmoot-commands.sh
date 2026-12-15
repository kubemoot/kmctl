#!/usr/bin/env bash
# Rule: memory-kmoot-commands
# ADL: ASSERT [memory-kmoot-commands] kmoot keeps its memory commands: export (crew, Moot, person), import, add, edit, delete and clear
# Engine: build kmoot from the root and read its own --help (no cluster): `memory` must list each
# command, each command must show its documented flags, and export --scope must name crew, moot, person.
set -uo pipefail
# shellcheck source=lib/lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib/lib.sh"
arch_init memory-kmoot-commands "${1:-}"

bin="$(mktemp -d)"
trap 'rm -rf "${bin}"' EXIT
if ! go build -o "${bin}/kmoot" . 2>"${bin}/build.log"; then
  arch_fail "kmoot does not build, so its help cannot be read: $(head -n 3 "${bin}/build.log" | tr '\n' ' ')"
  arch_done
fi
help_of() { "${bin}/kmoot" "$@" --help 2>&1; }

parent="$(help_of memory)"
for c in export import add edit delete clear; do
  grep -Eq "^  ${c} " <<<"${parent}" || arch_fail "kmoot memory no longer has the command ${c}"
done

# command:flags, each flag read from that command's own help
for spec in export:scope,dir,report,origin import:file,scope,dry-run add:scope,from-file,dry-run \
  edit:scope,from-file,dry-run delete:scope,dry-run,yes clear:scope,dry-run,yes; do
  c="${spec%%:*}"
  out="$(help_of memory "${c}")"
  for f in $(tr ',' ' ' <<<"${spec#*:}"); do
    grep -Eq -- "^ +(-[a-z], )?--${f}( |$)" <<<"${out}" || arch_fail "kmoot memory ${c} no longer has the flag --${f}"
  done
done

scope_line="$(help_of memory export | grep -E -- '^ +--scope ' | head -n 1)"
for s in crew moot person; do
  grep -Eiq "(^|[^a-z])${s}([^a-z]|$)" <<<"${scope_line}" || arch_fail "kmoot memory export no longer documents the scope ${s}"
done
arch_done
