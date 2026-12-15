package cmd

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/kubemoot/kmoot/internal/client"
	"github.com/kubemoot/kmoot/internal/clierr"
	"github.com/kubemoot/kmoot/internal/conversation"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// verboseFlag is the root flag that adds the underlying error to the message.
const verboseFlag = "verbose"

// Exit codes: 0 success, 1 any other failure, 2 a mistake in the command line (an unknown command
// or flag, the wrong number of arguments, an invalid name), 3 an answer that is a failure.
const (
	exitFailure  = 1
	exitUsage    = 2
	exitNoAnswer = 3
	// exitInterrupted is 128 plus SIGINT: the person pressed Ctrl-C at a question.
	exitInterrupted = 130
	cancelledText   = "Cancelled."
)

// errQuiet marks an error whose screen was already shown: the exit code is all that is left to say.
var errQuiet = errors.New("already shown")

// errCancelled is a change the person declined at the confirmation: nothing was changed, and that
// is the outcome they asked for, so it is not a failure.
var errCancelled = errors.New("cancelled by the person at the confirmation")

// errNothingChanged joins errCancelled when the command says nothing was changed.
var errNothingChanged = errors.New("nothing was changed")

// exitError gives a failure its own exit code.
type exitError struct {
	code int
	err  error
}

func (e exitError) Error() string { return e.err.Error() }
func (e exitError) Unwrap() error { return e.err }

// exitCode is the process exit code for a command's error: 2 for a usage mistake, the code an
// exitError carries, else 1.
func exitCode(err error) int {
	var x exitError
	switch {
	case errors.As(err, &x):
		return x.code
	case errors.Is(err, conversation.ErrAllFailed):
		return exitNoAnswer
	case isUsageError(err):
		return exitUsage
	}
	return exitFailure
}

// report runs root and, when it fails, writes the explained error to stderr and
// returns the exit code. A declined confirmation prints "Cancelled." and is not a failure.
// Verbose output comes from --verbose or KMOOT_DEBUG.
func report(root *cobra.Command, f *client.Factory, stderr io.Writer, styled bool, getenv func(string) string) int {
	cmd, err := root.ExecuteC()
	if err == nil {
		return 0
	}
	if errors.Is(err, errQuiet) {
		return exitCode(err)
	}
	if errors.Is(err, errCancelled) {
		text := cancelledText
		if errors.Is(err, errNothingChanged) {
			text += " Nothing was changed."
		}
		_, _ = fmt.Fprintln(stderr, text)
		var x exitError
		if errors.As(err, &x) {
			return x.code
		}
		return 0
	}
	verbose, _ := root.PersistentFlags().GetBool(verboseFlag)
	format := clierr.Format{Verbose: verbose || clierr.Debug(getenv), Styled: styled}
	_ = clierr.Write(stderr, explain(err, cmd, f), format)
	return exitCode(err)
}

// explain turns a command's error into the message kmoot prints: an explanation
// a command already gave, a usage mistake with the command's usage line, a named
// Kubemoot object that does not exist, or a Kubernetes client failure.
func explain(err error, cmd *cobra.Command, f *client.Factory) *clierr.Error {
	// An explanation a command gave comes first: its cause may itself be a 404
	// that missingObject would explain differently.
	if e, ok := clierr.As(err); ok {
		return e
	}
	if errors.Is(err, conversation.ErrAllFailed) {
		return clierr.New(err.Error(), "Each agent's failure is in the summary above; -o json has it under summary.agents", err)
	}
	if isUsageError(err) {
		return usageHint(cmd, err)
	}
	ns := f.Namespace()
	if e := missingNamespace(err); e != nil {
		return e
	}
	if e := missingObject(err, ns); e != nil {
		return e
	}
	return clierr.Explain(err, clierr.Env{Kubeconfig: kubeconfigFlag(f), Context: f.CurrentContext(), Namespace: ns})
}

// kubeconfigFlag is the --kubeconfig value, or empty when it was not passed.
func kubeconfigFlag(f *client.Factory) string {
	if f.ConfigFlags.KubeConfig == nil {
		return ""
	}
	return *f.ConfigFlags.KubeConfig
}

// usageError marks a mistake in the command line: a bad flag or the wrong number
// of arguments.
type usageError struct{ err error }

func (u usageError) Error() string { return u.err.Error() }
func (u usageError) Unwrap() error { return u.err }

// usageOf marks err, when there is one, as a mistake in the command line.
func usageOf(err error) error {
	if err == nil {
		return nil
	}
	return usageError{err}
}

// isUsageError reports whether err is a command-line mistake. Cobra reports an
// unknown command from the root without a type, so that one is told by its text;
// TestErrors_BadFlagsAndArgs pins the wording.
func isUsageError(err error) bool {
	var u usageError
	return errors.As(err, &u) || strings.HasPrefix(err.Error(), "unknown command ")
}

