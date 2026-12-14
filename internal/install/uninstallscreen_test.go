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

// uninstallWidth is the terminal width the uninstall screens are drawn at.
const uninstallWidth = 100

// uninstallScreen is the whole output of an uninstall, with the paths made stable. kind is a kind cluster the
// install created; failKind makes its deletion fail.
func uninstallScreen(t *testing.T, kind, failKind bool, context string) string {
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
	rig.width = uninstallWidth
	writeUninstallRecord(t, rig, kind, context != "", file)
	opts := UninstallOptions{Yes: true, Context: context}
	if kind && context == "" {
		opts.Context = "kind-kubemoot"
	}
	un := &Uninstaller{D: rig.Deps, UI: plainUI(rig.testDeps, "y\n"), O: opts}
	un.UI.width = uninstallWidth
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
		checkGolden(t, "uninstall-"+tc.name+".golden", uninstallScreen(t, tc.kind, tc.failure, tc.context))
	}
}

func TestUninstallSpeaksInPlainWordsAndTheSameLayout(t *testing.T) {
	out := uninstallScreen(t, true, false, "")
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
	failed := uninstallScreen(t, true, true, "")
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
	rig.Command = func() string { return "kubectl kmoot" }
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

// No section of any screen is printed empty: after a rule comes at least one line of content before the next
// rule or the end.
func TestNoScreenPrintsAnEmptySection(t *testing.T) {
	screens := map[string]string{
		"uninstall kind":     uninstallScreen(t, true, false, ""),
		"uninstall existing": uninstallScreen(t, false, false, ""),
		"uninstall failed":   uninstallScreen(t, true, true, ""),
		"uninstall nothing":  uninstallScreen(t, false, false, "nope"),
	}
	for name, opts := range map[string]Options{"install": screenOptions(nil), "dry run": screenOptions(func(o *Options) { o.DryRun = true })} {
		rig := screenRig(t, 100, readyObjects("ollama-host"))
		expect(t, rig.install("", opts) == nil, "%s failed", name)
		screens[name] = rig.out.String()
	}
	rig := newRig(t, "ollama-local", depsOpts{})
	expect(t, rig.install("1\ny\n", Options{ModelServer: "cpu"}) == nil, "asked install failed")
	screens["install asked"] = rig.out.String()
	for name, out := range screens {
		lines := strings.Split(out, "\n")
		for i, l := range lines {
			if !strings.HasPrefix(l, "\u2500\u2500 ") {
				continue
			}
			next := ""
			for _, n := range lines[i+1:] {
				if strings.TrimSpace(n) != "" {
					next = n
					break
				}
			}
			expect(t, next != "" && !strings.HasPrefix(next, "\u2500\u2500 "), "%s: the section %q is empty", name, l)
		}
	}
}
