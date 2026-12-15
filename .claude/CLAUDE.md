DEFINE DOMAIN kmoot
DESCRIPTION The Kubemoot CLI (Go + Cobra).

# Role

DEFINE COMPONENT cli-role
DESCRIPTION kmoot is a convenience client, not a control plane

ASSERT kmoot is the command-line tool for working with crews and Kubemoot - the scriptable counterpart to the CrewForge IDE
ASSERT everything Kubemoot manages is a Kubernetes resource; kmoot is a typed client over those resources plus live-stream helpers
NEVER implement lifecycle logic in kmoot (namespace create/delete, Job management, cascading cleanup) - the operator owns that via finalizers and owner refs
WHEN a write is needed THEN apply/delete the Kubemoot CRDs (server-side apply); let the operator reconcile
ASSERT mirrors the CrewForge boundary - a CRD editor + read helpers, nothing more

# UX consistency

DEFINE COMPONENT cli-ux
DESCRIPTION Look and feel consistent with kubectl / istioctl / helm

ASSERT command structure is HYBRID noun-verb (the istioctl/helm consensus): resources are noun-first and scoped (crew list/get, agent list/get, prompt/model, fitness list/get/scenarios/run, conversation ask/watch) so `kubectl kmoot <noun> --help` shows a clean per-resource action list and completion scales; cross-cutting actions are global verbs (create, apply -f, delete, status, info, version, completion)
NEVER add a top-level generic verb like `get`/`describe` that takes a resource type - it fractures the noun-verb model (you would have both `kubectl kmoot get crews` and `kubectl kmoot crew list`). apply/delete are the only kubectl-style verbs, and only because they are type-agnostic manifest ops (like `helm install`)
ASSERT use Cobra + genericclioptions; global flags --kubeconfig, --context, -n/--namespace, -A, -o {table|yaml|json|kyaml|name|wide}, -v
ASSERT every command has a short + long description and runnable Examples in --help
ASSERT shell completion (bash/zsh/fish/powershell) stays enabled (Cobra built-in completion command)
ASSERT live discussion/fitness streaming is over HTTP/SSE using the active kubectl context + credentials - NEVER client-side NATS
ASSERT memory lives in the Moot store, which kmoot never reaches directly: `memory export` downloads the operator's OMPI export (scope crew or moot) and, for a person's own memory, reads the Moot's door and builds the export with the operator's public operator/pkg/crewmemory/ompi package (the one OMPI mapping, never copied); `memory add`, `edit`, `delete` and `clear` change facts only through the operator's memory API (aggregated reports.kubemoot.ai, else the report Service) as the caller, with no NATS address; they are a kept feature
ASSERT a Moot is cluster scoped, named for its project, and owns the one namespace the operator makes from its `namespacePattern` and records in `status.namespace`; every namespace with a crew has a Moot (the operator creates one when none is declared), found as the Moot whose `status.namespace` is the namespace, never by a name (`moot`) or a namespaced get: kmoot has no per-crew gateway path, and a Moot that does not exist yet is "being created" and sends nothing
ASSERT a person lists Moots only through the operator's reports API (`GET /apis/reports.kubemoot.ai/v1alpha1/moots`, which lists the Moots whose namespace they may view), as `kubectl kmoot moot list`, the crew's MOOT column and every lookup do; the cluster's own list of Moots is the fallback only where that API is not installed
ASSERT `moot create` and `moot delete` write only the cluster-scoped Moot resource: the operator creates the namespace and, in the Moot's finalizer, deletes the crews, the data and the namespace it created, so kmoot never creates or deletes a namespace; `moot delete` lists the crews, says their data and the namespace go, offers `kubectl kmoot memory export` first and asks (`--yes`, `--dry-run`)
ASSERT the OMPI export compliance tests (internal/cmd/memory_compliance_test.go, fixtures in internal/cmd/testdata/ompi) are pinned to one spec version; keep them passing and update the pin, fixtures and export together when the spec moves
NEVER publish a message on the discussion subjects or purge a discussion stream from kmoot: stopping, pausing and deleting a discussion, and unloading a model, need an endpoint on the Kubemoot side that checks the caller; kmoot asks through the gateway or does not do it
ASSERT loosely bound - no homelab topology baked in; discover model servers/models/namespaces from the cluster at runtime

# Quality and tests

DEFINE COMPONENT cli-quality
DESCRIPTION Gates from day one

ASSERT golangci-lint enforces gocyclo CC<=10, gocognit 15 (tests included, go:S3776), goconst 3 occurrences of length 5 (tests excluded, go:S1192) and dupl
ASSERT run gates: make lint (golangci-lint), make test (unit tests with coverage)
ASSERT before every push run make verify (tidy check, build, tests, lint: what CI's short gate runs); the pre-push hook (.pre-commit-config.yaml, `pre-commit install --hook-type pre-push`) runs it
ASSERT every command lands WITH its unit tests (Cobra command tests + fake-dynamic-client coverage of its cluster code path)
ASSERT three test tiers (see TESTING.md): (1) unit+mocks per-push CI - fast, no cluster, no operator, uses the client-go fake dynamic client for list/get/delete paths; (2) envtest scheduled/dispatch for CRD schema drift; (3) e2e dogfood in Kubemoot's own e2e, driving Kubemoot via kmoot
ASSERT per-push CI MUST stay fast, MUST NOT require a running operator, and MUST NEVER touch or disrupt the homelab cluster (there is no staging cluster) - mock the cluster, never reach for the real one in CI
ASSERT kmoot uses the dynamic client, so DRIFT (CRD changes) is the main test risk - the drift guard is Tier 2 envtest against current CRDs + Tier 3 dogfood, NOT per-push CI
ASSERT fix what SonarQube flags (.github/workflows/quality.yaml)
ASSERT goreleaser publishes binaries on push to main (conventional commits drive the SemVer bump)

# Types

DEFINE COMPONENT cli-types
DESCRIPTION One source of truth for CRD schemas

ASSERT import the operator's api/v1alpha1 Go types rather than redefining CRD schemas
WHEN the operator's API package is not importable THEN add the (additive) exposure in the operator, do not copy types

# Architecture rules

DEFINE COMPONENT cli-architecture-rules
DESCRIPTION kmoot's own rules are ADL in architecture/adl/, proved by fitness functions that run in CI

ASSERT the rules live in architecture/adl/, the functions in architecture/fitness/ and the violation fixtures in architecture/fixtures/; the pattern is kubemoot/architecture (skill adl-fitness) and architecture/README.md holds the layout
ASSERT run them with `bash architecture/verify/run-all.sh` and test the checks with `bash architecture/verify/test-verify.sh`; CI runs both in .github/workflows/architecture.yaml
ASSERT kmoot keeps its memory commands (export, import, add, edit, delete, clear) and their documented flags, and its OMPI export and import compliance tests with the spec fixtures
NEVER remove a command, a flag, a test or a rule to make a change pass: a red function means the change is wrong
ASSERT kmoot keeps its moot commands (list, create with --namespace-pattern, delete with --yes) and their documented flags; rule moot-kmoot-commands
WHEN a memory or moot command or flag is added THEN add it to the function's list in the same pull request