// usageHint keeps cobra's first line, which names the mistake, and points at the
// command's usage line and help.
func usageHint(cmd *cobra.Command, err error) *clierr.Error {
	msg, _, _ := strings.Cut(err.Error(), "\n")
	return clierr.New(msg, fmt.Sprintf("Usage: %s (see %s --help)", cmd.UseLine(), cmd.CommandPath()), err)
}

// markUsageErrors makes every command in the tree report flag and argument
// mistakes as usage errors. Subcommands inherit the root's flag error function.
func markUsageErrors(root *cobra.Command) {
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return usageError{err} })
	markArgErrors(root)
	markRequiredFlags(root)
}

// markRequiredFlags makes a missing required flag (one marked with MarkFlagRequired) a usage error,
// for c and its subcommands. cobra reports it as a plain error (exit 1) and only after the root's
// PersistentPreRunE has asked the cluster whether the context works. Cobra runs a command's Args
// before that, so the check rides on Args: a usage error never touches the cluster or the kubeconfig.
func markRequiredFlags(c *cobra.Command) {
	if args := c.Args; args != nil || !c.HasSubCommands() {
		if args == nil {
			args = cobra.ArbitraryArgs // what cobra accepts for a command without Args and subcommands
		}
		c.Args = func(cmd *cobra.Command, a []string) error {
			if err := missingRequiredFlag(cmd); err != nil {
				return usageError{err}
			}
			return args(cmd, a)
		}
	}
	for _, sub := range c.Commands() {
		markRequiredFlags(sub)
	}
}

// missingRequiredFlag names the required flags the command line did not set.
func missingRequiredFlag(cmd *cobra.Command) error {
	var missing []string
	cmd.Flags().VisitAll(func(f *pflag.Flag) {
		if _, required := f.Annotations[cobra.BashCompOneRequiredFlag]; required && !f.Changed {
			missing = append(missing, f.Name)
		}
	})
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf("required flag(s) %q not set", strings.Join(missing, `", "`))
}

// markArgErrors wraps the argument validator of c and its subcommands.
func markArgErrors(c *cobra.Command) {
	if args := c.Args; args != nil {
		c.Args = func(cmd *cobra.Command, a []string) error {
			if err := args(cmd, a); err != nil {
				return usageError{err}
			}
			return nil
		}
	}
	for _, sub := range c.Commands() {
		markArgErrors(sub)
	}
}

// kindNoun names a Kubemoot resource in messages, and the kmoot command that
// lists it.
type kindNoun struct{ name, command string }

// kindNouns maps each resource the noun commands read to its name and command.
var kindNouns = map[string]kindNoun{
	resourceCrews:       {nounCrew, nounCrew},
	"agents":            {nounAgent, nounAgent},
	"promptmodules":     {"prompt module", "prompt"},
	"modelservers":      {"model server", resourceModel},
	"crewfitnesssuites": {"fitness suite", "fitness"},
}

// missingNamespace explains a 404 for a namespace that does not exist: a Moot owns a namespace, so
// the way to have one is to create the Moot, which is named for it unless a pattern says otherwise.
func missingNamespace(err error) *clierr.Error {
	var se *apierrors.StatusError
	if !errors.As(err, &se) || !apierrors.IsNotFound(err) {
		return nil
	}
	d := se.Status().Details
	if d == nil || d.Kind != "namespaces" || d.Name == "" {
		return nil
	}
	return clierr.New(fmt.Sprintf("namespace %q does not exist", d.Name),
		fmt.Sprintf("A Moot owns a namespace and the operator creates it: create the Moot with: kubectl kmoot moot create %s (the namespace is named for the Moot; --namespace-pattern changes that)", d.Name), err)
}

// missingObject explains a 404 for a named Kubemoot object, or returns nil.
func missingObject(err error, namespace string) *clierr.Error {
	var se *apierrors.StatusError
	if !clierr.MissingObject(err) || !errors.As(err, &se) {
		return nil
	}
	d := se.Status().Details
	noun, ok := kindNouns[d.Kind]
	if !ok {
		return nil
	}
	return clierr.New(noun.notIn(d.Name, namespace), noun.findHint(), err)
}

// notIn says no object of this kind has the name in the namespace.
func (n kindNoun) notIn(name, namespace string) string {
	return fmt.Sprintf("no %s %q in namespace %q", n.name, name, namespace)
}

// findHint names the command that lists this kind in every namespace.
func (n kindNoun) findHint() string {
	return fmt.Sprintf("Find it in every namespace with: kubectl kmoot %s list -A", n.command)
}
