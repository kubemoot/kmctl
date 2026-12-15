# Testing strategy

kubectl kmoot is a thin client over Kubemoot's Kubernetes CRDs (via the dynamic client, no
compile-time dependency on the operator's CRD Go types; `memory export` imports only
the operator's public OMPI export package, `operator/pkg/crewmemory/ompi`). The risk that comes with that
freedom is **drift**: if Kubemoot's CRDs change, kmoot can break silently. The testing
tiers below are designed around that risk and around one hard constraint:

> **Per-push CI must stay fast, must not require a running Kubemoot operator, and must
> never touch or disrupt the homelab cluster.** There is no staging cluster.

## Tier 1 - Unit + mocks (per-push CI)

Runs on every push/PR via `go test ./...` (and `make test`). Fast, fully isolated.

- Pure logic: output formatting, table rendering, field extraction, manifest parsing,
  API-group detection.
- CLI mechanics: command construction, flag/arg validation, help, completion presence.
- **Mocked cluster paths**: the client-go **fake dynamic client** + a static RESTMapper
  exercise the real `resource.List`/`Get` and `deleteByKindName` code paths in memory.

- **Commands that change state**: patches go to the fake dynamic client, which records
  the patch and its options, so a test proves the exact spec change, that `--dry-run`
  sends a server-side dry run and stores nothing, and that a Forbidden answer reads as
  "you are not allowed to patch ...". `memory export` runs against the fake
  API server, which serves the operator's export (built with the operator's own export code) and
  the Moot's door.
- **Memory writes** (`internal/cmd/memory_write_test.go`): `memory add`, `edit`, `delete` and
  `clear` run against the fake API server's aggregated report API, which answers as the operator
  does (success, 409, 404, 403, 422, 502 with and without the audit failure, invalid names, the
  clear confirmation, and the report Service fallback).
- **OMPI export compliance** (`internal/cmd/memory_compliance_test.go`): fixtures from the spec
  (`internal/cmd/testdata/ompi`), a schema check of every exported object and manifest, the
  required fields, and a pin to the spec version. They fail when the export is removed or drifts
  from the format; when the spec moves, update the pin, the fixtures and the export together.
- **OMPI import** (`internal/cmd/memory_import_test.go`): `memory import` against the fake aggregated
  report API: the zip and the spec's own examples are sent untouched, an export directory is
  checked and packed (the round trip with `memory export`), the counts and each refusal are
  printed, `--dry-run` and the Moot scope reach the operator, and the operator's refusals are explained.
- **Architecture rules** (`architecture/`): ADL rules and fitness functions that fail when a memory
  command or documented flag, or an OMPI compliance test, is removed. `bash architecture/verify/run-all.sh`;
  CI runs it in `.github/workflows/architecture.yaml`.

This is where coverage is maximized. Mocks let us test the cluster-calling code without a
cluster. What mocks can NOT model: real CRD schema validation and server-side-apply
upsert (the fake does not upsert on apply).

## Tier 2 - envtest (optional; scheduled/dispatch, NOT per-push)

`go test -tags=integration` against an **ephemeral, throwaway apiserver+etcd** started by
controller-runtime envtest. It loads the **current** Kubemoot CRDs (fetched read-only at
run time), so it catches schema/GVR drift and validates real server-side apply. It needs
no operator and never touches the homelab cluster, but it is not instant, so the drift
tests run on a **schedule + manual dispatch**, not on every push. Status: running nightly.

One envtest test is the exception and gates releases: `TestScaffoldApplies`
(`scripts/scaffold-applies.sh`, `make test-scaffold-applies`). It applies everything
`kubectl kmoot crew init` writes (bundle and chart: the coordinator crew, with and without an agent of each
role that `kubectl kmoot agent add` writes, and the kubernetes-reader starter of one to five agents) with strict field
validation and reads each object back, so it proves the scaffold makes a crew the Kubemoot
API accepts. It runs on every push against Kubemoot `main`'s CRDs and in Publish Release
(dry runs too) against the CRDs of the Kubemoot `go.mod` pins. The scripts set
`KMOOT_REQUIRE_SCAFFOLD_APPLIES`, so a missing prerequisite (helm, CRDs, API server
binaries) fails the gate instead of skipping it.

The scaffold's editor files have a second gate, `scripts/scaffold-in-editor.sh OPERATOR_DIR`.
It runs Red Hat's yaml-language-server (the engine of the Red Hat YAML extension) over a
bundle and a chart with the settings kmoot wrote, against the JSON Schemas generated from a
Kubemoot checkout's CRDs, and requires zero Problems. Two controls must show Problems (a
misspelled field, and a chart's templates read as plain YAML), so a clean result is not
vacuous. The schema is served from 127.0.0.1 and nothing else leaves the machine. It runs on
every push against Kubemoot `main`.

## Medium tier - kind e2e (pre-release staging only)

`scripts/e2e-kind.sh` starts a kind cluster with its own throwaway `KUBECONFIG` (your `~/.kube` is
never touched), installs the Kubemoot operator chart named by `KUBEMOOT_CHART` (a directory or an
`oci://` reference; `KUBEMOOT_CHART_VERSION` and `KUBEMOOT_HELM_ARGS` adjust it), and walks a crew's
life with kmoot: `moot create`, `crew init` (one coordinator), `apply`, `agent add` (created, unchanged, then configured after an
edit), `crew list/get/describe`, `moot get`, `crew delete`, `delete -f --ignore-not-found`,
`moot delete`, and a `kubectl` check that no Moot or Crew is left. Every wait polls a state; the
cluster is deleted on exit. `make test-e2e-kind` runs it. It runs only in the Staging workflow
(`.github/workflows/staging.yaml`, job `e2e`), never per push or pull request.

