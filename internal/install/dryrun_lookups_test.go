package install

import (
	"errors"
	"strings"
	"testing"

	"github.com/kubemoot/kmctl/internal/clierr"
)

const (
	dockerPS     = "ps"
	rigServer    = "ollama-local"
	dryRunFailed = "dry run: %v\n%s"
)

func isDockerPS(c call) bool { return c.Name == toolDocker && len(c.Args) > 0 && c.Args[0] == dockerPS }

// A dry run asks Docker, not kind, whether the cluster name is taken, by the label kind puts on its node containers.
func TestDryRunKindNameTakenIsAskedOfDocker(t *testing.T) {
	noOverrides(t)
	rig := newRig(t, rigServer, depsOpts{respond: func(c call) (string, error) {
		if isDockerPS(c) {
			return "kubemoot-control-plane\n", nil
		}
		return "", nil
	}})
	err := rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true, DryRun: true})
	ce, ok := clierr.As(err)
	expect(t, ok && strings.Contains(ce.Message, "named kubemoot already exists"), "err = %v", err)
	expect(t, rig.runner.has(toolDocker, "ps", "-a", "--filter", "label=io.x-k8s.kind.cluster=kubemoot"), "docker was not asked by label: %v", rig.runner.ran())
	expect(t, !ranTool(rig, toolKind) && !ranTool(rig, toolHelm), "a dry run ran helm or kind: %v", rig.runner.ran())
}

func TestDryRunKindNameFreeGoesOn(t *testing.T) {
	noOverrides(t)
	rig := newRig(t, rigServer, depsOpts{})
	err := rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true, DryRun: true})
	expect(t, err == nil, dryRunFailed, err, rig.out)
	expect(t, rig.runner.has(toolDocker, "ps", "-a"), "docker was not asked: %v", rig.runner.ran())
}

// Docker that cannot answer is said in the plan; the dry run does not fail. A real install stops before any change.
func TestKindNameLookupThatFailsIsSaidInADryRunAndStopsARealInstall(t *testing.T) {
	noOverrides(t)
	failing := func(c call) (string, error) {
		if isDockerPS(c) {
			return "", errors.New("Cannot connect to the Docker daemon")
		}
		return "", nil
	}
	dry := newRig(t, rigServer, depsOpts{respond: failing})
	err := dry.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true, DryRun: true})
	expect(t, err == nil, dryRunFailed, err, dry.out)
	expectContains(t, flatten(dry.out.String()), "could not check whether a kind cluster named kubemoot exists")
	actual := newRig(t, rigServer, depsOpts{respond: failing})
	err = actual.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true})
	ce, ok := clierr.As(err)
	expect(t, ok && strings.Contains(ce.Message, "could not list"), "real install: %v", err)
	expect(t, !actual.runner.has("kind", "create"), "kind create ran: %v", actual.runner.ran())
}

// A dry run asks kubectl for the Helm release Secret to learn whether Kubemoot is installed.
func TestDryRunInstalledIsAskedOfKubectlByTheHelmReleaseSecret(t *testing.T) {
	noOverrides(t)
	rig := newRig(t, rigServer, depsOpts{helmInstalled: true})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, DryRun: true})
	ce, ok := clierr.As(err)
	expect(t, ok && strings.Contains(ce.Message, "already installed in context prod"), "err = %v", err)
	expect(t, rig.runner.has("kubectl", "--context prod", "get secret", "-n kubemoot", "owner=helm,name=kubemoot-operator", "type=helm.sh/release.v1"), "kubectl was not asked: %v", rig.runner.ran())
	expect(t, !ranTool(rig, toolHelm), "a dry run ran helm: %v", rig.runner.ran())
}

func TestDryRunNotInstalledGoesOn(t *testing.T) {
	noOverrides(t)
	rig := newRig(t, rigServer, depsOpts{})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, DryRun: true})
	expect(t, err == nil, dryRunFailed, err, rig.out)
}

