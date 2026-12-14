package cmd

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/kubemoot/kmctl/internal/client"
	"github.com/kubemoot/kmctl/internal/install"
	"github.com/spf13/cobra"
)

// runInstallCmd runs kmoot with the install's outside swapped for a deps that finds no tools, so only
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
	if err == nil || !strings.Contains(err.Error(), "Missing tools: kubectl, helm, docker, kind") {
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
		"install":   {"new-kind", "kind-name", "model-server", "mode", "model-endpoint", "rerun", "plain", "yes", "chart", "version", "chart-version", "ask", "dry-run", "set", "values", "manifests", "source", "insecure-registry", "allow-unsigned", "readiness-timeout", "download-timeout", "ask-timeout"},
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
	if ui := newUI(cmd, false, "kubectl kmoot install"); !ui.Plain || ui.Styled {
		t.Errorf("no terminal must be plain and unstyled: %+v", ui)
	}
	oldR, oldW := isTerminalReader, isTerminalWriter
	defer func() { isTerminalReader, isTerminalWriter = oldR, oldW }()
	isTerminalReader = func(io.Reader) bool { return true }
	isTerminalWriter = func(io.Writer) bool { return true }
	t.Setenv("NO_COLOR", "")
	if ui := newUI(cmd, false, "kubectl kmoot install"); ui.Plain || !ui.Styled {
		t.Errorf("a terminal is the TUI with colour: %+v", ui)
	}
	if ui := newUI(cmd, true, "kubectl kmoot install"); !ui.Plain {
		t.Error("--plain is plain on a terminal")
	}
	t.Setenv("NO_COLOR", "1")
	if ui := newUI(cmd, false, "kubectl kmoot install"); ui.Styled {
		t.Error("NO_COLOR must turn colour off")
	}
}

