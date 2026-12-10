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
func changesState() map[string]string { return map[string]string{stateAnnotation: annotationTrue} }

// changesClusterState reports whether cmd declared it changes Kubemoot state.
func changesClusterState(cmd *cobra.Command) bool {
	return cmd.Annotations[stateAnnotation] == annotationTrue
}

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

// preflight has cmd check its flags and arguments before anything connects to the cluster. Cobra
// runs a command's Args after it parses the flags and before the root's PersistentPreRunE, which
// is where a state-changing command first asks the API server whether the context works, so a
// mistake in the command line is reported as that, whether or not a cluster answers.
func preflight(cmd *cobra.Command, check func(*cobra.Command, []string) error) {
	args := cmd.Args
	if args == nil {
		args = cobra.ArbitraryArgs
	}
	cmd.Args = func(c *cobra.Command, a []string) error {
		if err := args(c, a); err != nil {
			return err
		}
		return check(c, a)
	}
}
