package cmd

import (
	"github.com/kubemoot/kmctl/internal/client"
	"github.com/kubemoot/kmctl/internal/resource"
	"github.com/spf13/cobra"
)

// newAgentCommand groups the agent subcommands.
func newAgentCommand(f *client.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:     cmdAgent,
		Short:   "List and inspect agents, and add one to a crew's files",
		Aliases: []string{aliasAgents},
		Args:    cobra.NoArgs,
	}
	addResourceCommands(cmd, f, resource.Agent)
	cmd.AddCommand(newAgentAddCommand(f))
	return cmd
}
