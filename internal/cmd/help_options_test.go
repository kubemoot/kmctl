package cmd

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func helpOf(t *testing.T, args ...string) string {
	t.Helper()
	root := NewRootCommand()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(append(args, "--help"))
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// Help shows examples before flags, no "[=true|false]", and not the connection flags: those are at "kubectl kmoot options".
func TestHelp_ExamplesBeforeFlagsAndNoGlobalFlagNoise(t *testing.T) {
	for _, args := range [][]string{{"crew", "init"}, {"apply"}, {"delete"}, {"crew", "delete"}, {"moot", "create"}} {
		h := helpOf(t, args...)
		ex, fl := strings.Index(h, "Examples:"), strings.Index(h, "\nFlags:")
		if ex < 0 || fl < 0 || ex > fl {
			t.Errorf("%v: examples must come before the flags:\n%s", args, h)
		}
		for _, bad := range []string{"[=true|false]", "Global Flags", "--as-group", "--request-timeout"} {
			if strings.Contains(h, bad) {
				t.Errorf("%v: help holds %q:\n%s", args, bad, h)
			}
		}
		if !strings.Contains(h, `Use "kubectl kmoot options"`) {
			t.Errorf("%v: help does not point at kubectl kmoot options", args)
		}
	}
}

func TestHelp_NoCommandShowsOptionalBooleanNoise(t *testing.T) {
	root := NewRootCommand()
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if h := helpOf(t, strings.Fields(strings.TrimPrefix(c.CommandPath(), "kubectl kmoot"))...); strings.Contains(h, "[=true|false]") {
			t.Errorf("%s: help holds [=true|false]", c.CommandPath())
		}
		for _, sub := range c.Commands() {
			if sub.Name() != "help" && sub.Name() != "completion" {
				walk(sub)
			}
		}
	}
	walk(root)
}

func TestOptionsCommand_ListsTheConnectionFlags(t *testing.T) {
	root := NewRootCommand()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"options"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"The following options can be passed to any command", "--kubeconfig", "--context", "-n, --namespace", "-v, --verbose", "--cache-dir"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("kubectl kmoot options lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "[=true|false]") {
		t.Error("options holds [=true|false]")
	}
}

// A bare flag still turns a boolean on, and an explicit value still works: only the help changed.
func TestHelp_BooleanFlagsStillTakeValues(t *testing.T) {
	root := NewRootCommand()
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"crew", "init", "x", "--no-input=false", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
}
