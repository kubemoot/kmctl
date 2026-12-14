package cmd

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestIsCompletionName(t *testing.T) {
	cases := map[string]bool{
		"kubectl_complete-kmoot":                    true,
		"/home/u/.kmoot/bin/kubectl_complete-kmoot": true,
		"./kubectl_complete-kmoot":                  true,
		"kubectl_complete-kmoot.exe":                true,
		`C:\bin\kubectl_complete-kmoot.exe`:         true,
		"kubectl-kmoot":                             false,
		"/usr/local/bin/kubectl-kmoot":              false,
		"kubectl_complete-kmoot.sh":                 false,
		"kubectl_complete-other":                    false,
		"xkubectl_complete-kmoot":                   false,
		"":                                          false,
	}
	for argv0, want := range cases {
		if got := isCompletionName(argv0); got != want {
			t.Errorf("isCompletionName(%q) = %v, want %v", argv0, got, want)
		}
	}
}

// Started under the completion name, the root answers as cobra's __complete: the subcommands,
// then the directive line.
func TestCompletionRequestListsSubcommands(t *testing.T) {
	root := NewRootCommand()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{cobra.ShellCompRequestCmd, ""})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	var names []string
	for _, l := range lines {
		names = append(names, strings.SplitN(l, "\t", 2)[0])
	}
	for _, want := range []string{"install", "conversation", "crew"} {
		if !slices.Contains(names, want) {
			t.Errorf("completing \"\" lists %v, missing %q", names, want)
		}
	}
	if !slices.Contains(lines, ":4") {
		t.Errorf("output lacks cobra's :4 directive line:\n%s", out.String())
	}
}

func TestCompletionArgs(t *testing.T) {
	cases := []struct {
		name string
		argv []string
		want []string
	}{
		{"completion name", []string{"/x/kubectl_complete-kmoot", "crew", "l"}, []string{cobra.ShellCompRequestCmd, "crew", "l"}},
		{"completion name, no words", []string{"kubectl_complete-kmoot"}, []string{cobra.ShellCompRequestCmd}},
		{"plugin name", []string{"/x/kubectl-kmoot", "crew", "list"}, nil},
		{"renamed binary", []string{"kubectl-kmoot-complete", "crew"}, nil},
		{"empty argv", nil, nil},
	}
	for _, c := range cases {
		if got := completionArgs(c.argv); !slices.Equal(got, c.want) {
			t.Errorf("%s: completionArgs(%q) = %q, want %q", c.name, c.argv, got, c.want)
		}
	}
}
