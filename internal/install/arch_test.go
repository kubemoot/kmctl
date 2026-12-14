package install

import (
	"errors"
	"testing"
)

func TestArchVerdictBranches(t *testing.T) {
	for _, tc := range []struct {
		name     string
		archs    []string
		emulated bool
		warn     string
		refuse   bool
	}{
		{"amd64", []string{"amd64"}, false, "", false},
		{"x86_64 is amd64", []string{"x86_64", "amd64"}, true, "", false},
		{"no nodes read", nil, false, "", false},
		{"arm64 on a Mac under Docker Desktop", []string{"arm64"}, true, warnEmulation, false},
		{"aarch64 is arm64", []string{"aarch64"}, true, warnEmulation, false},
		{"arm64 elsewhere is refused", []string{"arm64", "arm64"}, false, "", true},
		{"mixed warns and goes on", []string{"arm64", "amd64"}, false, warnMixedNodes, false},
		{"mixed warns on a Mac too", []string{"arm64", "amd64"}, true, warnMixedNodes, false},
	} {
		warn, refuse := archVerdict(tc.archs, tc.emulated)
		expect(t, warn == tc.warn && refuse == tc.refuse, "%s: warn %q refuse %v", tc.name, warn, refuse)
	}
}

func TestExistingArm64ContextIsRefusedAndNotedInTheMenu(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	rig.kube.clusters["prod"] = newTestCluster(t, clusterOpts{archs: []string{"arm64"}})
	_, _, err := rig.Preflight(t.Context(), "prod", nil)
	expect(t, errors.Is(err, errArm64), "refusal: %v", err)
	expectContains(t, message(err), "images are built for amd64 only; this cluster's nodes are arm64", "Nothing was changed")
	expect(t, contextNote(err) == noteARM64, "menu note %q", contextNote(err))
}

func TestArm64DockerDesktopOnAMacWarnsAndGoesOn(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{goos: "darwin", vmstat: "page size of 16384 bytes\nPages free: 900000.\n"})
	rig.kube.clusters["docker-desktop"] = newTestCluster(t, clusterOpts{archs: []string{"arm64"}})
	rig.kube.names = append(rig.kube.names, "docker-desktop")
	err := rig.install("", Options{Context: "docker-desktop", ModelServer: "cpu", Yes: true, DryRun: true, RealCommand: "kubectl kmoot install"})
	expect(t, err == nil, "a Mac goes on: %v\n%s", err, rig.out)
	expectContains(t, flatten(rig.out.String()), "Architecture ", "Rosetta in Docker Desktop")
}

func TestAmd64ClusterHasNoArchitectureField(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, DryRun: true, RealCommand: "kubectl kmoot install"})
	expect(t, err == nil, "install: %v", err)
	expectAbsent(t, rig.out.String(), "Architecture:")
}

func TestNewKindOnArm64DockerRefusesOnLinuxAndWarnsOnAMac(t *testing.T) {
	linux := newRig(t, "ollama-local", depsOpts{dockerArch: "aarch64"})
	err := linux.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true})
	expectContains(t, message(err), "images are built for amd64 only")
	expect(t, !linux.runner.has("kind", "create"), "nothing was created")
	mac := newRig(t, "ollama-local", depsOpts{goos: "darwin", dockerArch: "arm64", vmstat: "page size of 16384 bytes\nPages free: 900000.\n"})
	err = mac.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true, DryRun: true, RealCommand: "kubectl kmoot install"})
	expect(t, err == nil, "a Mac goes on: %v", err)
	expectContains(t, mac.out.String(), "Architecture ")
	x86 := newRig(t, "ollama-local", depsOpts{dockerArch: "x86_64"})
	expect(t, x86.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true, DryRun: true, RealCommand: "kubectl kmoot install"}) == nil, "x86_64 is fine")
	expectAbsent(t, x86.out.String(), "Architecture:")
}
