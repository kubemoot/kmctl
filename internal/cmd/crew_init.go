package cmd

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/kubemoot/kmoot/internal/client"
	"github.com/kubemoot/kmoot/internal/resource"
	"github.com/kubemoot/kmoot/internal/scaffold"
	"github.com/kubemoot/kmoot/internal/selfcmd"
	"github.com/spf13/cobra"
)

// prompter asks the user for inputs not supplied as flags. Abstracted so the
// gather logic is testable without a TTY.
type prompter interface {
	Text(label, def string) (string, error)
	Int(label string, def int) (int, error)
}

// newCrewInitCommand is `kubectl kmoot crew init`: it writes the starter crew's files on this machine and
// changes nothing in a cluster, which is why it is not `create`.
func newCrewInitCommand(f *client.Factory) *cobra.Command {
	in := initInputs{}
	cmd := &cobra.Command{
		Use:   "init NAME",
		Short: "Scaffold a new crew: one coordinator, ready to add agents to",
		Long: `Init scaffolds a new crew (the helm-create analog; it writes files here and changes nothing in a
cluster): one coordinator and nothing else. Until you add agents the crew answers each question
from its coordinator, which means from the model's own knowledge; it has no tools and cannot read
your cluster. Add agents one at a time with "kubectl kmoot agent add", each with a purpose in your own words; it writes
files only, so apply the crew again to deploy them.

The coordinator, a Crew and a CrewSchedulingPolicy, and the crew's prompts are written. The prompts
are markdown in ADL: prompts/crew/CREW.md for what the crew's agents share, prompts/agents/<agent>/AGENT.md
for each agent, prompts/order.yaml, and templates/promptmodules.yaml, which renders each file as a
PromptModule (a bundle gets promptmodules.yaml with the same modules, text inline). How agents take part
in a discussion comes from the crew's archetype, so the prompts hold only what is the crew's own.

--archetype names the CrewArchetype the crew runs on (default panel) in the Crew's spec.archetype.name;
--template picks the shape of the scaffold (and has no relation to the archetype).

The crew ships no models and names no model server. Agents declare capabilities,
and the CrewSchedulingPolicy, which the Crew names with spec.schedulingPolicyRef, states what the crew needs: a model that can call
tools. The scheduler matches it against the cluster's model catalog, so the crew installs unchanged on
any cluster with such a model. Init reads the current cluster's catalog and warns when it has none
(kubectl kmoot model list shows it).

--template=kubernetes-reader scaffolds the Kubernetes-reading starter instead: a read-only guide
to its own Kubernetes namespace that works on any cluster with no configuration. It has a
coordinator, one to five agents (--members N, default 1), one Kubernetes MCP server in
read-only mode with a read-only Role, ADL prompt modules, a scheduling policy, and a fitness suite
that uses the crew's own pods as ground truth.

Agents of that template, in the order --members adds them:
` + agentHelp() + `
NAME is the crew's Kubernetes name: lowercase letters, digits and hyphens, at
most ` + strconv.Itoa(scaffold.MaxNameLength) + ` characters; it becomes the Kubernetes name of the crew's objects.
--display-name is the name people read, any one line of text, such as
"Team Health Guide"; it is stored as the kubemoot.ai/display-name annotation on
the Crew (and on a chart's Chart.yaml) and defaults to NAME.

Inputs not given as flags are prompted for on a terminal. With --no-input, with CI set, or when stdin is not a terminal nothing
is prompted. A bundle (no --chart) names the
namespace of its Moot in every manifest, so "kubectl kmoot apply -f" needs no -n: the project, which is NAME
unless --moot (or -n) names another.

Who may ask a crew is set by the Moot that owns its namespace, not by the crew. A Moot is
cluster scoped and named for the project; the operator creates its namespace. Init writes
NAME-moot.yaml beside the crew's directory, never inside it: a Moot named NAME that makes the
namespace NAME (or, with -n, a Moot and namespace named by --moot or -n), letting anyone who can reach the door
ask, for a try-out on your own cluster. The next step creates it only when it does not exist, and never replaces one that
exists, whose rules then apply to the crew; remove allowAnonymous and set an identity before anyone else can reach the namespace.

The scaffold also writes .vscode/settings.json and .vscode/extensions.json, so VS Code
checks the crew's manifests against the Kubemoot JSON Schemas (a Kubemoot release
asset) as you type and recommends the extensions that do it. --schema-url points the
settings at a mirror of the schema, for a network that cannot reach GitHub.`,
		Example: `  kubectl kmoot crew init demo
  kubectl kmoot crew init demo --template=kubernetes-reader
  kubectl kmoot crew init demo --chart --template=kubernetes-reader --members 5 --no-input
  kubectl kmoot crew init team-health-guide --display-name "Team Health Guide"
  kubectl kmoot crew init demo --dir ./crews
  kubectl kmoot crew init demo --no-input --moot team-a
  kubectl kmoot crew init demo --schema-url https://mirror.example.com/kubemoot_v1alpha1.json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkPath(cmd, outputDirFlag, in.outputDir); err != nil {
				return err
			}
			opts := in.options(args[0], f, cmd.Flags().Changed("members"))
			if err := validateInit(opts); err != nil {
				return err
			}
			asking := canPrompt(cmd, in.noInput)
			if asking && opts.TemplateName() == scaffold.TemplateCoordinator {
				writeLine(cmd.ErrOrStderr(), coordinatorIntro)
			}
			if err := gather(&opts, cmd.Flags().Changed, !asking, &huhPrompter{}); err != nil {
				return err
			}
			return runCrewInit(cmd, f, opts)
		},
	}
	cmd.Flags().StringVar(&in.displayName, "display-name", "", "The name people read, any one line of text (default NAME; prompted if unset)")
	cmd.Flags().StringVar(&in.template, "template", "", "What to scaffold: "+scaffold.TemplateCoordinator+" (the default, one coordinator) or "+scaffold.TemplateKubernetesReader+" (the read-only Kubernetes starter)")
	cmd.Flags().StringVar(&in.archetype, "archetype", scaffold.DefaultArchetype, "The CrewArchetype the crew runs on (Crew spec.archetype.name), a DNS-1123 name; list them with kubectl kmoot archetype list")
	cmd.Flags().IntVar(&in.members, "members", 0, fmt.Sprintf("With --template=%s: agents beside the coordinator, 1 to %d (default 1, prompted if unset)", scaffold.TemplateKubernetesReader, scaffold.MaxMembers))
	_ = cmd.RegisterFlagCompletionFunc("template", cobra.FixedCompletions(scaffold.Templates, cobra.ShellCompDirectiveNoFileComp))
	cmd.Flags().BoolVar(&in.noInput, "no-input", false, "Never prompt; unset inputs take their defaults")
	outputDirFlag.add(cmd.Flags(), &in.outputDir, ".", "Directory to write the scaffold into")
	cmd.Flags().BoolVar(&in.chart, "chart", false, "Lay the crew out as a Helm chart (Chart.yaml, templates/, prompts/, fitness/)")
	cmd.Flags().StringVar(&in.schemaURL, "schema-url", "", "JSON Schema the editor checks the manifests against, for a mirror (default: the newest Kubemoot release's)")
	cmd.Flags().StringVar(&in.moot, "moot", "", "The Moot (the project) the crew belongs to; it owns the crew's namespace, which the manifests name (default NAME; -n is the same)")
	return cmd
}

// initInputs are the flags of `crew init`.
type initInputs struct {
	displayName string
	template    string
	archetype   string
	members     int
	noInput     bool
	outputDir   string
	chart       bool
	schemaURL   string
	moot        string
}

// options is the scaffold's input for crew NAME. --moot wins over -n: both name the project.
func (in initInputs) options(name string, f *client.Factory, membersGiven bool) scaffold.Options {
	project := explicitNamespace(f)
	if in.moot != "" {
		project = in.moot
	}
	template, members := in.template, in.members
	if template == "" {
		template = scaffold.TemplateCoordinator
	}
	if template == scaffold.TemplateKubernetesReader && !membersGiven {
		members = 1
	}
	return scaffold.Options{
		Name: name, DisplayName: in.displayName, Template: template, Archetype: in.archetype, Members: members, OutputDir: in.outputDir,
		Chart: in.chart, Namespace: project, SchemaURL: in.schemaURL,
	}
}

// coordinatorIntro is what interactive init says about the crew it is about to scaffold.
const coordinatorIntro = "A new crew is one coordinator. It answers from its own knowledge until you add agents with kubectl kmoot agent add and apply the crew again."

// validateInit rejects a bad name before anything is asked or written: a usage error.
func validateInit(opts scaffold.Options) error {
	if opts.Template == scaffold.TemplateCoordinator && opts.Members != 0 {
		return usageError{fmt.Errorf("--members sizes the %s starter; add --template=%s", scaffold.TemplateKubernetesReader, scaffold.TemplateKubernetesReader)}
	}
	if err := opts.Validate(); err != nil {
		return usageError{err}
	}
	return nil
}

// runCrewInit writes the scaffold. The files are listed on stdout; the next step goes to stderr,
// because it is advice and not the command's result.
func runCrewInit(cmd *cobra.Command, f *client.Factory, opts scaffold.Options) error {
	written, err := scaffold.Write(opts)
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	if _, err := fmt.Fprintf(out, "Scaffolded crew %s (%s) in %s/%s:\n", crewNamed(opts), crewSize(opts), opts.OutputDir, opts.Name); err != nil {
		return err
	}
	for _, p := range written {
		if _, err := fmt.Fprintf(out, "  %s\n", p); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "\nNext: %s\n", selfcmd.Rewrite(nextStep(opts))); err != nil {
		return err
	}
	warnAboutCatalog(cmd.Context(), f, cmd.ErrOrStderr())
	return nil
}

// newCreateAliasCommand keeps `kubectl kmoot create NAME` working as the hidden, deprecated spelling of
// `kubectl kmoot crew init NAME`: same flags, one line on stderr that points at the new command.
func newCreateAliasCommand(f *client.Factory) *cobra.Command {
	cmd := newCrewInitCommand(f)
	cmd.Use = "create NAME"
	cmd.Hidden = true
	cmd.Example = ""
	run := cmd.RunE
	cmd.RunE = func(c *cobra.Command, args []string) error {
		writeLine(c.ErrOrStderr(), `"kubectl kmoot create" is deprecated: use "kubectl kmoot crew init NAME", which takes the same flags`)
		return run(c, args)
	}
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

// crewSize says what the scaffold holds, for its summary line.
func crewSize(opts scaffold.Options) string {
	if opts.TemplateName() == scaffold.TemplateCoordinator {
		return "one coordinator"
	}
	return fmt.Sprintf("%d agent(s) beside the coordinator", opts.Members)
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
	if opts.TemplateName() == scaffold.TemplateCoordinator {
		return fmt.Sprintf("%s && kubectl kmoot apply -f %[2]s && kubectl kmoot crew wait %[3]s -n %[4]s\nTo give it agents: kubectl kmoot agent add NAME --crew %[2]s --role tooler --purpose \"...\" (it writes files only), then kubectl kmoot apply -f %[2]s again", moot, dir, opts.Name, ns)
	}
	return fmt.Sprintf("%s && kubectl apply -f %s/access && kubectl kmoot apply -f %s", moot, dir, dir)
}

// explicitNamespace is the -n flag when given, else "": the bundle then targets NAME.
func explicitNamespace(f *client.Factory) string {
	if f.ConfigFlags.Namespace == nil {
		return ""
	}
	return *f.ConfigFlags.Namespace
}

// agentHelp lists the agents for the command's long help.
func agentHelp() string {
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
		if changed(s.flag) || (s.flag == "members" && opts.TemplateName() != scaffold.TemplateKubernetesReader) {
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
	n, err := p.Int(fmt.Sprintf("How many agents beside the coordinator (1-%d)?", scaffold.MaxMembers), 1)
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
