package cmd

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/kubemoot/kmctl/internal/client"
	"github.com/kubemoot/kmctl/internal/install"
	"github.com/spf13/cobra"
)

// runInstallCmd runs kmctl with the install's outside swapped for a deps that finds no tools, so only
// the command line is under test. Throwaway KUBECONFIG; never the user's.
func runInstallCmd(t *testing.T, stdin string, args ...string) (string, error) {
	t.Helper()
	t.Setenv("KUBECONFIG", t.TempDir()+"/config")
	old := newInstallDeps
	t.Cleanup(func() { newInstallDeps = old })
	newInstallDeps = func(*client.Factory) *install.Deps {
		return &install.Deps{Have: func(string) bool { return false }, StateDir: t.TempDir()}
	}
	root := NewRootCommand()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetIn(strings.NewReader(stdin))
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

func TestInstallCommandStopsKindlyWithoutTools(t *testing.T) {
	out, err := runInstallCmd(t, "", "install", "--new-kind", "--yes")
	if err == nil || !strings.Contains(err.Error(), "Missing tool: kubectl") {
		t.Fatalf("err = %v", err)
	}
	if strings.ContainsRune(out, 0x1b) {
		t.Errorf("escape codes in piped output: %q", out)
	}
}

func TestUninstallCommandWithNoRecord(t *testing.T) {
	_, err := runInstallCmd(t, "", "uninstall", "--plan")
	if err == nil || !strings.Contains(err.Error(), "Missing tool") {
		t.Fatalf("err = %v", err)
	}
}

func TestInstallFlagsAndHelp(t *testing.T) {
	root := NewRootCommand()
	for name, flags := range map[string][]string{
		"install":   {"new-kind", "kind-name", "model-server", "model-endpoint", "rerun", "plain", "yes", "chart", "chart-version", "no-ask"},
		"uninstall": {"plan", "keep-cluster", "include-others", "plain", "yes", "timeout"},
	} {
		c, _, err := root.Find([]string{name})
		if err != nil || c.Name() != name {
			t.Fatalf("no %s command: %v", name, err)
		}
		if c.Short == "" || c.Long == "" || c.Example == "" {
			t.Errorf("%s needs a short and long description and an example", name)
		}
		for _, f := range flags {
			if c.Flags().Lookup(f) == nil {
				t.Errorf("%s has no --%s", name, f)
			}
		}
	}
	if root.PersistentFlags().Lookup("context") == nil {
		t.Error("--context is the root's flag and install uses it")
	}
}

func TestNewUIPicksTheModeFromTheTerminal(t *testing.T) {
	cmd := &cobra.Command{}
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(&bytes.Buffer{})
	if ui := newUI(cmd, false, "kmctl install"); !ui.Plain || ui.Styled {
		t.Errorf("no terminal must be plain and unstyled: %+v", ui)
	}
	oldR, oldW := isTerminalReader, isTerminalWriter
	defer func() { isTerminalReader, isTerminalWriter = oldR, oldW }()
	isTerminalReader = func(io.Reader) bool { return true }
	isTerminalWriter = func(io.Writer) bool { return true }
	t.Setenv("NO_COLOR", "")
	if ui := newUI(cmd, false, "kmctl install"); ui.Plain || !ui.Styled {
		t.Errorf("a terminal is the TUI with colour: %+v", ui)
	}
	if ui := newUI(cmd, true, "kmctl install"); !ui.Plain {
		t.Error("--plain is plain on a terminal")
	}
	t.Setenv("NO_COLOR", "1")
	if ui := newUI(cmd, false, "kmctl install"); ui.Styled {
		t.Error("NO_COLOR must turn colour off")
	}
}

func TestDefaultUninstallTimeoutReadsTheShellsVariable(t *testing.T) {
	env := func(v string) func(string) string { return func(string) string { return v } }
	for in, want := range map[string]time.Duration{"": 600 * time.Second, "90": 90 * time.Second, "x": 600 * time.Second, "-5": 600 * time.Second} {
		if got := defaultUninstallTimeout(env(in)); got != want {
			t.Errorf("UNINSTALL_TIMEOUT=%q: %v, want %v", in, got, want)
		}
	}
}
