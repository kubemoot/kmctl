package cmd

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/kubemoot/kmctl/internal/client"
	"github.com/kubemoot/kmctl/internal/scaffold"
)

// lineReader hands out one line per Read, so each accessible prompt (which wraps
// the reader in its own scanner) consumes only its own answer.
type lineReader struct{ lines []string }

func (r *lineReader) Read(b []byte) (int, error) {
	if len(r.lines) == 0 {
		return 0, io.EOF
	}
	n := copy(b, r.lines[0]+"\n")
	r.lines = r.lines[1:]
	return n, nil
}

// typed is a prompter that answers from the given lines in accessible mode.
func typed(lines ...string) huhPrompter {
	return huhPrompter{in: &lineReader{lines: lines}, out: io.Discard, accessible: true}
}

func TestHuhPrompterText(t *testing.T) {
	got, err := typed("Team Health Guide").Text("Display name:", "demo")
	if err != nil || got != "Team Health Guide" {
		t.Fatalf("typed answer: got %q, %v", got, err)
	}
	got, err = typed("").Text("Display name:", "demo")
	if err != nil || got != "demo" {
		t.Fatalf("empty answer keeps the default: got %q, %v", got, err)
	}
	got, err = typed().Text("Display name:", "demo")
	if err != nil || got != "demo" {
		t.Fatalf("end of input keeps the default: got %q, %v", got, err)
	}
}

func TestHuhPrompterInt(t *testing.T) {
	cases := []struct {
		answer  string
		want    int
		wantErr bool
	}{
		{"4", 4, false},
		{" 3 ", 3, false},
		{"", 1, false},
		{"three", 0, true},
		{"2.5", 0, true},
	}
	for _, c := range cases {
		got, err := typed(c.answer).Int("How many?", 1)
		if (err != nil) != c.wantErr || got != c.want {
			t.Errorf("answer %q: got %d, err %v; want %d, err %v", c.answer, got, err, c.want, c.wantErr)
		}
	}
	if _, err := typed("x").Int("How many?", 1); err == nil || !strings.Contains(err.Error(), `expected a number, got "x"`) {
		t.Errorf("want the expected-a-number error, got %v", err)
	}
}

func TestGatherWithHuhPrompter(t *testing.T) {
	opts := scaffold.Options{Name: "demo", Members: 1}
	p := typed("Demo Crew", "3")
	if err := gather(&opts, changedSet(), false, p); err != nil {
		t.Fatal(err)
	}
	if opts.DisplayName != "Demo Crew" || opts.Members != 3 {
		t.Fatalf("unexpected options: %+v", opts)
	}
}

// brokenTerminal is an input that fails every read, like a terminal that went away.
type brokenTerminal struct{}

func (brokenTerminal) Read([]byte) (int, error) { return 0, errors.New("terminal gone") }

// On a terminal that fails, every prompt returns the form's error, never a default
// answer that would scaffold a crew nobody chose.
func TestHuhPrompterFailingTerminal(t *testing.T) {
	p := huhPrompter{in: brokenTerminal{}, out: io.Discard}
	if got, err := p.Text("Display name:", "demo"); err == nil {
		t.Errorf("Text: want an error, got %q", got)
	}
	if got, err := p.Int("How many?", 1); err == nil || got != 0 {
		t.Errorf("Int: want 0 and an error, got %d, %v", got, err)
	}
}

// noTerminal is a script's stdin: a file that is not a terminal.
func noTerminal(t *testing.T) *os.File {
	t.Helper()
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

// runWithStdin executes a command with stdin that is not a terminal and returns stdout, stderr and the error.
func runWithStdin(t *testing.T, cmd *cobra.Command, args ...string) (string, string, error) {
	t.Helper()
	var out, errBuf bytes.Buffer
	cmd.SetIn(noTerminal(t))
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), errBuf.String(), err
}

func TestCanPrompt(t *testing.T) {
	saved := isTerminalReader
	isTerminalReader = realIsTerminalReader
	t.Cleanup(func() { isTerminalReader = saved })
	cmd := &cobra.Command{}
	cmd.SetIn(strings.NewReader(""))
	if canPrompt(cmd, false) {
		t.Error("stdin that is not a terminal must never be prompted")
	}
	cmd.SetIn(noTerminal(t))
	if canPrompt(cmd, false) {
		t.Error("a file that is not a terminal must never be prompted")
	}
	isTerminalReader = func(io.Reader) bool { return true }
	if !canPrompt(cmd, false) || canPrompt(cmd, true) {
		t.Error("a terminal is prompted unless --no-input")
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

// A destructive command with no terminal does not ask: without --yes it is a usage error naming
// --yes, whatever stdin holds (a piped "y" is not a person's answer), and nothing is deleted.
func TestConfirmChange_NeverAsksWithoutATerminal(t *testing.T) {
	yes := filepath.Join(t.TempDir(), "yes")
	if err := os.WriteFile(yes, []byte("y\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	piped, err := os.Open(yes)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = piped.Close() })
	for name, args := range map[string][]string{
		"delete":              {"delete", "crew", "demo"},
		"crew delete":         {"crew", "delete", "demo"},
		"conversation delete": {"conversation", "delete", "demo", convID},
	} {
		for stdin, in := range map[string]*os.File{"empty stdin": noTerminal(t), "a piped yes": piped} {
			t.Run(name+" with "+stdin, func(t *testing.T) {
				s := newFakeAPIServer(t)
				seedCrew(s, contextNS)
				seen := serveControl(s, controlBase, 200, erasureBody)
				_, errOut, err := s.kmctlStdin(t, in, args...)
				if err == nil || exitCode(err) != 2 || !strings.Contains(err.Error(), "--yes") {
					t.Fatalf("err = %v (exit %d)", err, exitCode(err))
				}
				if strings.Contains(errOut, "[y/N]") || seen.calls != 0 {
					t.Errorf("it asked, or deleted: %q, %d calls", errOut, seen.calls)
				}
			})
		}
	}
}
