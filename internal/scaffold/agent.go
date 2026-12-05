package scaffold

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/yaml"

	"github.com/kubemoot/kmctl/internal/resource"
)

// The discussion roles an added agent can play, as Kubemoot defines them (spec.discussRole). The
// coordinator is never added this way: a crew has exactly one, and crew init writes it.
const (
	RoleTooler     = "tooler"
	RoleAnalyst    = "analyst"
	RoleResearcher = "researcher"
)

// RoleInfo is a role and what it means, in the plain words of Kubemoot's reference for
// spec.discussRole and "Agent roles".
type RoleInfo struct {
	Name    string
	Explain string
}

// Roles lists the roles in the order they are offered.
func Roles() []RoleInfo {
	return []RoleInfo{
		{RoleTooler, "calls tools and reports what they return"},
		{RoleAnalyst, "reasons over what the others found; it holds no live tools"},
		{RoleResearcher, "adds background to the answer, such as a web search, without gating it: the crew does not wait on it to settle"},
	}
}

// RoleNames are the values --role takes.
func RoleNames() []string {
	roles := Roles()
	names := make([]string, len(roles))
	for i, r := range roles {
		names[i] = r.Name
	}
	return names
}

// CategoryLabel is the label that holds an agent's category: a word people choose and read. Kubemoot
// ignores it. kmctl agent list and crew describe read it through the same constant.
const CategoryLabel = resource.CategoryLabel

// maxAgentName is the longest Agent name: Kubernetes names the agent's pods, services and gateway
// objects from it with suffixes, inside the 63 characters a label allows.
const maxAgentName = 52

// maxPurpose bounds the purpose, which becomes the agent's description and one line of its prompt.
const maxPurpose = 300

// AgentOptions is the input of AddAgent.
type AgentOptions struct {
	Dir      string // the crew's directory, as crew init wrote it
	Name     string // the agent's name within the crew; the Agent is <crew>-<Name>
	Purpose  string // what the agent is for, in plain words
	Role     string // RoleTooler, RoleAnalyst or RoleResearcher
	Category string // a free-form word for people; "" for none
}

// crewDir is what AddAgent reads from a crew's directory.
type crewDir struct {
	Name      string
	Namespace string // the bundle's namespace; "" in a chart
	Chart     bool
}

// Validate checks the options that need no files.
func (o AgentOptions) Validate() error {
	if o.Name == "coordinator" {
		return fmt.Errorf("a crew has exactly one coordinator, and crew init wrote it: choose another name for the agent")
	}
	if err := checkAgentName(o.Name); err != nil {
		return err
	}
	if err := checkPurpose(o.Purpose); err != nil {
		return err
	}
	if !contains(RoleNames(), o.Role) {
		return fmt.Errorf("unknown role %q: choose one of %s", o.Role, strings.Join(RoleNames(), ", "))
	}
	return checkCategory(o.Category)
}

func contains(items []string, want string) bool {
	for _, s := range items {
		if s == want {
			return true
		}
	}
	return false
}

func checkAgentName(name string) error {
	if name == "" || len(name) > maxAgentName || !dnsLabel.MatchString(name) {
		return fmt.Errorf("the agent name %q must be a DNS label: lowercase letters, digits and hyphens, starting and ending with a letter or digit, at most %d characters", name, maxAgentName)
	}
	return nil
}

func checkPurpose(purpose string) error {
	text := strings.TrimSpace(purpose)
	switch {
	case text == "":
		return fmt.Errorf("--purpose is required: say in plain words what the agent is for")
	case len(text) > maxPurpose:
		return fmt.Errorf("--purpose is %d characters; keep it to %d, one or two sentences", len(text), maxPurpose)
	case strings.ContainsAny(text, "\n\r\t"):
		return fmt.Errorf("--purpose must be one line of text")
	case strings.Contains(text, "{{") || strings.Contains(text, "}}"):
		return fmt.Errorf("--purpose cannot contain {{ or }}: a Helm chart would read them as a template")
	}
	return nil
}

