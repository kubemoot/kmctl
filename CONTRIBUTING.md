# Contributing to kubectl kmoot (the kmctl repository)

The process for issues, pull requests, and commit conventions is on
[kubemoot.org](https://kubemoot.org/docs/community/contributing/). This page covers
what is specific to this repository.

## Release notes

Release notes list only user-facing commits (breaking, `feat`, `fix`, `perf`). Add the trailer `Release-Notes: keep` to a commit of another kind that users should read about; see the release-actions README.

## Build from source

You need the Go version named in `go.mod`.

```bash
make build      # build the ./kubectl-kmoot binary
make test       # unit tests with coverage
make test-race  # unit tests with the race detector (needs CGO)
make lint       # golangci-lint (cyclomatic complexity <= 10, cognitive complexity <= 15, repeated strings, dupl, fmt)
make hooks      # install the pre-commit gate (gofmt + lint)
make verify     # what CI's short gate runs: tidy check, build, tests, lint
```

Run `make verify` before every push. A pre-push hook runs it for you; enable it once per
clone with `pre-commit install --hook-type pre-push` (install
[pre-commit](https://pre-commit.com) with `pipx install pre-commit`). pre-commit will not
install while `make hooks` has set `core.hooksPath`; unset it first. CI stays the authority.

A build from source reports the module or commit it was built from as its version. The
released binaries carry the release version, stamped at build time.

## Quality gates

- `golangci-lint` with `gocyclo` (cyclomatic complexity of 10 or less), `gocognit` (cognitive
  complexity of 15 or less, tests included), `goconst` (a string of 5 or more characters
  3 times, tests excluded) and `dupl`, plus
  `gofmt` and `goimports`, enforced by the pre-commit hook and in CI.
- A SonarQube quality report (`.github/workflows/quality.yaml`) runs in parallel with CI
  and never blocks builds.
- Every command ships with unit tests; see [TESTING.md](TESTING.md) for the test tiers.
- **The scaffold applies.** `make test-scaffold-applies` proves that what `kubectl kmoot crew init`
  writes (and `kubectl kmoot agent add` adds to it) is a crew the Kubemoot API accepts. For the default coordinator crew with one agent of each role, and for the kubernetes-reader starter of one to five agents, the bundle and
  the chart (rendered with `helm template`) are applied to an ephemeral API server loaded
  with Kubemoot's CRDs, with strict field validation, so a field Kubemoot renamed or
  removed is an error rather than silently dropped, and each object is read back to check
  nothing was pruned. A control in the test confirms the strict check does refuse an
  undeclared field. A unit test also checks that the scaffold names none of the old
  workspace names. It needs `helm` and takes about 15 seconds including the first
  download of the API server binaries. CI runs it on every push and pull request against
  Kubemoot `main`'s CRDs, and Publish Release runs it, dry runs included, before anything
  is tagged, against the CRDs of the Kubemoot release `go.mod` pins.

## Releases

Every merge to `main` tags a release candidate; the version comes from conventional
commits. A maintainer runs Publish Release to tag the final version, and `goreleaser`
publishes the cross-platform binaries to a GitHub Release. See
[Releases and Versioning](https://kubemoot.org/docs/community/releases/).

## Dependency updates

[Renovate](https://docs.renovatebot.com/) (Mend's hosted app) opens the pull requests that
keep dependencies and pinned versions current. Its configuration is `renovate.json`, which
extends the shared preset in `kubemoot/.github` (`default.json`). Dependabot version updates
are off; GitHub's Dependabot security alerts stay on.

- Renovate runs early on Mondays (US Eastern) and lists everything behind, pending or held
  in the "Dependency Dashboard" issue of the repository.
- Patch updates arrive as one grouped pull request per ecosystem, minor updates as another.
  Security fixes open at once, outside the schedule, with the `security` label.
- A pull request merges on its own only when it is a patch update or a security fix, its
  required checks pass, it touches nothing under `.github/workflows` or `.github/actions`,
  and no release sitting is under way (the organization variable `RELEASE_SITTING` is empty).
  Renovate's own auto-merge is off; a repository workflow turns on GitHub auto-merge.
- Minor updates wait for the maintainers' weekly pass. Major updates wait on the
  dashboard until a maintainer approves them there. Workflow-file updates take a maintainer's
  review and merge.
- Renovate pull requests are exempt from the sign-off check, as Dependabot's are; a
  maintainer reviews what they merge.
