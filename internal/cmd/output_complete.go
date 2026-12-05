package cmd

import (
	"strings"

	"github.com/kubemoot/kmctl/internal/output"
	"github.com/spf13/cobra"
)

// completeOutputValues makes the shell complete the values of every -o that names an output
// format: the structured formats, name where the command has names, and wide where it prints a
// table. The streaming commands register their own modes first, and a flag that names a path
// (the hidden, deprecated -o) is skipped; cobra refuses a second registration, which is ignored.
func completeOutputValues(c *cobra.Command) {
	if fl := c.Flags().Lookup("output"); fl != nil && !fl.Hidden && strings.HasPrefix(fl.Usage, "Output format") {
		values := outputValues(fl.Usage)
		_ = c.RegisterFlagCompletionFunc("output", func(*cobra.Command, []string, string) ([]cobra.Completion, cobra.ShellCompDirective) {
			return values, cobra.ShellCompDirectiveNoFileComp
		})
	}
	for _, sub := range c.Commands() {
		completeOutputValues(sub)
	}
}

// outputValues are the -o values a flag's help offers: those it names, in the order help gives them.
func outputValues(usage string) []string {
	var values []string
	for _, f := range output.Formats {
		if strings.Contains(usage, string(f)) {
			values = append(values, string(f))
		}
	}
	if strings.Contains(usage, outputWide) {
		values = append(values, outputWide)
	}
	return values
}