func checkCategory(category string) error {
	if category == "" {
		return nil
	}
	if errs := validation.IsValidLabelValue(category); len(errs) > 0 {
		return fmt.Errorf("--category %q is a label value: letters, digits, '-', '_' and '.', starting and ending with a letter or digit, at most 63 characters (%s)", category, strings.Join(errs, "; "))
	}
	return nil
}

// AddAgent writes the files of one more agent into a crew's directory: an Agent and its system
// PromptModule, in agent-NAME.yaml (templates/agent-NAME.yaml in a chart). It changes no cluster and
// refuses to overwrite an agent that is already there. It returns the written path.
func AddAgent(o AgentOptions) (string, error) {
	if err := o.Validate(); err != nil {
		return "", err
	}
	crew, err := readCrewDir(o.Dir)
	if err != nil {
		return "", err
	}
	full := crew.Name + "-" + o.Name
	if len(full) > maxAgentName {
		return "", fmt.Errorf("the agent's full name %q (the crew's name, a hyphen and the agent's) is %d characters, over the %d a name may have; choose a shorter agent name", full, len(full), maxAgentName)
	}
	dir := o.Dir
	if crew.Chart {
		dir = filepath.Join(o.Dir, "templates")
	}
	path := filepath.Join(dir, "agent-"+o.Name+".yaml")
	if err := refuseExisting(dir, path, full); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(renderAgent(o, crew, full)), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// refuseExisting fails when the agent's file exists or another file of the crew already names it.
func refuseExisting(dir, path, full string) error {
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("file %q already exists; choose another agent name or remove it", path)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	needle := "name: " + full + "\n"
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		body, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err == nil && strings.Contains(string(body), needle) {
			return fmt.Errorf("the crew already has an object named %q (in %s); choose another agent name", full, e.Name())
		}
	}
	return nil
}

// readCrewDir finds the crew's name, and the namespace of a bundle, in the files crew init wrote.
func readCrewDir(dir string) (crewDir, error) {
	if body, err := os.ReadFile(filepath.Join(dir, "Chart.yaml")); err == nil {
		return crewFromChart(body, dir)
	}
	body, err := os.ReadFile(filepath.Join(dir, "crew.yaml"))
	if err != nil {
		return crewDir{}, fmt.Errorf("%q holds no crew (no crew.yaml or Chart.yaml): point --crew at a directory kmctl crew init wrote", dir)
	}
	first, _, _ := strings.Cut(string(body), "\n---")
	var crew struct {
		Kind     string `json:"kind"`
		Metadata struct {
			Name      string `json:"name"`
			Namespace string `json:"namespace"`
		} `json:"metadata"`
	}
	if err := yaml.Unmarshal([]byte(first), &crew); err != nil || crew.Kind != "Crew" || crew.Metadata.Name == "" {
		return crewDir{}, fmt.Errorf("%s/crew.yaml does not start with a Crew: point --crew at a directory kmctl crew init wrote", dir)
	}
	return crewDir{Name: crew.Metadata.Name, Namespace: crew.Metadata.Namespace}, nil
}

func crewFromChart(body []byte, dir string) (crewDir, error) {
	var chart struct {
		Name string `json:"name"`
	}
	if err := yaml.Unmarshal(body, &chart); err != nil || chart.Name == "" {
		return crewDir{}, fmt.Errorf("%s/Chart.yaml names no chart: point --crew at a directory kmctl crew init wrote", dir)
	}
	return crewDir{Name: chart.Name, Chart: true}, nil
}

// agentCapabilities, temperature and workspace access by role, as the starter crew declares them.
var roleSpec = map[string]struct {
	capabilities string
	temperature  string
	workspace    string
}{
	RoleTooler:     {"[tool-calling]", "0.3", accessTooler},
	RoleAnalyst:    {"[reasoning]", "0.2", accessAnalyst},
	RoleResearcher: {"[tool-calling]", "0.3", ""},
}

