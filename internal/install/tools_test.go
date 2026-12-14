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
		"windows": {"Docker Desktop"},
		"darwin":  {"kubectl: brew install kubectl"},
		"linux":   {"docker.com/engine/install"},
	} {
		d := &Deps{GOOS: goos, Have: func(string) bool { return false }}
		err := d.refuseMissing(d.missingTools(true))
		ce, ok := clierr.As(err)
		expect(t, ok, "%s: %v", goos, err)
		expectContains(t, ce.Message, "Missing tools: kubectl, docker", "Nothing was changed")
		expectAbsent(t, ce.Hint, "helm", "kind")
		expectContains(t, ce.Hint, want...)
		expect(t, strings.Contains(ce.Hint, "new PowerShell window") == (goos == "windows"), "%s: PATH note %q", goos, ce.Hint)
	}
}

// helm and kind are never looked for on the machine: kmoot fetches its own.
func TestHelmAndKindAreNeverMissingTools(t *testing.T) {
	d := &Deps{GOOS: "linux", Have: func(tool string) bool { return tool != toolHelm && tool != toolKind }}
	expect(t, len(d.missingTools(true)) == 0, "helm and kind are not on this machine and that is fine: %v", d.missingTools(true))
}

func TestSeveralMissingToolsAreOneRefusalAndNothingChanges(t *testing.T) {
	rig := toolsRig(t, "linux", "kubectl", "docker")
	err := rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true})
	ce, ok := clierr.As(err)
	expect(t, ok && strings.Contains(ce.Message, "Missing tools: kubectl, docker"), "refusal: %v", err)
	expect(t, !rig.runner.has("kind", "create") && !rig.runner.has("helm", "upgrade") && !rig.runner.has("kubectl", "apply"), "a refused install changed something: %v", rig.runner.ran())
}

func TestAnExistingContextNeedsNoDockerOrKind(t *testing.T) {
	rig := toolsRig(t, "linux", "docker", "kind")
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true})
	expect(t, err == nil, "an existing context does not need docker or kind: %v", err)
}

func TestDryRunWithMissingToolsShowsThePlan(t *testing.T) {
	rig := toolsRig(t, "darwin", "kubectl", "docker")
	err := rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true, DryRun: true, RealCommand: "kubectl kmoot install --new-kind"})
	expect(t, err == nil, "a dry run goes on: %v\n%s", err, rig.out)
	expectContains(t, flatten(rig.out.String()), "Missing tools ", "kubectl: brew install kubectl", "Install these, then run: kubectl kmoot install --new-kind", "Dry run: nothing was changed")
	expectAbsent(t, rig.out.String(), "To install for real")
}

func TestToolURLIsTheFallbackForAnotherPlatform(t *testing.T) {
	expect(t, installFor("plan9", toolDocker) == "https://docs.docker.com/get-docker/", "docker on plan9: %q", installFor("plan9", toolDocker))
	expect(t, installFor("linux", toolDocker) != toolURL(toolDocker), "a listed platform has its own line")
}

func TestGoingBackFromANewKindClusterDropsItsMissingTools(t *testing.T) {
	rig := newRig(t, "ollama-host", depsOpts{http: &ollamaFake{}, accel: map[string]string{"nvidia-smi": smi5070}, have: map[string]bool{toolDocker: false}})
	o := Options{DryRun: true, ModeSet: true, KindName: DefaultKindName, RealCommand: "kubectl kmoot install"}
	// where: new kind (docker and kind are missing); server: b back to where; where: prod; server 1; model 1
	err := (&Installer{D: rig.Deps, UI: plainUI(rig.testDeps, "1\nb\n2\n1\n1\n"), O: o}).Run(t.Context())
	expect(t, err == nil, "install: %v\n%s", err, rig.out)
	out := rig.out.String()
	expectContains(t, flatten(out), "Where the existing context prod")
	expectAbsent(t, out[strings.LastIndex(out, "What the install will do"):], "Missing tools", "Install these")
}
