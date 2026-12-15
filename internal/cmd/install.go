package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/kubemoot/kmoot/internal/client"
	"github.com/kubemoot/kmoot/internal/install"
	"github.com/kubemoot/kmoot/internal/selfcmd"
	"github.com/spf13/cobra"
	"golang.org/x/term"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/kubemoot/kmoot/internal/clierr"
)

// newInstallDeps builds what the install touches. A variable, so a test swaps in fakes.
var newInstallDeps = func(f *client.Factory) *install.Deps {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	if path := stringValue(f.ConfigFlags.KubeConfig); path != "" {
		rules.ExplicitPath = path
	}
	return install.RealDeps(install.FileKube{Rules: rules})
}

// isTerminalWriter reports whether w is a terminal. A variable, so a test can stand in for a person.
var isTerminalWriter = func(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// useASCII says whether the marks of the install draw in ASCII. A Windows console takes Unicode whatever its
// code page (Go writes it as UTF-16). Elsewhere Unicode is used unless TERM is dumb or the locale is set and
// is not UTF-8. KMOOT_ASCII=1 forces ASCII.
func useASCII(goos string, console bool, env func(string) string) bool {
	if env("KMOOT_ASCII") == "1" || env("TERM") == "dumb" {
		return true
	}
	if goos == "windows" && console {
		return false
	}
	for _, k := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if v := env(k); v != "" {
			low := strings.ToLower(v)
			return !strings.Contains(low, "utf-8") && !strings.Contains(low, "utf8")
		}
	}
	return false
}

// terminalDraws turns on the escape processing menus and colour need. A variable, so a test can stand in for a console.
var terminalDraws = func(w io.Writer) bool {
	f, ok := w.(*os.File)
	return !ok || enableVirtualTerminal(f)
}