func renderAgent(o AgentOptions, crew crewDir, full string) string {
	spec := roleSpec[o.Role]
	purpose := strings.TrimSpace(o.Purpose)
	var b strings.Builder
	meta := func(name string) {
		b.WriteString("metadata:\n  name: " + name + "\n")
		if !crew.Chart {
			b.WriteString("  namespace: " + crew.Namespace + "\n")
		}
	}
	b.WriteString("apiVersion: kubemoot.ai/v1alpha1\nkind: Agent\n")
	meta(full)
	b.WriteString("  labels:\n    kubemoot.ai/crew: " + crew.Name + "\n    kubemoot.ai/role: " + o.Role + "\n")
	if o.Category != "" {
		b.WriteString("    " + CategoryLabel + ": " + strconv.Quote(o.Category) + "\n")
	}
	b.WriteString("spec:\n  type: chat\n")
	b.WriteString("  description: " + strconv.Quote(purpose) + "\n")
	b.WriteString("  triageSummary: " + strconv.Quote(purpose) + "\n")
	b.WriteString("  discussRole: " + o.Role + "\n")
	if spec.workspace != "" {
		b.WriteString("  workspace:\n    access: " + spec.workspace + "\n")
	}
	b.WriteString("  capabilities: " + spec.capabilities + "\n")
	b.WriteString("  discussChannels: [general]\n")
	if o.Role == RoleResearcher {
		b.WriteString("  discussKeywords: [\"*\"]   # a researcher takes part in every question\n")
	}
	b.WriteString("  promptRefs: [" + full + "-system]\n")
	b.WriteString("  temperature: \"" + spec.temperature + "\"\n  maxTokens: 4096\n")
	b.WriteString("  deployment:\n    replicas: 1\n    port: 8080\n")
	if o.Role == RoleTooler {
		b.WriteString(toolerNote)
	}
	b.WriteString("---\napiVersion: kubemoot.ai/v1alpha1\nkind: PromptModule\n")
	meta(full + "-system")
	b.WriteString("  labels:\n    kubemoot.ai/crew: " + crew.Name + "\nspec:\n  order: 30\n  content: |\n")
	b.WriteString(indent(promptIndent, systemPrompt(o.Name, o.Role, purpose)))
	b.WriteString("\n")
	return b.String()
}

// toolerNote reminds the person that a tooler calls tools it is given.
const toolerNote = `  # A tooler calls tools from an MCP server. Add an MCPServer to the crew, then list the tools
  # this agent may call here:
  #   enabledTools: [tool_name, ...]
`

// systemPrompt is the agent's prompt in ADL, from its purpose, in the pattern of the starter crew's
// specialists: a DOMAIN, a DESCRIPTION, and a contribute component of WHEN/THEN rules.
func systemPrompt(name, role, purpose string) string {
	head := "DEFINE DOMAIN " + name + "\nDESCRIPTION " + purpose + "\n\nDEFINE COMPONENT contribute\n"
	return head + strings.Join(roleRules(role, purpose), "\n")
}

func roleRules(role, purpose string) []string {
	touches := "WHEN the question touches your purpose (" + purpose + ") THEN "
	off := "WHEN the question does not touch your purpose THEN respond NOTHING_TO_ADD"
	switch role {
	case RoleAnalyst:
		return []string{
			touches + "reason over the findings of the other agents and state the conclusion they support",
			"WHEN two findings contradict each other THEN name both and say which one the tool output supports",
			"WHEN the findings are not enough to answer THEN say exactly what is missing",
			"NEVER add a resource, number, or status of your own",
			off,
		}
	case RoleResearcher:
		return []string{
			touches + "add background that helps the answer, and say it is background",
			"ALWAYS say where the background comes from",
			"NEVER present background as a finding that settles the question",
			off,
		}
	}
	return []string{
		touches + "call your tools first and report what they returned",
		"WHEN a tool returns an empty result THEN report \"none found\"; that is a finding",
		"WHEN a tool returns an error THEN report the error; NEVER present an error as data",
		"WHEN you have no tool for the question THEN say so plainly; NEVER answer from memory as if a tool returned it",
		"NEVER report anything the tools did not return",
		off,
	}
}
