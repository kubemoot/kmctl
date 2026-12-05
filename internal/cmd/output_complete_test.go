package cmd

import (
	"bytes"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestOutputValues(t *testing.T) {
	for usage, want := range map[string][]string{
		tableFlagHelp:               {"yaml", "json", "kyaml", "name", "wide"},
		"Output format: yaml, json": {"yaml", "json"},
		"Output format: yaml, json, or kyaml (default: x)": {"yaml", "json", "kyaml"},
	} {
		if got := outputValues(usage); !slices.Equal(got, want) {
			t.Errorf("outputValues(%q) = %v, want %v", usage, got, want)
		}
	}
}

// Every command that takes -o as a format completes its values; the streaming commands keep theirs.
func TestEveryOutputFlagCompletes(t *testing.T) {
	root := NewRootCommand()
	for _, args := range [][]string{{"crew", "list"}, {"status"}, {"info"}, {"moot", "list"}, {"conversation", "list", "demo"}} {
		out, err := runComplete(root, append(args, "-o", ""))
		if err != nil {
			t.Fatal(err)
		}
		if len(out) < 3 || !slices.Contains(out, "json") {
			t.Errorf("%v -o <TAB> = %v", args, out)
		}
	}
	out, _ := runComplete(root, []string{"crew", "list", "-o", ""})
	if !slices.Contains(out, "wide") || !slices.Contains(out, "name") {
		t.Errorf("a table completes wide and name: %v", out)
	}
	out, _ = runComplete(root, []string{"status", "-o", ""})
	if slices.Contains(out, "wide") || slices.Contains(out, "name") {
		t.Errorf("status has neither names nor a wide table: %v", out)
	}
}

// runComplete asks cobra to complete the last (empty) word of args, as the shell does.
func runComplete(root *cobra.Command, args []string) ([]string, error) {
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(io.Discard)
	root.SetArgs(append([]string{cobra.ShellCompRequestCmd}, args...))
	if err := root.Execute(); err != nil {
		return nil, err
	}
	var values []string
	for _, line := range strings.Split(out.String(), "\n") {
		if line != "" && !strings.HasPrefix(line, ":") && !strings.HasPrefix(line, "Completion ended") {
			values = append(values, strings.Split(line, "\t")[0])
		}
	}
	return values, nil
}
