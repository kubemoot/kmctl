// Package cmd builds the kmoot command tree.
package cmd

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"github.com/kubemoot/kmoot/internal/client"
	"github.com/kubemoot/kmoot/internal/clierr"
	"github.com/spf13/cobra"
)

// NewRootCommand builds the root kmoot command. Subcommands are attached here as
// the tool grows; keeping construction in one function makes the tree testable.
func NewRootCommand() *cobra.Command {
	return newRootCommand(client.NewFactory())
}

// newRootCommand builds the root command on f, the factory Execute also uses to
// explain an error with the context and namespace in effect.
func newRootCommand(f *client.Factory) *cobra.Command {
	root := &cobra.Command{
		Use:         programName,
		Annotations: map[string]string{cobra.CommandDisplayNameAnnotation: pluginDisplayName},
		Short:       "Work with crews and Kubemoot from the command line",
		Long: `kubectl kmoot is the command-line tool for working with crews and Kubemoot.

It is the scriptable, terminal-native counterpart to the CrewForge IDE: a
convenience layer over the Kubernetes resources Kubemoot manages (crews, agents,
prompt modules, models) plus its live discussions and fitness suites. The
operator remains the single source of lifecycle truth; kubectl kmoot is a client.

kubectl kmoot is early. Commands are added as the tool grows.`,
		Example: `  kubectl kmoot status                          # is the cluster reachable + Kubemoot installed?
  kubectl kmoot crew init demo                  # scaffold a crew
  kubectl kmoot apply -f demo/                  # create its resources
  kubectl kmoot crew get demo                   # inspect it
  kubectl kmoot conversation ask demo "hello"   # ask it something
  kubectl kmoot fitness run demo-starter        # run its fitness suite`,
		// Errors are surfaced once by Execute; usage noise on error is unhelpful.
		SilenceUsage:      true,
		SilenceErrors:     true,
		PersistentPreRunE: requireContext(f),
	}

	// Standard kubectl-style connection flags: --kubeconfig, --context,
	// --namespace, and the auth set.
	f.ConfigFlags.AddFlags(root.PersistentFlags())
	root.PersistentFlags().BoolP(verboseFlag, "v", false, "Print the underlying error after the message (KMOOT_DEBUG=1 does the same)")

	root.SetUsageTemplate(usageTemplate)
	root.AddCommand(newOptionsCommand(root))
	root.AddCommand(newVersionCommand(f))
	root.AddCommand(newInfoCommand(f))
	root.AddCommand(newStatusCommand(f))
	root.AddCommand(newCreateAliasCommand(f))
	root.AddCommand(newMootCommand(f))
	root.AddCommand(newCrewCommand(f))
	root.AddCommand(newAgentCommand(f))
	root.AddCommand(newPromptCommand(f))
	root.AddCommand(newArchetypeCommand(f))
	root.AddCommand(newModelCommand(f))
	conversation := newConversationCommand(f)
	addConversationReplay(conversation, f)
	root.AddCommand(conversation)
	root.AddCommand(newFitnessCommand(f))
	root.AddCommand(newMemoryCommand(f))
	root.AddCommand(newMCPCommand(f))
	root.AddCommand(newLoginCommand(f))
	root.AddCommand(newLogoutCommand(f))
	root.AddCommand(newApplyCommand(f))
	root.AddCommand(newDeleteCommand(f))
	root.AddCommand(newDashboardCommand(f))
	root.AddCommand(newInstallCommand(f))
	root.AddCommand(newUninstallCommand(f))

	markGroups(root)
	markUsageErrors(root)
	completeOutputValues(root)
	return root
}

// Execute runs the root command and returns a process exit code. A failure is
// printed as what went wrong and what to do next, styled when stderr is a
// terminal and NO_COLOR is unset. Ctrl-C and SIGTERM cancel the command's context, so a run ends where it is and
// says so; a second one ends the process at once.
func Execute() int {
	f := client.NewFactory()
	root := newRootCommand(f)
	if args := completionArgs(os.Args); args != nil {
		root.SetArgs(args)
	}
	return executeWith(root, f)
}

// completionArgs returns the arguments that run cobra's completion when the binary was started as
// kubectl_complete-kmoot (kubectl passes the words after the plugin name), and nil otherwise.
func completionArgs(argv []string) []string {
	if len(argv) == 0 || !isCompletionName(argv[0]) {
		return nil
	}
	return append([]string{cobra.ShellCompRequestCmd}, argv[1:]...)
}

// completionPluginName is the name kubectl looks for to complete a plugin's arguments: for
// `kubectl kmoot <Tab>` it runs `kubectl_complete-kmoot <args>` from PATH. The download script and
// the krew setup link that name to kubectl-kmoot, and the binary answers as cobra's __complete.
const completionPluginName = "kubectl_complete-kmoot"

// isCompletionName reports whether the binary was started under the name kubectl runs to complete
// kmoot: the base name of argv[0], with a Windows .exe suffix ignored.
func isCompletionName(argv0 string) bool {
	name := filepath.Base(strings.ReplaceAll(argv0, `\`, "/"))
	return strings.TrimSuffix(name, ".exe") == completionPluginName
}

// executeWith is Execute for a given root: it hands the command a context that a signal cancels.
func executeWith(root *cobra.Command, f *client.Factory) int {
	ctx, stop := signal.NotifyContext(context.Background(), interruptSignals...)
	defer stop()
	go func() {
		<-ctx.Done()
		stop() // the default action returns: the next signal ends the process
	}()
	root.SetContext(ctx)
	return report(root, f, os.Stderr, clierr.Styled(os.Stderr, os.Getenv), os.Getenv)
}
