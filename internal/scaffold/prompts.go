package scaffold

import (
	"fmt"
	"path"
	"strconv"
	"strings"
)

// A crew's prompts are markdown files, one per layer entry, as the reference crews ship them
// (kubemoot docs, concepts/prompt-layers): CREW.md holds what the crew's agents share and one
// AGENT.md per agent holds that agent's own text. A chart lays the files out under prompts/ and its
// templates/promptmodules.yaml renders each one as a PromptModule; a bundle (plain YAML) writes the
// same PromptModules with the text inline. The discussion behavior every crew shares comes from the
// CrewArchetype (panel) and the base layer, so these files hold only what is the crew's own.
const (
	layerCrew  = "crew"
	layerAgent = "agent"

	crewFile  = "CREW.md"
	agentFile = "AGENT.md"

	// A bundle keeps every prompt in promptModulesFile; a chart renders its prompts files with the template at chartPromptModulesFile.
	promptModulesFile      = "promptmodules.yaml"
	chartPromptModulesFile = "templates/" + promptModulesFile

	// The orders of the layers' modules: the crew's text first, an agent's after it, the coordinator's last.
	orderCrew        = 10
	orderAgent       = 30
	orderCoordinator = 50

	labelCrew  = "kubemoot.ai/crew"
	labelLayer = "kubemoot.ai/layer"
	labelAgent = "kubemoot.ai/agent"

	promptsDir = "prompts"
	orderFile  = promptsDir + "/order.yaml"
)

// promptFile is one prompt of a crew: a markdown file and the PromptModule it becomes.
type promptFile struct {
	Layer string // layerCrew or layerAgent
	Agent string // the agent's name, for layerAgent
	Name  string // the module's name: the crew's name for CREW.md, the agent's name for AGENT.md
	Order int    // the module's spec.order
	Text  string // the whole file, frontmatter included
}

// File is the file name, which is the module's spec.file.
func (p promptFile) File() string {
	if p.Layer == layerCrew {
		return crewFile
	}
	return agentFile
}

// Path is where a chart keeps the file.
func (p promptFile) Path() string {
	if p.Layer == layerCrew {
		return path.Join(promptsDir, layerCrew, crewFile)
	}
	return agentPromptPath(p.Agent)
}

// agentPromptPath is where a chart keeps one agent's AGENT.md.
func agentPromptPath(agentName string) string {
	return path.Join(promptsDir, "agents", agentName, agentFile)
}

// markdownPrompt is a prompt file: the frontmatter every file opens with, then the ADL text.
func markdownPrompt(name, description, body string) string {
	return "---\nname: " + name + "\ndescription: " + strconv.Quote(description) + "\nuse: system\n---\n\n" + strings.TrimRight(body, "\n") + "\n"
}

// promptFiles are the prompts of the crew the options describe, the crew's first.
func (o Options) promptFiles(d templateData) ([]promptFile, error) {
	crewBody, coordBody := coordinatorCrewBody, coordinatorBody
	if o.TemplateName() == TemplateKubernetesReader {
		crewBody, coordBody = kubernetesCrewBody, kubernetesCoordinatorBody
	}
	crew, err := render(crewFile, crewBody, d)
	if err != nil {
		return nil, fmt.Errorf("render %s: %w", crewFile, err)
	}
	coord, err := render(agentFile, coordBody, d)
	if err != nil {
		return nil, fmt.Errorf("render %s: %w", agentFile, err)
	}
	coordName := o.Name + "-coordinator"
	files := []promptFile{
		{Layer: layerCrew, Name: o.Name, Order: orderCrew,
			Text: markdownPrompt(o.Name, crewPromptSummary(d, o.TemplateName()), crew)},
	}
	for _, a := range d.Agents {
		files = append(files, promptFile{Layer: layerAgent, Agent: a.Name, Name: a.Name, Order: orderAgent,
			Text: markdownPrompt(a.Name, a.Summary, a.PromptBody(o.Chart))})
	}
	return append(files, promptFile{Layer: layerAgent, Agent: coordName, Name: coordName, Order: orderCoordinator,
		Text: markdownPrompt(coordName, "How the coordinator of the "+o.Name+" crew picks the agents for a question and writes the answer", coord)}), nil
}

func crewPromptSummary(d templateData, template string) string {
	if template == TemplateKubernetesReader {
		return "How the agents of the " + d.Name + " crew read their Kubernetes namespace: scope, read-only, and how to name what they found"
	}
	return "How the agents of the " + d.Name + " crew work: what the crew is for and what it has"
}

// orderYAML is prompts/order.yaml: each module's name and its order. Lower comes earlier in an agent's
// system prompt among the files of one layer.
func orderYAML(files []promptFile) string {
	var b strings.Builder
	b.WriteString(orderHeader)
	for _, f := range files {
		fmt.Fprintf(&b, "%s: %d\n", f.Name, f.Order)
	}
	return b.String()
}

const orderHeader = `# The order of each prompt: the number a module's spec.order gets, by the module's name. Lower
# comes earlier in an agent's system prompt among the files of one layer. A module is named for
# its file without .md; CREW.md takes the chart's name and AGENT.md the name of its agent's folder.
`

// chartPromptFiles are the files of a chart's prompts/ tree, by path.
func chartPromptFiles(files []promptFile) map[string]string {
	out := map[string]string{orderFile: orderYAML(files)}
	for _, f := range files {
		out[f.Path()] = f.Text
	}
	return out
}

// bundlePromptModules renders the prompts as the PromptModules of a bundle's promptmodules.yaml, the text
// inline, each carrying spec.file and its layer labels.
func bundlePromptModules(crew, namespace string, files []promptFile) string {
	docs := make([]string, 0, len(files))
	for _, f := range files {
		docs = append(docs, promptModuleYAML(crew, namespace, f))
	}
	return bundlePromptsHeader + strings.Join(docs, "---\n")
}

const bundlePromptsHeader = `# The crew's behavior, in ADL, one PromptModule for each markdown prompt: the crew's own text
# (layer crew) and each agent's (layer agent). Edit a rule, apply, and the agents pick it up. What
# every crew shares, taking part in a discussion and the signals, comes from the crew's archetype.
`

// promptModuleYAML is one PromptModule: spec.file, spec.order, the layer labels and the file as content.
func promptModuleYAML(crew, namespace string, f promptFile) string {
	var b strings.Builder
	b.WriteString("apiVersion: kubemoot.ai/v1alpha1\nkind: PromptModule\nmetadata:\n  name: " + f.Name + "\n")
	if namespace != "" {
		b.WriteString("  namespace: " + namespace + "\n")
	}
	b.WriteString("  labels:\n    " + labelCrew + ": " + crew + "\n    " + labelLayer + ": " + f.Layer + "\n")
	if f.Layer == layerAgent {
		b.WriteString("    " + labelAgent + ": " + f.Agent + "\n")
	}
	fmt.Fprintf(&b, "spec:\n  file: %s\n  order: %d\n  content: |\n", f.File(), f.Order)
	b.WriteString(indent(promptIndent, f.Text))
	return b.String()
}
