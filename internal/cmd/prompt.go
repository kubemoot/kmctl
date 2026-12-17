package cmd

import (
	"github.com/kubemoot/kmoot/internal/client"
	"github.com/kubemoot/kmoot/internal/resource"
	"github.com/spf13/cobra"
)

// newPromptCommand groups the PromptModule subcommands. Authoring stays in
// CrewForge / kubectl kmoot apply; these are read-focused (use -o yaml to read the ADL).
func newPromptCommand(f *client.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "prompt",
		Short:   "List and inspect prompt modules, and show an agent's effective prompt",
		Aliases: []string{"prompts", "promptmodule", "promptmodules"},
		Args:    cobra.NoArgs,
	}
	addResourceCommands(cmd, f, resource.PromptModule)
	cmd.AddCommand(newPromptShowCommand(f))
	return cmd
}