func TestAConsoleWithoutVirtualTerminalGetsPlainPromptsAndSaysSo(t *testing.T) {
	oldR, oldW, oldD := isTerminalReader, isTerminalWriter, terminalDraws
	defer func() { isTerminalReader, isTerminalWriter, terminalDraws = oldR, oldW, oldD }()
	isTerminalReader = func(io.Reader) bool { return true }
	isTerminalWriter = func(io.Writer) bool { return true }
	terminalDraws = func(io.Writer) bool { return false }
	t.Setenv("NO_COLOR", "")
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(&out)
	ui := newUI(cmd, false, "kubectl kmoot install")
	if !ui.Plain || ui.Styled || !strings.Contains(out.String(), "using plain prompts, as --plain does") {
		t.Errorf("plain %v styled %v note %q", ui.Plain, ui.Styled, out.String())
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

func TestManifestsDirIsTheFlagThenTheVariable(t *testing.T) {
	env := func(v string) func(string) string { return func(string) string { return v } }
	for name, c := range map[string]struct{ flag, env, want string }{
		"the variable alone":           {"", "/env", "/env"},
		"the flag alone":               {"/flag", "", "/flag"},
		"both, the flag wins":          {"/flag", "/env", "/flag"},
		"an empty variable is ignored": {"", "", ""},
	} {
		if got := manifestsDir(c.flag, env(c.env)); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestInstallManifestsHelpNamesTheVariable(t *testing.T) {
	out, err := runInstallCmd(t, "", "install", "--help")
	if err != nil || !strings.Contains(out, "KMOOT_MANIFESTS") {
		t.Fatalf("help lacks KMOOT_MANIFESTS (err %v)", err)
	}
}

func TestInstallVersionFlagsAndAliases(t *testing.T) {
	c, _, _ := NewRootCommand().Find([]string{"install"})
	fl := c.Flags()
	if f := fl.Lookup("chart-version"); f == nil || !f.Hidden {
		t.Error("--chart-version stays as a hidden alias of --version")
	}
	if f := fl.ShorthandLookup("y"); f == nil || f.Name != "yes" {
		t.Error("-y is the short form of --yes")
	}
	if f := fl.ShorthandLookup("f"); f == nil || f.Name != "values" {
		t.Error("-f is the short form of --values")
	}
}

func TestInstallTimeoutsAndOptInsDefaults(t *testing.T) {
	c, _, _ := NewRootCommand().Find([]string{"install"})
	fl := c.Flags()
	for name, want := range map[string]string{"readiness-timeout": "45m0s", "download-timeout": "30m0s", "ask-timeout": "15m0s"} {
		if got := fl.Lookup(name).DefValue; got != want {
			t.Errorf("--%s default %s, want %s", name, got, want)
		}
	}
	for _, name := range []string{"source", "insecure-registry", "allow-unsigned", "manifests", "dry-run"} {
		if d := fl.Lookup(name).DefValue; d != "" && d != "false" {
			t.Errorf("--%s must default off, is %q", name, d)
		}
	}
}

func TestInstallRepeatableFlagsAndTheAlias(t *testing.T) {
	c, _, _ := NewRootCommand().Find([]string{"install"})
	fl := c.Flags()
	if err := fl.Parse([]string{"--chart-version", "0.98.0", "--set", "a=1", "--set", "b=2", "-f", "x.yaml", "-f", "y.yaml"}); err != nil {
		t.Fatal(err)
	}
	if v, _ := fl.GetString("version"); v != "0.98.0" {
		t.Errorf("the alias did not set --version: %q", v)
	}
	if sets, _ := fl.GetStringArray("set"); len(sets) != 2 {
		t.Errorf("--set repeats: %v", sets)
	}
	if files, _ := fl.GetStringArray("values"); len(files) != 2 || files[1] != "y.yaml" {
		t.Errorf("-f repeats in order: %v", files)
	}
}

func TestInstallModelAndAcceleratorFlags(t *testing.T) {
	root := NewRootCommand()
	c, _, err := root.Find([]string{"install"})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"model", "accelerator-memory"} {
		if c.Flags().Lookup(f) == nil {
			t.Errorf("install has no --%s", f)
		}
	}
	if err := c.ParseFlags([]string{"--accelerator-memory", "0"}); err != nil || !c.Flags().Changed("accelerator-memory") {
		t.Errorf("--accelerator-memory 0 must count as given: %v", err)
	}
	u, _, _ := root.Find([]string{"uninstall"})
	if !strings.Contains(u.Long, "model file") {
		t.Errorf("the uninstall help must say the model file stays:\n%s", u.Long)
	}
}

func TestInstallHelpDescribesTheModelChoice(t *testing.T) {
	root := NewRootCommand()
	c, _, _ := root.Find([]string{"install"})
	if strings.Contains(c.Long, "shell quickstart") || strings.Contains(c.Long, "kubemoot/quickstart, the record") {
		t.Errorf("the help still names the shell quickstart record:\n%s", c.Long)
	}
	for _, want := range []string{"model.yaml", "accelerator", "kubectl apply -f"} {
		if !strings.Contains(c.Long, want) {
			t.Errorf("the help lacks %q", want)
		}
	}
}

// Ctrl-C at a question exits 130 and says nothing was changed; declining the confirmation exits 0.
func TestInstallInterruptExitsOneThirty(t *testing.T) {
	for name, tc := range map[string]struct {
		err      error
		wantCode int
	}{
		"ctrl-c":  {install.ErrInterrupted, 130},
		"decline": {install.ErrCancelled, 0},
	} {
		root := &cobra.Command{Use: "x", SilenceUsage: true, SilenceErrors: true,
			RunE: func(*cobra.Command, []string) error { return installError(tc.err) }}
		var stderr bytes.Buffer
		root.SetErr(&stderr)
		root.SetArgs(nil)
		code := report(root, client.NewFactory(), &stderr, false, func(string) string { return "" })
		if code != tc.wantCode || stderr.String() != "Cancelled. Nothing was changed.\n" {
			t.Errorf("%s: exit %d, stderr %q", name, code, stderr.String())
		}
	}
	if code := exitCode(installError(errors.New("boom"))); code != 1 {
		t.Errorf("another error exits 1, got %d", code)
	}
}

func TestRealCommandDropsDryRun(t *testing.T) {
	got := realCommand([]string{"/usr/bin/kubectl-kmoot", "install", "--dry-run", "--yes", "--model", "a b"})
	if got != `kubectl kmoot install --yes --model "a b"` {
		t.Errorf("got %q", got)
	}
	if realCommand([]string{"kubectl-kmoot"}) != "" {
		t.Error("no arguments, no command")
	}
}

func TestInstallHelpClosesWithTheNextStepsLink(t *testing.T) {
	c, _, err := NewRootCommand().Find([]string{"install"})
	if err != nil || !strings.Contains(c.Long, "What to do after the install: "+install.NextStepsDocs+".") {
		t.Errorf("help does not end with the link: %v", err)
	}
}

func TestAStopBySignalExitsWith130(t *testing.T) {
	err := installError(&install.StepError{N: 4, Total: 8, Label: "Installing Kubemoot", Err: errors.Join(install.ErrStopped, errors.New("signal: killed"))})
	var x exitError
	if !errors.As(err, &x) || x.code != exitInterrupted {
		t.Fatalf("err = %v, want exit 130", err)
	}
	if !errors.Is(err, errQuiet) {
		t.Fatalf("a stop by a signal prints no Error line: %v", err)
	}
}

// The KMCTL_ names are gone: only the KMOOT_ names are read.
func TestOldKmctlVariablesHaveNoEffect(t *testing.T) {
	old := func(k string) string {
		if strings.HasPrefix(k, "KMCTL_") {
			return "1"
		}
		return ""
	}
	if got := manifestsDir("", old); got != "" {
		t.Errorf("KMCTL_MANIFESTS was read: %q", got)
	}
	if useASCII("linux", false, old) {
		t.Error("KMCTL_ASCII was read")
	}
	only := func(k string) string {
		if k == "KMOOT_ASCII" || k == "KMOOT_MANIFESTS" {
			return "1"
		}
		return ""
	}
	if !useASCII("linux", false, only) || manifestsDir("", only) != "1" {
		t.Error("the KMOOT_ names are not read")
	}
}

func TestInstallModeFlag(t *testing.T) {
	c, _, err := NewRootCommand().Find([]string{"install"})
	if err != nil {
		t.Fatal(err)
	}
	fl := c.Flags().Lookup("mode")
	if fl == nil || fl.DefValue != install.ModeDemo {
		t.Fatalf("--mode default = %+v, want demo", fl)
	}
	for mode, want := range map[string]string{"staging": "demo or production", "demo": "Missing tools", "production": "Missing tools"} {
		_, err = runInstallCmd(t, "\n", "install", "--new-kind", "--yes", "--mode", mode)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("--mode %s: err = %v, want %q", mode, err, want)
		}
	}
}
