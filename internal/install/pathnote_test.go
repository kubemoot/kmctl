package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kubemoot/kmoot/internal/toolcache"
)

// decoyOnPath puts a helm and a kind on PATH that leave a marker file if anything runs them, and returns the marker.
func decoyOnPath(t *testing.T) string {
	t.Helper()
	dir, marker := t.TempDir(), filepath.Join(t.TempDir(), "ran")
	for _, tool := range []string{toolHelm, toolKind} {
		script := "#!/bin/sh\necho " + tool + " >> '" + marker + "'\nexit 1\n"
		if err := os.WriteFile(filepath.Join(dir, tool), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	return marker
}

func pathRig(t *testing.T) *installRig {
	t.Helper()
	rig := newRig(t, rigServer, depsOpts{})
	rig.OnPath = onPath
	return rig
}

// A helm and a kind on PATH are mentioned in one line each, with no version for the person's copy, and are never run.
func TestHelmAndKindOnPATHAreMentionedAndNeverExecuted(t *testing.T) {
	noOverrides(t)
	marker := decoyOnPath(t)
	rig := pathRig(t)
	err := rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true, DryRun: true})
	expect(t, err == nil, dryRunFailed, err, rig.out)
	out := flatten(rig.out.String())
	expectContains(t, out,
		"Using the pinned helm "+toolcache.Version(toolHelm)+"; a helm is on your PATH (set KUBEMOOT_HELM to use it).",
		"Using the pinned kind "+toolcache.Version(toolKind)+"; a kind is on your PATH (set KUBEMOOT_KIND to use it).")
	expect(t, strings.Count(out, "a helm is on your PATH") == 1, "the helm note must show once:\n%s", out)
	_, statErr := os.Stat(marker)
	expect(t, os.IsNotExist(statErr), "a program found on PATH was run")
	expect(t, !ranTool(rig, toolHelm) && !ranTool(rig, toolKind), "ran helm or kind: %v", rig.runner.ran())
}

// A real install shows the note too, and an existing cluster has no kind to mention.
func TestRealInstallMentionsOnlyTheToolsItUses(t *testing.T) {
	noOverrides(t)
	marker := decoyOnPath(t)
	rig := pathRig(t)
	expect(t, rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true}) == nil, "install\n%s", rig.out)
	out := flatten(rig.out.String())
	expectContains(t, out, "a helm is on your PATH")
	expectAbsent(t, out, "a kind is on your PATH")
	_, statErr := os.Stat(marker)
	expect(t, os.IsNotExist(statErr), "a program found on PATH was run")
}

// Nothing on PATH, nothing said.
func TestNoNoteWhenPATHHasNeitherHelmNorKind(t *testing.T) {
	noOverrides(t)
	t.Setenv("PATH", t.TempDir())
	rig := pathRig(t)
	err := rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true, DryRun: true})
	expect(t, err == nil, dryRunFailed, err, rig.out)
	expectAbsent(t, rig.out.String(), "is on your PATH")
}

// A person who named their own program through the variable has already chosen: no note for that tool.
func TestNoNoteForAToolTheEnvironmentVariableNames(t *testing.T) {
	ownTools(t)
	decoyOnPath(t)
	rig := pathRig(t)
	err := rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true, DryRun: true})
	expect(t, err == nil, dryRunFailed, err, rig.out)
	expectAbsent(t, rig.out.String(), "is on your PATH")
}

func TestOnPathSeesOnlyRegularFilesAndEmptyEntries(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, toolHelm), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", string(os.PathListSeparator)+dir)
	expect(t, !onPath(toolHelm), "a directory named helm is not a program")
	expect(t, !onPath(toolKind), "no kind there")
	if err := os.WriteFile(filepath.Join(dir, toolKind), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	expect(t, onPath(toolKind), "a file named kind is found")
}

const (
	helmOnPathNote = "a helm is on your PATH"
	kindOnPathNote = "a kind is on your PATH"
)

// uninstallPathRig is a rig with a recorded install, ready for an uninstall plan.
func uninstallPathRig(t *testing.T, contextName string, record ...string) *installRig {
	t.Helper()
	rig := newRig(t, rigServer, depsOpts{contexts: []string{contextName}})
	rig.OnPath = onPath
	writeRecord(t, rig, contextName, record...)
	return rig
}

// An uninstall that would run helm says so when a helm is on PATH, and runs nothing from PATH.
func TestUninstallPlanMentionsAHelmOnPATHAndNeverRunsIt(t *testing.T) {
	noOverrides(t)
	marker := decoyOnPath(t)
	rig := uninstallPathRig(t, "prod", existingInstall...)
	expect(t, rig.uninstall("", UninstallOptions{Yes: true, PlanOnly: true}) == nil, "plan\n%s", rig.out)
	out := flatten(rig.out.String())
	expectContains(t, out, "Using the pinned helm "+toolcache.Version(toolHelm)+"; "+helmOnPathNote+" (set KUBEMOOT_HELM to use it).")
	expectAbsent(t, out, kindOnPathNote)
	_, statErr := os.Stat(marker)
	expect(t, os.IsNotExist(statErr), "a program found on PATH was run")
}

// Deleting a kind cluster runs kind, so its plan mentions a kind on PATH.
func TestUninstallPlanMentionsAKindOnPATHWhenItDeletesTheCluster(t *testing.T) {
	noOverrides(t)
	decoyOnPath(t)
	rig := uninstallPathRig(t, "kind-kubemoot", "kind_name=kubemoot", "context=kind-kubemoot", "cluster_created=true",
		"fingerprint_uid="+testUID, "fingerprint_server="+testServer)
	expect(t, rig.uninstall("", UninstallOptions{Yes: true, PlanOnly: true}) == nil, "plan\n%s", rig.out)
	out := flatten(rig.out.String())
	expectContains(t, out, "Using the pinned kind "+toolcache.Version(toolKind)+"; "+kindOnPathNote+" (set KUBEMOOT_KIND to use it).")
	expectAbsent(t, out, helmOnPathNote)
}

// A plan that runs neither helm nor kind has nothing to say about them, and nothing on PATH means no note.
func TestUninstallPlanSaysNothingWhenNoToolIsOnPATHOrNeeded(t *testing.T) {
	noOverrides(t)
	t.Setenv("PATH", t.TempDir())
	rig := uninstallPathRig(t, "prod", existingInstall...)
	expect(t, rig.uninstall("", UninstallOptions{Yes: true, PlanOnly: true}) == nil, "plan\n%s", rig.out)
	expectAbsent(t, rig.out.String(), "is on your PATH")

	decoyOnPath(t)
	var withoutReleases []string
	for _, l := range existingInstall {
		if !strings.HasPrefix(l, "release=") {
			withoutReleases = append(withoutReleases, l)
		}
	}
	noRelease := uninstallPathRig(t, "prod", withoutReleases...)
	err := noRelease.uninstall("", UninstallOptions{Yes: true, PlanOnly: true})
	expect(t, err == nil, "plan: %v\n%s", err, noRelease.out)
	expectAbsent(t, noRelease.out.String(), "is on your PATH")
}

// A person who named their own helm through the variable gets no note for it in an uninstall either.
func TestUninstallPlanHasNoNoteForAToolTheEnvironmentVariableNames(t *testing.T) {
	ownTools(t)
	decoyOnPath(t)
	rig := uninstallPathRig(t, "prod", existingInstall...)
	expect(t, rig.uninstall("", UninstallOptions{Yes: true, PlanOnly: true}) == nil, "plan\n%s", rig.out)
	expectAbsent(t, rig.out.String(), "is on your PATH")
}