func stringValue(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// newUI picks how the install talks: a screen-drawing TUI on a terminal, plain line prompts with --plain
// or when stdin or stdout is not a terminal. Colour only on a terminal with NO_COLOR unset.
func newUI(cmd *cobra.Command, plain bool, command string) *install.UI {
	in, out := cmd.InOrStdin(), cmd.OutOrStdout()
	tty := isTerminalReader(in) && isTerminalWriter(out)
	if tty && !terminalDraws(out) {
		_, _ = fmt.Fprintln(out, "This console cannot draw menus or colour (no virtual terminal support): using plain prompts, as --plain does. Windows Terminal or a current PowerShell window draws the menus.")
		tty = false
	}
	return &install.UI{
		In: in, Out: out, Plain: plain || !tty,
		Styled:  tty && os.Getenv("NO_COLOR") == "",
		Environ: os.Environ(), Command: command,
		ASCII: useASCII(runtime.GOOS, isTerminalWriter(out), os.Getenv),
	}
}

// installError maps the install's own sentinels onto the command's.
func installError(err error) error {
	switch {
	case errors.Is(err, install.ErrInterrupted):
		return exitError{code: exitInterrupted, err: errors.Join(errCancelled, errNothingChanged)}
	case errors.Is(err, install.ErrCancelled):
		return errors.Join(errCancelled, errNothingChanged)
	}
	if errors.Is(err, install.ErrStopped) {
		// the trail said it all: no Error line, the exit code is enough
		return exitError{code: exitInterrupted, err: errors.Join(errQuiet, err)}
	}
	var step *install.StepError
	if errors.As(err, &step) {
		// The trail showed the failure in full: one short line, not the error again.
		return clierr.New(step.Summary(), "", err)
	}
	return err
}

func newInstallCommand(f *client.Factory) *cobra.Command {
	var o install.Options
	var plain bool
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Install Kubemoot: the operator, NATS, a model server and a starter crew",
		Long: `Install Kubemoot on this machine, from the published charts, and end with a crew you can ask.

It asks where to install (a new kind cluster, the default, or one of your kubectl contexts), looks
for an accelerator on this machine (an NVIDIA GPU, or the unified memory of Apple Silicon), and asks
which model server the crew uses: an Ollama or OpenAI-compatible server it finds on this machine
(registered through the host gateway), or a small CPU model it runs in the cluster (slow). With
Ollama it then asks which model the crew should use, suggesting the largest one that fits the
accelerator's memory; any model name you type is accepted. Before anything changes it shows a summary
of what it will do.

The model server and the model are written to a file under your config directory (kubemoot/model.yaml)
and applied from it. Edit the file and run kubectl apply -f on it to change the model later.

Before it changes anything it checks free memory (the machine's for a new kind cluster, the
cluster's allocatable memory for a context) and stops kindly when it is too little. It refuses a
context that is unreachable, already has Kubemoot, or lacks what the install needs.

The install mode is demo (the default: easy to use, anonymous callers and a readable dashboard allowed) or
production (--mode production: the chart's hardened defaults, with no anonymous callers, token authentication
on the crew liaison, and network policies on NATS monitoring and the model servers). It is passed to the
Kubemoot chart as global.mode and recorded with the install.

Every question can be answered by a flag, so a fully flagged run asks nothing; --yes takes the
suggestion of every question left, and prints one line for each decision, naming the flag that sets
it. Ctrl-C at a question stops with nothing changed and exits 130. On a terminal the
questions are arrow-key menus and the slow steps show a spinner. With --plain, or with no
terminal, the same questions are plain line-by-line prompts read from stdin; a question it cannot
ask stops the install and names its flag.

What it creates is recorded under your config directory (kubemoot/quickstart), and kubectl kmoot uninstall
removes exactly that; the model file stays. Your current kubectl context is
not changed.

Needs kubectl and helm, and docker and kind for a new kind cluster.

What to do after the install: ` + install.NextStepsDocs + `.`,
		Example: `  kubectl kmoot install                                     # ask, then install
  kubectl kmoot install --plain                             # plain prompts, no screen drawing
  kubectl kmoot install --new-kind --model-server host --yes   # nothing to ask (CI)
  kubectl kmoot install --context my-cluster --model-server cpu --yes
  kubectl kmoot install --model qwen3:14b                   # use this model instead of the suggestion
  kubectl kmoot install --mode production                   # the hardened profile instead of the demo defaults
  kubectl kmoot install --accelerator-memory 12             # suggest a model for 12 GB (0 means CPU only)
  kubectl kmoot install --version 0.98.0-rc.67 --source oci+http://registry.example.com/kubemoot --insecure-registry --registry-auth ~/.config/kubemoot/pull.json --manifests ./quickstart   # an unpublished candidate from a private registry`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			o.Context = stringValue(f.ConfigFlags.Context)
			o.OllamaHost = os.Getenv("OLLAMA_HOST")
			o.Manifests = manifestsDir(o.Manifests, os.Getenv)
			o.AcceleratorMemorySet = cmd.Flags().Changed("accelerator-memory")
			o.ModelSet = cmd.Flags().Changed(flagModel)
			o.ModeSet = cmd.Flags().Changed(flagMode)
			o.RealCommand = realCommand(os.Args)
			in := &install.Installer{D: newInstallDeps(f), UI: newUI(cmd, plain, selfcmd.Program+" install"), O: o}
			in.D.ToolNote = in.UI.Note
			in.UI.LogPath = in.D.Log.Path
			return installError(in.Run(signalContext(cmd)))
		},
	}
	fl := cmd.Flags()
	fl.BoolVar(&o.NewKind, "new-kind", false, "Make a new kind cluster (the default when the kubeconfig has no contexts)")
	fl.StringVar(&o.KindName, "kind-name", install.DefaultKindName, "Name of the new kind cluster")
	fl.StringVar(&o.ModelServer, "model-server", "", "Where the models come from: host (a server found on this machine) or cpu (a small model in the cluster)")
	fl.StringVar(&o.ModelEndpoint, "model-endpoint", "", "Address of the host model server as this machine reaches it (any host name or address, not only this machine; default: the OLLAMA_HOST environment variable, then localhost:11434 and localhost:8000)")
	fl.StringVar(&o.Model, flagModel, "", "The model the crew uses, such as qwen3:14b (default: the largest in the list that fits the accelerator; any name is accepted)")
	fl.Float64Var(&o.AcceleratorMemory, "accelerator-memory", 0, "Accelerator memory in GiB to suggest a model for, instead of detecting it; 0 means CPU only. Use it for a card whose memory detection reads wrong, such as a modded card")
	fl.StringVar(&o.Mode, flagMode, install.ModeDemo, "Install mode: demo (easy to use, anonymous callers allowed) or production (hardened defaults: no anonymous callers, token auth on the liaison, network policies)")
	fl.BoolVar(&o.Rerun, "rerun", false, "Go on into an install kmoot recorded")
	fl.BoolVar(&plain, "plain", false, "Plain line-by-line prompts from stdin; no screen drawing")
	fl.StringVar(&o.Ask, "ask", "", "Ask the crew this question at the end and wait for the answer (for CI)")
	fl.StringVar(&o.Chart, "chart", "", "Operator chart: a path or OCI reference (default: the published chart)")
	fl.StringVar(&o.Version, "version", "", "Kubemoot release: its chart and installer manifests together (default: the newest final; a release candidate needs --source)")
	fl.StringVar(&o.Version, "chart-version", "", "Old name of --version")
	_ = fl.MarkHidden("chart-version")
	fl.BoolVar(&o.DryRun, "dry-run", false, "Run every check, print what would be created, and change nothing")
	fl.StringArrayVar(&o.Sets, "set", nil, "Set a value of the Kubemoot chart, key=value (repeatable)")
	fl.StringArrayVarP(&o.ValuesFiles, "values", "f", nil, "A values file for the Kubemoot chart (repeatable, overlaid left to right)")
	fl.StringVar(&o.Manifests, "manifests", "", "Use the installer manifests in this directory instead of the download, without checking them (air-gapped installs, unreleased manifests). The KMOOT_MANIFESTS environment variable is the same; this flag wins")
	fl.StringVar(&o.Source, "source", "", "OPT-IN: take the charts and images from oci://HOST/PROJECT instead of the public release (a release candidate lives there)")
	fl.BoolVar(&o.InsecureRegistry, "insecure-registry", false, "OPT-IN: allow plain HTTP (oci+http://) or an unverified TLS certificate for --source")
	fl.StringVar(&o.RegistryAuth, "registry-auth", "", "A Docker config.json with the credentials of the --source registry (valid only with --source); kmoot never prints it")
	fl.BoolVar(&o.AllowUnsigned, "allow-unsigned", false, "OPT-IN: do not verify the Sigstore signature of the downloaded manifests")
	fl.DurationVar(&o.ReadinessTimeout, "readiness-timeout", install.DefaultReadinessTimeout, "A safety net, not the pace: a wait ends on the state it waits for (a slow download counts as progress and a pod that cannot start stops it at once), and this ends it only after this long without progress; the default fits a 6 GB download on a slow home link")
	fl.DurationVar(&o.DownloadTimeout, "download-timeout", install.DefaultDownloadTimeout, "How long the manifests and the model download may take")
	fl.DurationVar(&o.AskTimeout, "ask-timeout", install.DefaultAskTimeout, "How long to wait for the crew's answer to the first question")
	addYesFlag(cmd, &o.Yes)
	return cmd
}