// A cluster that does not answer the Secret lookup is said in the plan; the dry run does not fail.
func TestDryRunWhereTheSecretLookupFailsSaysSoAndGoesOn(t *testing.T) {
	noOverrides(t)
	rig := newRig(t, rigServer, depsOpts{secretLookupDown: true})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, DryRun: true})
	expect(t, err == nil, dryRunFailed, err, rig.out)
	expectContains(t, flatten(rig.out.String()), "could not check for a kubemoot-operator release in context prod")
}

// Without helm the plan still names the embedding model: the installer files list it among the CPU install's downloads.
func TestDryRunNamesTheEmbeddingModelWithoutHelm(t *testing.T) {
	noOverrides(t)
	rig := newRig(t, rigServer, depsOpts{embedModel: "must-not-be-read-from-helm"})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, DryRun: true})
	expect(t, err == nil, dryRunFailed, err, rig.out)
	out := flatten(rig.out.String())
	expectContains(t, out, "Embeddings nomic-embed-text (expected; confirmed at install")
	expectAbsent(t, out, "must-not-be-read-from-helm")
}

func TestEmbeddingModelOfTheInstallerFiles(t *testing.T) {
	for name, tc := range map[string]struct {
		facts CPUFacts
		want  string
	}{
		"none listed":           {CPUFacts{Model: "chat"}, ""},
		"an image only":         {CPUFacts{Model: "chat", Downloads: []downloadSize{{Image: "ollama/ollama", SizeGB: 3}}}, ""},
		"the chat model itself": {CPUFacts{Model: "chat", Downloads: []downloadSize{{Model: "chat"}}}, ""},
		"the first other model": {CPUFacts{Model: "chat", Downloads: []downloadSize{{Image: "x"}, {Model: "embed"}, {Model: "later"}}}, "embed"},
	} {
		if got := tc.facts.embeddingModel(); got != tc.want {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
}

// A real install whose chart cannot be read stops with the failure and changes nothing; a dry run only guesses the name.
func TestEmbeddingModelOfAChartThatCannotBeReadStopsARealInstall(t *testing.T) {
	noOverrides(t)
	actual := newRig(t, rigServer, depsOpts{valuesDown: "chart registry unreachable"})
	err := actual.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true})
	ce, ok := clierr.As(err)
	expect(t, ok && strings.Contains(ce.Message, "chart registry unreachable") && strings.Contains(ce.Message, "embedding model"), "real install: %v", err)
	expect(t, !actual.runner.has("helm", "upgrade"), "helm upgrade ran: %v", actual.runner.ran())
	expectAbsent(t, flatten(actual.out.String()), "expected; confirmed at install")
	dry := newRig(t, rigServer, depsOpts{valuesDown: "chart registry unreachable"})
	err = dry.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, DryRun: true})
	expect(t, err == nil, dryRunFailed, err, dry.out)
	expectContains(t, flatten(dry.out.String()), "expected; confirmed at install")
}

// With kind set to another provider, Docker cannot say whether the name is taken: the plan says the check was skipped.
func TestKindNameCheckIsSkippedForAProviderOtherThanDocker(t *testing.T) {
	noOverrides(t)
	t.Setenv("KIND_EXPERIMENTAL_PROVIDER", "podman")
	rig := newRig(t, rigServer, depsOpts{})
	err := rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true, DryRun: true})
	expect(t, err == nil, dryRunFailed, err, rig.out)
	expectContains(t, flatten(rig.out.String()), "check for an existing kind cluster named kubemoot was skipped")
	expect(t, !rig.runner.has(toolDocker, "ps", "-a"), "docker was asked: %v", rig.runner.ran())
	expect(t, !rig.runner.has("kind"), "kind ran: %v", rig.runner.ran())
}

// Docker as the provider, named or not, is asked as usual.
func TestKindNameCheckGoesOnForTheDockerProvider(t *testing.T) {
	noOverrides(t)
	t.Setenv("KIND_EXPERIMENTAL_PROVIDER", "docker")
	rig := newRig(t, rigServer, depsOpts{})
	err := rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true, DryRun: true})
	expect(t, err == nil, dryRunFailed, err, rig.out)
	expectAbsent(t, flatten(rig.out.String()), "was skipped")
	expect(t, rig.runner.has(toolDocker, "ps", "-a"), "docker was not asked: %v", rig.runner.ran())
}
