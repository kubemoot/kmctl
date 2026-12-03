package cmd

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/kubemoot/kmctl/internal/client"
	"github.com/kubemoot/kmctl/internal/resource"
	"github.com/kubemoot/kmctl/internal/scaffold"
	"github.com/spf13/cobra"
)

// prompter asks the user for inputs not supplied as flags. Abstracted so the
// gather logic is testable without a TTY.
type prompter interface {
	Text(label, def string) (string, error)
	Int(label string, def int) (int, error)
}

func newCreateCommand(f *client.Factory) *cobra.Command {
	var (
		members     int
		displayName string
		noInput     bool
		outputDir   string
		chart       bool
		schemaURL   string
	)
	cmd := &cobra.Command{
		Use:   "create NAME",
		Short: "Scaffold the starter crew: small, complete, and working",
		Long: `Create scaffolds the starter crew (the helm-create analog): a read-only guide
to its own Kubernetes namespace that works on any cluster with no configuration.
It has a coordinator, one to five specialists, one Kubernetes MCP server in
read-only mode with a read-only Role, ADL prompt modules, a scheduling policy, and
a fitness suite that uses the crew's own pods as ground truth.

Specialists, in the order --members adds them:
` + specialistHelp() + `
The crew ships no models and names no model server. Agents declare capabilities,
and the CrewSchedulingPolicy states what the crew needs: every phase requires a
model that can call tools, mulling ranks models by qualityBias, and triage favors
the model measured fastest. The scheduler matches it against the cluster's model
catalog, so the crew installs unchanged on any cluster with a model that can call
tools. Create reads the current cluster's catalog and warns when it has none
(kmctl model list shows it).

NAME is the crew's technical name: lowercase letters, digits and hyphens, at
most ` + strconv.Itoa(scaffold.MaxNameLength) + ` characters; it becomes the Kubernetes name of the crew's objects.
--display-name is the name people read, any one line of text, such as
"Homelab Health Guide"; it is stored as the kubemoot.ai/display-name annotation on
the Crew (and on a chart's Chart.yaml) and defaults to NAME.

Inputs not given as flags are prompted for interactively. With --no-input nothing
is prompted, and --members defaults to 1. A bundle (no --chart) is applied to the
namespace of its Moot: the project, which is NAME unless -n names another.

Who may ask a crew is set by the Moot that owns its namespace, not by the crew. A Moot is
cluster scoped and named for the project; the operator creates its namespace. Create writes
NAME-moot.yaml beside the crew's directory, never inside it: a Moot named NAME that makes the
namespace NAME (or, with -n, a Moot and namespace named by -n), letting anyone who can reach the door
ask, for a try-out on your own cluster. The next step creates it only when it does not exist, and never replaces one that
exists, whose rules then apply to the crew; remove allowAnonymous and set an identity before anyone else can reach the namespace.

The scaffold also writes .vscode/settings.json and .vscode/extensions.json, so VS Code
checks the crew's manifests against the Kubemoot JSON Schemas (a Kubemoot release
asset) as you type and recommends the extensions that do it. --schema-url points the
settings at a mirror of the schema, for a network that cannot reach GitHub.`,
		Example: `  kmctl create demo
  kmctl create demo --chart --members 5 --no-input
  kmctl create homelab-health-guide --display-name "Homelab Health Guide"
  kmctl create demo --dir ./crews
  kmctl create demo --members 2 --no-input -n team-a
  kmctl create demo --schema-url https://mirror.example.com/kubemoot_v1alpha1.json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkPath(cmd, outputDirFlag, outputDir); err != nil {
				return err
			}
			opts := scaffold.Options{
				Name:        args[0],
				DisplayName: displayName,
				Members:     members,
				OutputDir:   outputDir,
				Chart:       chart,
				Namespace:   explicitNamespace(f),
				SchemaURL:   schemaURL,
			}
			if err := gather(&opts, cmd.Flags().Changed, noInput, &huhPrompter{}); err != nil {
				return err
			}
			written, err := scaffold.Write(opts)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if _, err := fmt.Fprintf(out, "Scaffolded crew %s (%d specialist(s) beside the coordinator) in %s/%s:\n", crewNamed(opts), opts.Members, opts.OutputDir, opts.Name); err != nil {
				return err
			}
			for _, p := range written {
				if _, err := fmt.Fprintf(out, "  %s\n", p); err != nil {
					return err
				}
			}
			if _, err := fmt.Fprintf(out, "\nNext: %s\n", nextStep(opts)); err != nil {
				return err
			}
			warnAboutCatalog(cmd.Context(), f, cmd.ErrOrStderr())
			return nil
		},
	}
	cmd.Flags().StringVar(&displayName, "display-name", "", "The name people read, any one line of text (default NAME; prompted if unset)")
	cmd.Flags().IntVar(&members, "members", 1, fmt.Sprintf("Specialists beside the coordinator, 1 to %d (prompted if unset)", scaffold.MaxMembers))
	cmd.Flags().BoolVar(&noInput, "no-input", false, "Never prompt; unset inputs take their defaults")
	outputDirFlag.add(cmd.Flags(), &outputDir, ".", "Directory to write the scaffold into")
	cmd.Flags().BoolVar(&chart, "chart", false, "Lay the crew out as a Helm chart (Chart.yaml, templates/, fitness/)")
	cmd.Flags().StringVar(&schemaURL, "schema-url", "", "JSON Schema the editor checks the manifests against, for a mirror (default: the newest Kubemoot release's)")
	return cmd
}

// crewNamed is the crew as the summary names it: "demo", or "Demo Crew" (demo).
func crewNamed(opts scaffold.Options) string {
	named := strconv.Quote(opts.Display())
	if opts.Display() != opts.Name {
		named += " (" + opts.Name + ")"
	}
	return named
}

// nextStep is the command that deploys what was just scaffolded: the Moot first, which makes the
// namespace, then the crew into it.
func nextStep(opts scaffold.Options) string {
	dir := opts.OutputDir + "/" + opts.Name
	ns := opts.TargetNamespace()
	// A Moot is created only where there is none: create never replaces one that exists.
	moot := fmt.Sprintf("(kubectl get moot %[1]s >/dev/null 2>&1 || kubectl create -f %[2]s/%[3]s) && kubectl wait --for=jsonpath='{.status.namespace}'=%[4]s moot/%[1]s --timeout=2m", opts.MootName(), opts.OutputDir, opts.MootFile(), ns)
	if opts.Chart {
		return fmt.Sprintf("%s && helm upgrade --install %s %s --namespace %s", moot, opts.Name, dir, ns)
	}
	return fmt.Sprintf("%[1]s && kubectl apply -n %[2]s -f %[3]s/access && kmctl apply -n %[2]s -f %[3]s", moot, ns, dir)
}

// explicitNamespace is the -n flag when given, else "": the bundle then targets NAME.
func explicitNamespace(f *client.Factory) string {
	if f.ConfigFlags.Namespace == nil {
		return ""
	}
	return *f.ConfigFlags.Namespace
}

// specialistHelp lists the specialists for the command's long help.
func specialistHelp() string {
	var b strings.Builder
	for i, line := range scaffold.SizeSummary(scaffold.MaxMembers) {
		fmt.Fprintf(&b, "  %d. %s\n", i+1, line)
	}
	return b.String()
}

// gather fills any input not provided as a flag, prompting unless noInput.
func gather(opts *scaffold.Options, changed func(string) bool, noInput bool, p prompter) error {
	if noInput {
		return nil
	}
	steps := []struct {
		flag string
		ask  func(*scaffold.Options, prompter) error
	}{
		{"display-name", askDisplayName},
		{"members", askMembers},
	}
	for _, s := range steps {
		if changed(s.flag) {
			continue
		}
		if err := s.ask(opts, p); err != nil {
			return err
		}
	}
	return nil
}

func askDisplayName(opts *scaffold.Options, p prompter) error {
	name, err := p.Text("Display name, the name people read (any text):", opts.Name)
	if err == nil {
		opts.DisplayName = strings.TrimSpace(name)
	}
	return err
}

func askMembers(opts *scaffold.Options, p prompter) error {
	n, err := p.Int(fmt.Sprintf("How many specialists beside the coordinator (1-%d)?", scaffold.MaxMembers), 1)
	if err == nil {
		opts.Members = n
	}
	return err
}

// warnAboutCatalog warns when the current cluster's model catalog has no model
// that can call tools, which the scaffolded crew requires. Scaffolding needs no
// cluster, so a cluster that cannot be read gets no warning.
func warnAboutCatalog(ctx context.Context, f *client.Factory, w io.Writer) {
	dc, err := f.Dynamic()
	if err != nil {
		return
	}
	cat, err := resource.ReadCatalog(ctx, dc, "")
	if err != nil {
		return
	}
	warnIfNoToolCalling(w, cat, "")
}