Staging tests the next release: unless `kubemoot_version` pins another, the e2e job installs the newest
Kubemoot release candidate (the newest `operator-chart-vX.Y.Z-rc.N` tag on main), which the `candidate`
job exports from Harbor on a homelab runner and the hosted job loads into kind. `kubemoot_version`
takes `X.Y.Z-rc.N`, `X.Y.Z` or `final` to reproduce a run (a pinned run is partial, never the full
run a release needs). Exit codes of `e2e-kind.sh`: 0 passed, 1 failed, 2 a tool is missing, 3 skipped
(it prints `SKIP: <reason>`; Staging fails the job, a skip is never green). Each run writes
`kubemoot <version>` to its job summary and to the `e2e-target` artifact (`e2e-target.txt`).

## Platform tests (Windows, macOS, arm64) and the krew install

GitHub's hosted Windows and macOS runners run no Linux containers, so no cluster starts there. What
they can prove is kmoot's own code on each platform, and that is tested in three places:

- **Windows short tests** (`ci.yaml`, job `windows-short`, every pull request and push to main):
  `go test -short` of `internal/toolcache`, `internal/install` and `internal/cmd` on `windows-latest`.
  No Docker, no cluster, no network. It catches path, `.exe`, zip and rename-over-a-running-program
  bugs on every change. Zip extraction (traversal, a link or directory in place of the program, a
  missing member), kind saved as `kind.exe`, the unpinned Windows arm64 kind, the cache under
  `%LocalAppData%` and `KUBEMOOT_HELM` or `KUBEMOOT_KIND` paths with spaces and a drive letter are unit
  tests that run on every OS.
- **platforms** (`staging.yaml`, six hosted runners: Linux, macOS and Windows, amd64 and arm64, one
  independent cell each): the `medium`-tagged tests fetch the real pinned helm and kind from their
  publishers with the compiled-in checksums and run them (a Renovate bump without new sums fails
  here), check a cache hit, a corrupted file fetched again and two processes fetching at once, and
  build the real `kubectl-kmoot` and run `install --dry-run` with no helm or kind on PATH and an empty
  home: it must print the pinned versions, fetch nothing, exit 0 and, where Docker is missing, say so.
  Windows arm64 has no pinned kind: the test expects the refusal that names `KUBEMOOT_KIND`.
  Run by hand: `go test -tags medium -run '^TestReal' ./internal/toolcache/ .`
- **krew** (`staging.yaml`, the same six cells): `scripts/krew-install-test.sh` installs the plugin
  through a pinned krew from a GoReleaser snapshot (`kubectl krew install --manifest --archive`),
  checks the binary and `LICENSE` are installed, the stamped version and the `kubectl kmoot` prefix
  show, and uninstalls. The manifest is rendered by `internal/krewtmpl`, the one renderer the manifest
  unit test and the release dry run use too. krew-index is never contacted.
  `scripts/krew-install-test.test.sh` tests the script with fakes in the short CI.

The full Windows install into a cluster (the rows of the install matrix that need Docker) is a
hand run at the release walkthrough; no Windows machine is registered as a runner.

Publish Release has one more krew step: a dry run renders the manifest for its snapshot and says in
the summary whether the krew-release-bot would run; a real run with the `krew_bump` input true opens
the krew-index version bump after the release is public. `krew_bump` is false by default and the bot
never runs on a dry run or for a prerelease (`.github/scripts/krew-bump-plan.sh`, tested by
`test-krew-bump-plan.sh`); it stays off until the first krew-index pull request has been accepted.

## Fuzz targets (seeds per-push, fuzzing in Staging)

The code that parses bytes from outside has native Go fuzz targets (`func FuzzXxx(f *testing.F)`
in `fuzz_test.go`): the manifests archive extractor and the `sha256sum` line matcher, the helm and
kind archive extractors (tar.gz and zip), the manifest YAML reader, the discussion event stream
reader and the server address parser. Each target states a property (nothing is written outside
the directory, a match means the digest is really listed, an accepted address is a valid URL) and
carries a seed corpus: the `f.Add` inputs and any `testdata/fuzz/<target>/` file. The seeds run as
ordinary unit tests in `make test`, so the Short CI covers them. The Staging workflow runs each
target briefly through `.github/workflows/fuzz.yaml` (`fuzz-targets.sh run 30s`); a dispatch of
`fuzz.yaml` runs them longer. A crash a fuzzer finds becomes a fix and a committed regression
seed in the same pull request, never an ignore. Run one locally with
`go test -run='^$' -fuzz='^FuzzUnpack$' -fuzztime=30s ./internal/install`.

## Tier 3 - e2e dogfood (manual; lives in Kubemoot's e2e)

The real "does kmoot still work against real Kubemoot" check belongs in **Kubemoot's own
e2e suite**, which already has a cluster context. Those tests should **drive Kubemoot via
kubectl kmoot** (create a crew, run a fitness suite to completion, then delete all) - eating our
own dog food. This is long-running, runs against a live cluster deliberately (never in
kubectl kmoot's per-push CI), and is self-isolating (own namespace + cleanup). Status: planned
(a card in the kubemoot repo).

## Summary

| Tier | Where | When | Needs cluster? | Needs operator? | Catches |
|---|---|---|---|---|---|
| 1 unit + mocks | kmoot CI | every push | no | no | logic, mechanics, client code paths |
| 2 envtest | kmoot (scheduled; scaffold test every push and release) | nightly/dispatch | no (ephemeral) | no | CRD schema drift, real apply |
| 3 e2e dogfood | kubemoot e2e | manual | yes (live) | yes | end-to-end reality, real drift |