func newUninstallCommand(f *client.Factory) *cobra.Command {
	var o install.UninstallOptions
	var plain bool
	cmd := &cobra.Command{
		Use:   "uninstall",
		Short: "Remove what kubectl kmoot install created, and nothing else",
		Long: `Remove exactly what kubectl kmoot install recorded: the starter crew and its Moot, the Helm releases,
the model server and models the install registered (the model file itself stays), the CPU Ollama, the NATS trust Secret, the Kubemoot and CloudNativePG CRDs, the namespaces the
install made, and last the kind cluster, only when the install created it. A cluster the install
created is deleted whole.

It never deletes a cluster or context the install did not create, and it stops at a Moot it did not
create (--include-others removes those too). It acts only on a cluster whose fingerprint matches
the record. It shows the plan and asks before deleting; --plan shows it and stops.`,
		Example: `  kubectl kmoot uninstall --plan                  # what would be removed
  kubectl kmoot uninstall --context kind-kubemoot # remove that install
  kubectl kmoot uninstall --yes`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			o.Context = stringValue(f.ConfigFlags.Context)
			u := &install.Uninstaller{D: newInstallDeps(f), UI: newUI(cmd, plain, "kubectl kmoot uninstall"), O: o}
			u.UI.LogPath = u.D.Log.Path
			u.D.ToolNote = u.UI.Note
			return installError(u.Run(signalContext(cmd)))
		},
	}
	fl := cmd.Flags()
	fl.BoolVar(&o.PlanOnly, "plan", false, "Print what would be removed and stop")
	fl.BoolVar(&o.KeepCluster, "keep-cluster", false, "Remove the contents of a kind cluster kmoot made, but keep the cluster")
	fl.DurationVar(&o.Timeout, "timeout", defaultUninstallTimeout(os.Getenv), "Safety net for each deletion (default: UNINSTALL_TIMEOUT seconds, else 600)")
	fl.BoolVar(&o.IncludeOthers, "include-others", false, "Also delete Moots the install did not create")
	fl.BoolVar(&plain, "plain", false, "Plain line-by-line prompts from stdin; no screen drawing")
	addYesFlag(cmd, &o.Yes)
	return cmd
}

// signalContext is the command's context, which the root cancels on interrupt.
func signalContext(cmd *cobra.Command) context.Context {
	if ctx := cmd.Context(); ctx != nil {
		return ctx
	}
	return context.Background()
}

// defaultUninstallTimeout is UNINSTALL_TIMEOUT (seconds, as the shell uninstall reads it), else 10 minutes.
func defaultUninstallTimeout(getenv func(string) string) time.Duration {
	if secs, err := strconv.Atoi(getenv("UNINSTALL_TIMEOUT")); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	return install.DefaultUninstallTimeout
}

// realCommand is the command line as typed, without --dry-run, for the dry run to print as the way to run it.
func realCommand(args []string) string {
	if len(args) < 2 {
		return ""
	}
	out := []string{pluginDisplayName}
	for _, a := range args[1:] {
		switch {
		case a == "--dry-run" || a == "--dry-run=true":
		case strings.ContainsAny(a, " \t\"'$"):
			out = append(out, strconv.Quote(a))
		default:
			out = append(out, a)
		}
	}
	return strings.Join(out, " ")
}

// manifestsDir is the installer manifests directory: the --manifests flag when given, else the
// KMOOT_MANIFESTS environment variable (empty is ignored). Either way the files are not verified.
func manifestsDir(flagValue string, getenv func(string) string) string {
	if flagValue != "" {
		return flagValue
	}
	return getenv("KMOOT_MANIFESTS")
}
