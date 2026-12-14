package install

import (
	"strings"
	"testing"

	"github.com/kubemoot/kmctl/internal/clierr"
)

func toolsRig(t *testing.T, goos string, missing ...string) *installRig {
	t.Helper()
	have := map[string]bool{}
	for _, m := range missing {
		have[m] = false
	}
	return newRig(t, "ollama-local", depsOpts{goos: goos, have: have, vmstat: "page size of 16384 bytes\nPages free: 900000.\n"})
}

func TestMissingToolCommandsPerPlatform(t *testing.T) {
	for goos, want := range map[string][]string{
		"windows": {"helm: winget install Helm.Helm", "kind: winget install Kubernetes.kind", "Docker Desktop"},
		"darwin":  {"helm: brew install helm", "kind: brew install kind", "kubectl: brew install kubectl"},
		"linux":   {"get-helm-3 | bash", "https://kind.sigs.k8s.io/dl/latest/kind-linux-amd64", "docker.com/engine/install"},
	} {
		d := &Deps{GOOS: goos, Have: func(string) bool { return false }}
		err := d.refuseMissing(d.missingTools(true))
		ce, ok := clierr.As(err)
		expect(t, ok, "%s: %v", goos, err)
		expectContains(t, ce.Message, "Missing tools: kubectl, helm, docker, kind", "Nothing was changed")
		expectContains(t, ce.Hint, want...)
		expect(t, strings.Contains(ce.Hint, "new PowerShell window") == (goos == "windows"), "%s: PATH note %q", goos, ce.Hint)
	}
}

func TestSeveralMissingToolsAreOneRefusalAndNothingChanges(t *testing.T) {
	rig := toolsRig(t, "linux", "helm", "kind")
	err := rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true})
	ce, ok := clierr.As(err)
	expect(t, ok && strings.Contains(ce.Message, "Missing tools: helm, kind"), "refusal: %v", err)
	expect(t, !rig.runner.has("kind", "create") && !rig.runner.has("helm", "upgrade") && !rig.runner.has("kubectl", "apply"), "a refused install changed something: %v", rig.runner.ran())
}

func TestAnExistingContextNeedsNoDockerOrKind(t *testing.T) {
	rig := toolsRig(t, "linux", "docker", "kind")
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true})
	expect(t, err == nil, "an existing context does not need docker or kind: %v", err)
}

func TestDryRunWithMissingToolsShowsThePlan(t *testing.T) {
	rig := toolsRig(t, "darwin", "helm", "docker", "kind")
	err := rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true, DryRun: true, RealCommand: "kubectl kmoot install --new-kind"})
	expect(t, err == nil, "a dry run goes on: %v\n%s", err, rig.out)
	expectContains(t, flatten(rig.out.String()), "Missing tools ", "helm: brew install helm", "Install these, then run: kubectl kmoot install --new-kind", "Dry run: nothing was changed")
	expectAbsent(t, rig.out.String(), "To install for real")
}

func TestToolURLIsTheFallbackForAnotherPlatform(t *testing.T) {
	expect(t, installFor("plan9", toolHelm) == "https://helm.sh/docs/intro/install/", "helm on plan9: %q", installFor("plan9", toolHelm))
	expect(t, installFor("linux", toolHelm) != toolURL(toolHelm), "a listed platform has its own line")
}

func TestGoingBackFromANewKindClusterDropsItsMissingTools(t *testing.T) {
	rig := newRig(t, "ollama-host", depsOpts{http: &ollamaFake{}, accel: map[string]string{"nvidia-smi": smi5070}, have: map[string]bool{toolDocker: false, toolKind: false}})
	o := Options{DryRun: true, ModeSet: true, KindName: DefaultKindName, RealCommand: "kubectl kmoot install"}
	// where: new kind (docker and kind are missing); server: b back to where; where: prod; server 1; model 1
	err := (&Installer{D: rig.Deps, UI: plainUI(rig.testDeps, "1\nb\n2\n1\n1\n"), O: o}).Run(t.Context())
	expect(t, err == nil, "install: %v\n%s", err, rig.out)
	out := rig.out.String()
	expectContains(t, flatten(out), "Where the existing context prod")
	expectAbsent(t, out[strings.LastIndex(out, "What the install will do"):], "Missing tools", "Install these")
}
