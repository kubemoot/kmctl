package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/kubemoot/kmctl/internal/client"
)

// runWithStdin executes a command with stdin that is not a terminal (an empty pipe) and returns the
// stdout, stderr and error.
func runWithStdin(t *testing.T, cmd *cobra.Command, args ...string) (string, string, error) {
	t.Helper()
	var out, errBuf bytes.Buffer
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), errBuf.String(), err
}

func TestCanPrompt(t *testing.T) {
	cmd := &cobra.Command{}
	cmd.SetIn(strings.NewReader(""))
	if canPrompt(cmd, false) {
		t.Error("stdin that is not a terminal must never be prompted")
	}
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = devnull.Close() }()
	cmd.SetIn(devnull)
	if canPrompt(cmd, false) {
		t.Error("a file that is not a terminal must never be prompted")
	}
	t.Setenv("CI", "true")
	if canPrompt(cmd, false) {
		t.Error("CI set must never be prompted")
	}
}

// Every command that can ask a question, run with stdin not a terminal: it never prompts, a missing
// optional value takes its default, and a missing required value is a usage error naming the flag.
func TestPrompts_NeverWithoutATerminal(t *testing.T) {
	f := client.NewFactory
	dir := t.TempDir()
	t.Run("crew init takes the defaults", func(t *testing.T) {
		out, errOut, err := runWithStdin(t, newCrewInitCommand(f()), "demo", "--dir", dir)
		if err != nil {
			t.Fatalf("%v\n%s%s", err, out, errOut)
		}
		if _, err := os.Stat(filepath.Join(dir, "demo", "crew.yaml")); err != nil {
			t.Error(err)
		}
	})
	t.Run("crew init of the starter takes the default size", func(t *testing.T) {
		_, _, err := runWithStdin(t, newCrewInitCommand(f()), "starter", "--archetype", "kubernetes-reader", "--dir", dir)
		if err != nil {
			t.Fatal(err)
		}
	})
	t.Run("agent add without a category adds none", func(t *testing.T) {
		crew := newCrewFiles(t)
		_, _, err := runWithStdin(t, newAgentAddCommand(f()), "pods", "--crew", crew, "--role", "analyst", "--purpose", "p")
		if err != nil {
			t.Fatal(err)
		}
		body, _ := os.ReadFile(filepath.Join(crew, "agent-pods.yaml"))
		if strings.Contains(string(body), "kubemoot.ai/category") {
			t.Errorf("a category was added:\n%s", body)
		}
	})
	for name, args := range map[string][]string{
		"purpose": {"pods", "--role", "analyst"},
		"role":    {"pods", "--purpose", "p"},
	} {
		t.Run("agent add without the "+name+" is a usage error naming the flag", func(t *testing.T) {
			_, _, err := runWithStdin(t, newAgentAddCommand(f()), append(args, "--crew", newCrewFiles(t))...)
			if err == nil || exitCode(err) != 2 || !strings.Contains(err.Error(), "--"+name) {
				t.Errorf("%v (exit %d)", err, exitCode(err))
			}
		})
	}
}
