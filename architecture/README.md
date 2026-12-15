# Architecture rules

kmoot's own architecture, written as rules and enforced by fitness functions that run in CI. A rule is a
line of ADL (the Architecture Definition Language the crews' prompts use). Its fitness function is a
script that fails a pull request that breaks the rule, naming the rule and quoting its line. The pattern,
the four checks and the scripts that judge them are the same as in `kubemoot/architecture/`; this
directory holds the rules that belong to kmoot (the kubemoot rule `memory-kmoot-commands` is
`CHECKED IN kmoot`, here).

| Path | What it is | Who maintains it |
|---|---|---|
| `adl/` | the rules: `DEFINE COMPONENT`, `DESCRIPTION`, `PATHS`, then `ASSERT`, `NEVER` or `WHEN ... THEN` lines, each with a unique `[id]` | the maintainers, by hand |
| `prompts/generate-fitness.md` | the prompt that generates `fitness/` and `fixtures/` from `adl/` (provenance) | the maintainers |
| `fitness/` | one function per rule, `fitness/<id>.sh`; helpers in `fitness/lib/` | generated, committed, never hand-edited |
| `fixtures/` | for each rule, one or more violations the function must fail on | generated, committed, never hand-edited |
| `verify/` | the four checks on the above, and tests of those checks | the maintainers, by hand, so a generator cannot loosen its own grader |

## The rules

| Rule | What it requires | Check |
|---|---|---|
| `memory-kmoot-commands` | kmoot keeps its memory commands: export (crew, Moot, person), import, add, edit, delete and clear | builds kmoot and reads each command's help for the command, its documented flags and the export scopes |
| `memory-kmoot-ompi-compliance` | kmoot keeps its OMPI export and import compliance tests and the spec fixtures, and they pass | the named tests exist, the fixtures exist, `go test -run TestOMPICompliance_` passes |
| `moot-kmoot-commands` | kmoot keeps its moot commands: list (with --output), create (with --namespace-pattern and --dry-run) and delete (with --yes and --dry-run) | builds kmoot and reads each command's help for the command and its documented flags |
| `tools-pinned-not-path` | kmoot runs only its pinned, checksum-checked helm and kind (or the program KUBEMOOT_HELM or KUBEMOOT_KIND names, as an absolute path), never one found on PATH, in five promises | each promise names its tests, which must exist and pass: no lookup, the resolver ignores PATH, a dry run runs neither, an override is used as given, every pin is HTTPS with a SHA-256 |

## The four checks

1. **The ADL is well formed** (`verify/lint-adl.sh`): structure, a unique id per rule, and every named
   path exists.
2. **One rule, one function** (`verify/traceability.sh`): every rule has `fitness/<id>.sh` and a
   fixture; every function names an existing rule and quotes its line verbatim.
3. **Each function is proven to fire** (`verify/run-fixtures.sh`): every fixture is a violation, and
   the function must fail on it.
4. **Generated, never hand-edited:** the functions come from the prompt. To change one, change the
   rule or the prompt and regenerate.

`bash architecture/verify/run-all.sh` runs the checks and every function on this tree;
`bash architecture/verify/test-verify.sh` tests the checks themselves. CI runs both in
`.github/workflows/architecture.yaml`.

## Changing a rule

A rule is removed or weakened only by a decision of the maintainers: the pull request deletes the ADL
line, its function and its fixtures together, and a commit says why (`feat!:` or a `Removes:` footer).
A red function means the change is wrong. Never delete a function, a fixture or a test to make a pull
request pass. A new command or flag is added to the function's list in the same pull request as the
code.
