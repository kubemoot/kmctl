package cmd

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// usageTemplate is cobra's default usage with the two changes kubectl makes: the examples come
// before the flags, and the flags every command accepts (the kubeconfig and connection set) are
// not repeated in each command's help but named once, at "kubectl kmoot options".
const usageTemplate = `Usage:{{if .Runnable}}
  {{.UseLine}}{{end}}{{if .HasAvailableSubCommands}}
  {{.CommandPath}} [command]{{end}}{{if gt (len .Aliases) 0}}

Aliases:
  {{.NameAndAliases}}{{end}}{{if .HasExample}}

Examples:
{{.Example}}{{end}}{{if .HasAvailableSubCommands}}{{$cmds := .Commands}}{{if eq (len .Groups) 0}}

Available Commands:{{range $cmds}}{{if (or .IsAvailableCommand (eq .Name "help"))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{else}}{{range $group := .Groups}}

{{.Title}}{{range $cmds}}{{if (and (eq .GroupID $group.ID) (or .IsAvailableCommand (eq .Name "help")))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{end}}{{if not .AllChildCommandsHaveGroup}}

Additional Commands:{{range $cmds}}{{if (and (eq .GroupID "") (or .IsAvailableCommand (eq .Name "help")))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{end}}{{end}}{{end}}{{if .HasAvailableLocalFlags}}

Flags:
{{flagUsages .LocalFlags | trimTrailingWhitespaces}}{{end}}{{if .HasAvailableSubCommands}}

Use "{{.CommandPath}} [command] --help" for more information about a command.{{end}}{{if .HasParent}}

Use "kubectl kmoot options" for the flags every command accepts (--kubeconfig, --context, -n, -v and the rest).{{end}}
`

func init() {
	cobra.AddTemplateFunc("flagUsages", flagUsages)
}

// flagUsages is the help text of a flag set without pflag's "[=true|false]" after every boolean
// flag, which says nothing a person needs: a boolean flag is given bare to turn it on. Each
// boolean is shown through a copy whose value does not announce itself as an optional-value
// boolean, so pflag prints the bare name and the descriptions stay aligned.
func flagUsages(fs *pflag.FlagSet) string {
	shown := pflag.NewFlagSet(fs.Name(), pflag.ContinueOnError)
	fs.VisitAll(func(f *pflag.Flag) {
		c := *f
		if f.Value.Type() == "bool" {
			c.Value = plainBool{f.Value}
		}
		shown.AddFlag(&c)
	})
	return shown.FlagUsagesWrapped(0)
}

// plainBool shows a boolean flag's value and type but not that it may be given bare, which is
// what makes pflag print "[=true|false]".
type plainBool struct{ pflag.Value }

func (plainBool) Type() string { return "bool" }

// newOptionsCommand is `kubectl kmoot options`: the flags every command accepts, which the commands'
// own help leaves out.
func newOptionsCommand(root *cobra.Command) *cobra.Command {
	return &cobra.Command{
		Use:   "options",
		Short: "Print the flags every command accepts",
		Long: `Print the flags that apply to every kmoot command: the kubeconfig and connection set
(--kubeconfig, --context, -n/--namespace, the authentication flags) and -v. Each command's own
help lists only its own flags.`,
		Example: `  kubectl kmoot options
  kubectl kmoot crew list --context staging -n team-a`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "The following options can be passed to any command:\n\n%s", flagUsages(root.PersistentFlags()))
			return err
		},
	}
}
