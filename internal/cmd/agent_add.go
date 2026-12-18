package cmd

import (
	"errors"
	"fmt"
	"strings"

	"github.com/kubemoot/kmoot/internal/client"
	"github.com/kubemoot/kmoot/internal/scaffold"
	"github.com/kubemoot/kmoot/internal/selfcmd"
	"github.com/spf13/cobra"
)

// agentAddInputs are the flags of `agent add`.
type agentAddInputs struct {
	crew     string
	purpose  string
	role     string
	category string
	noInput  bool
}

// The questions interactive `agent add` asks, each with the plain words that explain it.
const (
	purposeQuestion = `What is this agent for? Say it in plain words, for example "Reads the pods of this namespace and says which are unhealthy". The coordinator reads this to decide when to ask the agent:`
)

// roleQuestion explains each role in the words of Kubemoot's documentation and asks for one.
func roleQuestion() string {
	var b strings.Builder
	b.WriteString("How should Kubemoot see this agent?\n")
	for _, r := range scaffold.Roles() {
		fmt.Fprintf(&b, "  %s: %s.\n", r.Name, r.Explain)
	}
	b.WriteString("Role:")
	return b.String()
}

// roleHelp is the --role flag's help, one line per role.
func roleHelp() string {
	var b strings.Builder
	for _, r := range scaffold.Roles() {
		fmt.Fprintf(&b, "  %-10s %s\n", r.Name, r.Explain)
	}
	return b.String()
}

func newAgentAddCommand(_ *client.Factory) *cobra.Command {
	in := agentAddInputs{}
	cmd := &cobra.Command{
		Use:   "add NAME",
		Short: "Add an agent to a crew's files, one at a time",
		Long: `Add writes one more agent into a crew's directory, the way "kubectl kmoot crew init" wrote the crew: files
only, nothing in a cluster. It writes an Agent and its system prompt, which it builds in ADL from the
purpose you give in plain words, to agent-NAME.yaml (templates/agent-NAME.yaml in a chart). Apply the
crew again to deploy it. The crew's coordinator, which init wrote, is never added this way: a crew has one.

--role says how Kubemoot sees the agent:
` + roleHelp() + `
A tooler calls tools from an MCP server: add an MCPServer to the crew and list the tools it may call
in the agent's enabledTools.

--category is a word of your own, kept as the label ` + scaffold.CategoryLabel + `. Only people read it, in
"kubectl kmoot agent list" and "kubectl kmoot crew describe"; Kubemoot ignores it.

The purpose and the role are asked on a terminal when not given as flags; with --no-input, with CI
set, or when stdin is not a terminal they are required flags. The category is never asked.`,
		Example: `  kubectl kmoot agent add pod-reader --crew ./demo --role tooler --purpose "Reads the pods of this namespace and says which are unhealthy" --category kubernetes
  kubectl kmoot agent add summarizer --crew ./demo --role analyst --purpose "Draws one conclusion from what the others found"
  kubectl kmoot agent add web-search --crew ./demo --role researcher --purpose "Adds current background from the web" --no-input
  kubectl kmoot agent add helper --crew ./demo`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAgentAdd(cmd, args[0], in.withoutPrompts(!canPrompt(cmd, in.noInput)), &huhPrompter{})
		},
	}
	cmd.Flags().StringVar(&in.crew, flagCrew, "", "The crew's directory, as kubectl kmoot crew init wrote it (required)")
	cmd.Flags().StringVar(&in.purpose, "purpose", "", "What the agent is for, in plain words (prompted if unset)")
	cmd.Flags().StringVar(&in.role, "role", "", "How Kubemoot sees the agent: "+strings.Join(scaffold.RoleNames(), ", ")+" (prompted if unset)")
	cmd.Flags().StringVar(&in.category, "category", "", "A word of your own that groups agents; only people read it (optional)")
	cmd.Flags().BoolVar(&in.noInput, "no-input", false, "Never prompt; --purpose and --role are then required")
	_ = cmd.RegisterFlagCompletionFunc("role", cobra.FixedCompletions(scaffold.RoleNames(), cobra.ShellCompDirectiveNoFileComp))
	_ = cmd.MarkFlagDirname(flagCrew)
	return cmd
}

func runAgentAdd(cmd *cobra.Command, name string, in agentAddInputs, p prompter) error {
	if in.crew == "" {
		return usageError{errors.New("--crew is required: the directory kubectl kmoot crew init wrote")}
	}
	o := scaffold.AgentOptions{Dir: in.crew, Name: name, Purpose: in.purpose, Role: in.role, Category: in.category}
	if err := o.Validate(); err != nil && !askable(err, in.noInput) {
		return usageError{err}
	}
	if err := askAgentInputs(&o, in.noInput, p); err != nil {
		return err
	}
	if err := o.Validate(); err != nil {
		return usageError{err}
	}
	paths, err := scaffold.AddAgent(o)
	if errors.Is(err, scaffold.ErrFullNameTooLong) {
		return usageError{err}
	}
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	if _, err := fmt.Fprintf(out, "Added agent %s (%s) to the crew in %s:\n  %s\n", name, o.Role, o.Dir, strings.Join(paths, "\n  ")); err != nil {
		return err
	}
	writeLine(cmd.ErrOrStderr(), fmt.Sprintf("\nNext: apply the crew again, for example: %s apply -f %s", selfcmd.Name(), o.Dir))
	return nil
}

// askable reports whether the validation error is only about an input that interactive mode asks
// for, so the command goes on to ask; with --no-input every error is a usage error.
func askable(err error, noInput bool) bool {
	return !noInput && (errors.Is(err, scaffold.ErrPurposeMissing) || errors.Is(err, scaffold.ErrRoleMissing))
}

// askAgentInputs asks for the purpose and the role when they were not given as flags. The category
// is optional and never asked: it is empty unless --category gives it.
func askAgentInputs(o *scaffold.AgentOptions, noInput bool, p prompter) error {
	if noInput {
		return nil
	}
	if o.Purpose == "" {
		answer, err := p.Text(purposeQuestion, "")
		if err != nil {
			return err
		}
		o.Purpose = strings.TrimSpace(answer)
	}
	if o.Role == "" {
		answer, err := p.Text(roleQuestion(), scaffold.RoleTooler)
		if err != nil {
			return err
		}
		o.Role = strings.ToLower(strings.TrimSpace(answer))
	}
	return nil
}

// withoutPrompts is the inputs with --no-input forced when nothing can be asked.
func (in agentAddInputs) withoutPrompts(none bool) agentAddInputs {
	in.noInput = in.noInput || none
	return in
}
