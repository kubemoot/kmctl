package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kubemoot/kmctl/internal/toolcache"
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
