package cmd

import (
	"github.com/kubemoot/kmctl/internal/client"
	"github.com/spf13/cobra"
)

// stateAnnotation marks a command that changes Kubemoot state in a cluster.
const stateAnnotation = "kmctl.kubemoot.org/changes-state"

// changesState declares that a command writes Kubemoot state. The root command
// runs requireContext before any such command, so a new command opts in by
// putting this in its Annotations.
func changesState() map[string]string { return map[string]string{stateAnnotation: "true"} }

// changesClusterState reports whether cmd declared it changes Kubemoot state.
func changesClusterState(cmd *cobra.Command) bool { return cmd.Annotations[stateAnnotation] == "true" }

// requireContext is the root's PersistentPreRunE: a state-changing command fails
// here, before it does anything, unless the kubeconfig gives a usable context.
func requireContext(f *client.Factory) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, _ []string) error {
		if f.WarningOut == nil {
			// The API server's warnings go where the command's errors go, as "warning: ..." lines.
			f.WarningOut = cmd.ErrOrStderr()
		}
		if !changesClusterState(cmd) {
			return nil
		}
		return f.RequireContext(cmd.Context())
	}
}
