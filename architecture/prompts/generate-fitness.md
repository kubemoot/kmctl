# Generate the kmctl architecture fitness functions

> This prompt generates the executable half of kmctl's own architecture: one deterministic fitness
> function per rule in `architecture/adl/`, the violation fixtures that prove each function fires, and the
> shared helper. It is published as provenance. The ADL is the rule, written by the maintainers and never
> generated. Submit this prompt to a fresh AI code-generation session in the root of the repository and
> review the diff as you would any code. No model runs in CI: CI runs what this prompt wrote. It follows
> the prompt of `kubemoot/architecture/prompts/generate-fitness.md`, for this repository's rules.

## What you may write and what you may not

You write `architecture/fitness/` and `architecture/fixtures/`. You do not write or change
`architecture/adl/` (the rules), `architecture/verify/` (the checks that judge your output, so a
generator cannot loosen the tests it is graded by), `architecture/prompts/` or any file outside
`architecture/`. If a rule cannot be checked as written, stop and report it; do not change the rule or
weaken the function.

Read first: every file in `architecture/adl/`, then `architecture/verify/lint-adl.sh`,
`traceability.sh` and `run-fixtures.sh`, which define what your output must satisfy.

## One rule, one function

For every rule line (`ASSERT`, `NEVER` or `WHEN`) in `adl/*.adl`, write `fitness/<id>.sh`, where `<id>`
is the id in square brackets:

- Line 2 is `# Rule: <id>`. Line 3 is `# ADL: ` followed by the rule's ADL line, copied exactly.
- It sources `fitness/lib/lib.sh`, calls `arch_init <id> "${1:-}"`, reports each violation with
  `arch_fail`, and ends with `arch_done`. The first argument is the root to check (default: the
  repository). It exits 0 when the rule holds and 1 on a violation, naming the file, command or flag.
- Deterministic: no network, no model, no clock, no cluster, the same answer on the same tree. A
  function that finds nothing to check because a file it reads is missing fails; it never passes
  vacuously.
- Keep each function short, bash with `grep` only, no Python.

## Engines

| Rule shape | Engine |
|---|---|
| A command or a flag exists | build the binary and read its own `--help`, which needs no cluster |
| A test exists and passes | grep for the test's name, then `go test -run` on it |

Name the engine in the function's opening comment.

## Violation fixtures

For every function write `architecture/fixtures/<id>/<case>/`, one directory per way the rule is broken,
each a violation the function must fail on:

- A directory tree used as the root: a tiny Go module (`module fixture`) whose `main.go` stands in for
  kmctl's help, or whose `internal/cmd` holds the test files, with the one thing missing or failing.
- Cover each branch of the function that can fail, not only the first: a command removed, a flag
  removed, a scope gone, a test removed, a test failing, a spec fixture missing.

`verify/run-fixtures.sh` requires exit 1 and a `FAIL [<id>]` line. A function that passes its own
violation fails the build.
