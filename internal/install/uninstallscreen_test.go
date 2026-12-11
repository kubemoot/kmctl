package install

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// uninstallScreen is the whole output of an uninstall, with the paths made stable. kind is a kind cluster the
// install created; failKind makes its deletion fail.
func uninstallScreen(t *testing.T, width int, kind, failKind bool, context string) string {
	t.Helper()
	contexts := []string{"prod"}
	if kind {
		contexts = []string{"kind-kubemoot"}
	}
	rig := newRig(t, "ollama-local", depsOpts{contexts: contexts, helmInstalled: true, respond: func(c call) (string, error) {
		if failKind && c.Name == "kind" && len(c.Args) > 0 && c.Args[0] == "delete" {
			return "", fmt.Errorf("docker: cannot connect to the daemon")
		}
		return "", nil
	}})
	file := stableDirs(t, rig)
	rig.width = width
	writeUninstallRecord(t, rig, kind, context != "", file)
	opts := UninstallOptions{Yes: true, Context: context}
	if kind && context == "" {
		opts.Context = "kind-kubemoot"
	}
	un := &Uninstaller{D: rig.Deps, UI: plainUI(rig.testDeps, "y\n"), O: opts}
	un.UI.width = width
	un.UI.Now = rig.Now
	_ = un.Run(context2())
	return rig.fixed(rig.out.String())
}

func context2() context.Context { return context.Background() }

func TestUninstallScreensGolden(t *testing.T) {
	for _, tc := range []struct {
		name          string
		kind, failure bool
		context       string
	}{
		{"kind", true, false, ""},
		{"existing", false, false, ""},
		{"nothing", false, false, "nope"},
		{"failed", true, true, ""},
	} {
		checkGolden(t, "uninstall-"+tc.name+".golden", uninstallScreen(t, 100, tc.kind, tc.failure, tc.context))
	}
}

func TestUninstallSpeaksInPlainWordsAndTheSameLayout(t *testing.T) {
	out := uninstallScreen(t, 100, true, false, "")
	expectAbsent(t, out, "delete-", "forget-record", "keep-file", "-> ", "uninstall: done", "WARNING")
	for _, title := range []string{"Kubemoot Uninstaller", "What the uninstall will do", "Removing", "Next steps"} {
		expectContains(t, out, "\n── "+title+" ")
	}
	expectContains(t, out, "\n  ┌  Kubemoot from kind-kubemoot\n", "\n  └  Removed in ")
	expectContains(t, flatten(out), "Delete the model file when you no longer need it")
	expect(t, removeFileCommand("windows", `C:\Users\me\model.yaml`) == "Remove-Item 'C:\\Users\\me\\model.yaml'" && removeFileCommand("linux", "/a b/m.yaml") == "rm '/a b/m.yaml'", "commands for the shell of the OS")
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "  ◇  ") {
			expect(t, utf8.RuneCountInString(l) == 98, "times end in one column: %q", l)
		}
	}
	failed := uninstallScreen(t, 100, true, true, "")
	expectContains(t, failed, "  ▲  Deleting the kind cluster kubemoot", "\n  └  Uninstall stopped at step 1 of ")
	expectAbsent(t, failed, "Removed in", "Next steps")
}

// stableDirs gives the rig fixed relative directories, so a path in the output is the same on every machine.
func stableDirs(t *testing.T, rig *installRig) string {
	t.Helper()
	base := filepath.Join("testdata", "golden-uninstall")
	rig.ConfigDir, rig.StateDir = filepath.Join(base, "config"), filepath.Join(base, "state")
	for _, d := range []string{rig.ConfigDir, rig.StateDir} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	rig.Command = func() string { return "kmctl" }
	return rig.ModelFilePath()
}

// writeUninstallRecord records an install of a kind cluster or of an existing context, unless none is wanted.
func writeUninstallRecord(t *testing.T, rig *installRig, kind, none bool, file string) {
	t.Helper()
	switch {
	case none:
	case kind:
		writeRecord(t, rig, "kind-kubemoot", "kind_name=kubemoot", "context=kind-kubemoot", "cluster_created=true",
			"fingerprint_uid="+testUID, "fingerprint_server="+testServer, "model_file="+file, "model_copy=qwen3:8b-kubemoot", "model_copy_host=http://localhost:11434")
	default:
		writeRecord(t, rig, "prod", append(append([]string{}, existingInstall...), "model_file="+file)...)
	}
}
