package scaffold

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/yaml"

	"github.com/kubemoot/kmoot/internal/resource"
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
// ignores it. kubectl kmoot agent list and crew describe read it through the same constant.
const CategoryLabel = resource.CategoryLabel

// The errors a caller tells apart: what interactive mode asks for, and what is the person's input
// as against the state of the crew's files.
var (
	// ErrPurposeMissing is returned when no purpose was given; interactive mode asks for it.
	ErrPurposeMissing = errors.New("--purpose is required: say in plain words what the agent is for")
	// ErrRoleMissing is returned when no role was given; interactive mode asks for it.
	ErrRoleMissing = fmt.Errorf("--role is required: choose one of %s", strings.Join(RoleNames(), ", "))
	// ErrFullNameTooLong is returned when the crew's name and the agent's together are too long.
	ErrFullNameTooLong = errors.New("the agent's full name is too long")
	// ErrNotACrew is returned when the directory holds no crew kubectl kmoot crew init wrote.
	ErrNotACrew = errors.New("not a crew directory")
	// ErrAgentExists is returned when the crew already has an object of that name.
	ErrAgentExists = errors.New("the agent already exists")
)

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
	if o.Role == "" {
		return ErrRoleMissing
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
		return ErrPurposeMissing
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

// AddAgent writes the files of one more agent into a crew's directory: an Agent in agent-NAME.yaml
// (templates/agent-NAME.yaml in a chart) and its prompt as markdown. A chart gets
// prompts/agents/<agent>/AGENT.md and an entry in prompts/order.yaml, which its
// templates/promptmodules.yaml renders; a bundle gets the PromptModule, text inline, in the same file
// as the Agent. It changes no cluster and refuses to overwrite an agent that is already there. It
// returns the written paths, the Agent's first.
func AddAgent(o AgentOptions) ([]string, error) {
	if err := o.Validate(); err != nil {
		return nil, err
	}
	crew, err := readCrewDir(o.Dir)
	if err != nil {
		return nil, err
	}
	full := crew.Name + "-" + o.Name
	if len(full) > maxAgentName {
		return nil, fmt.Errorf("%w: %q (the crew's name, a hyphen and the agent's) is %d characters, over the %d a name may have; choose a shorter agent name", ErrFullNameTooLong, full, len(full), maxAgentName)
	}
	dir := o.Dir
	if crew.Chart {
		dir = filepath.Join(o.Dir, "templates")
	}
	path := filepath.Join(dir, "agent-"+o.Name+".yaml")
	if err := refuseExisting(o.Dir, path, full, crew.Chart); err != nil {
		return nil, err
	}
	if !crew.Chart {
		return []string{path}, os.WriteFile(path, []byte(renderAgent(o, crew, full)), 0o644)
	}
	return addChartAgent(o, crew, full, path)
}

// addChartAgent writes a chart's Agent, its AGENT.md and its line of prompts/order.yaml.
func addChartAgent(o AgentOptions, crew crewDir, full, agentPath string) ([]string, error) {
	prompt := agentPromptFile(o, full)
	promptPath := filepath.Join(o.Dir, filepath.FromSlash(prompt.Path()))
	// refuseExisting checked that the agent's prompt directory does not exist, so the RemoveAll calls
	// below remove only what this call made.
	if err := os.MkdirAll(filepath.Dir(promptPath), 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(promptPath, []byte(prompt.Text), 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(agentPath, []byte(renderAgent(o, crew, full)), 0o644); err != nil {
		_ = os.RemoveAll(filepath.Dir(promptPath))
		return nil, err
	}
	orderPath := filepath.Join(o.Dir, filepath.FromSlash(orderFile))
	if err := appendOrder(orderPath, full, orderAgent); err != nil {
		_ = os.RemoveAll(filepath.Dir(promptPath))
		_ = os.Remove(agentPath)
		return nil, err
	}
	return []string{agentPath, promptPath, orderPath}, nil
}

// appendOrder adds the module's line to prompts/order.yaml, which it creates when the crew has none.
func appendOrder(orderPath, module string, order int) error {
	body, err := os.ReadFile(orderPath)
	if errors.Is(err, fs.ErrNotExist) {
		body = []byte(orderHeader)
	} else if err != nil {
		return err
	}
	text := string(body)
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	if err := os.MkdirAll(filepath.Dir(orderPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(orderPath, []byte(fmt.Sprintf("%s%s: %d\n", text, module, order)), 0o644)
}

// agentPromptFile is the prompt of an added agent, built from its purpose.
func agentPromptFile(o AgentOptions, full string) promptFile {
	purpose := strings.TrimSpace(o.Purpose)
	return promptFile{Layer: layerAgent, Agent: full, Name: full, Order: orderAgent,
		Text: markdownPrompt(full, purpose, systemPrompt(o.Name, o.Role, purpose))}
}

// refuseExisting fails when the agent's file exists or any file of the crew already holds an Agent
// of that name or the PromptModule the agent adds. It parses every YAML document under the crew's
// directory, in any subdirectory, and compares kind and name, so quoting, line endings and a
// comment that mentions the name make no difference.
func refuseExisting(root, path, full string, chart bool) error {
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%w: file %q already exists; choose another agent name or remove it", ErrAgentExists, path)
	}
	if chart {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(agentPromptPath(full)))); err == nil {
			return fmt.Errorf("%w: the crew already has the prompt %s; choose another agent name", ErrAgentExists, agentPromptPath(full))
		}
	}
	return refuseTakenObject(root, map[objectID]bool{{"Agent", full}: true, {"PromptModule", full}: true})
}

// refuseTakenObject walks the crew's YAML and fails for an object whose identity is in taken.
func refuseTakenObject(root string, taken map[objectID]bool) error {
	var clash error
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && p != root && strings.HasPrefix(d.Name(), "."):
			return filepath.SkipDir
		case d.IsDir() || !isYAML(p):
			return nil
		}
		id, found, err := firstTaken(p, taken)
		if found {
			clash = fmt.Errorf("%w: the crew already has the %s %q (in %s); choose another agent name", ErrAgentExists, id.kind, id.name, p)
			return filepath.SkipAll
		}
		return err
	})
	if err != nil {
		return err
	}
	return clash
}

// firstTaken reads a file and returns the first object in it whose identity is in taken.
func firstTaken(path string, taken map[objectID]bool) (objectID, bool, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return objectID{}, false, err
	}
	for _, id := range objectsIn(string(body)) {
		if taken[id] {
			return id, true, nil
		}
	}
	return objectID{}, false, nil
}

func isYAML(path string) bool {
	ext := filepath.Ext(path)
	return ext == ".yaml" || ext == ".yml"
}

// objectID is the identity of a Kubernetes object within a crew: its kind and name.
type objectID struct{ kind, name string }

var (
	documentBreak = regexp.MustCompile(`(?m)^---[ \t]*$`)
	// helmActionLine is a line that holds only a Helm action, such as {{- if .Values.x }}; a chart's
	// templates carry them between the fields, and they are not YAML.
	helmActionLine = regexp.MustCompile(`(?m)^[ \t]*\{\{.*\}\}[ \t]*$\n?`)
)

// objectsIn is the kind and name of each object in a file's YAML documents. A document that is not
// YAML once a chart's action lines are taken out is skipped: it cannot name an object.
func objectsIn(content string) []objectID {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	var ids []objectID
	for _, doc := range documentBreak.Split(content, -1) {
		var obj struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
		}
		if yaml.Unmarshal([]byte(helmActionLine.ReplaceAllString(doc, "")), &obj) == nil && obj.Kind != "" && obj.Metadata.Name != "" {
			ids = append(ids, objectID{obj.Kind, obj.Metadata.Name})
		}
	}
	return ids
}

// readCrewDir finds the crew's name, and the namespace of a bundle, in the files crew init wrote.
func readCrewDir(dir string) (crewDir, error) {
	if body, err := os.ReadFile(filepath.Join(dir, "Chart.yaml")); err == nil {
		return crewFromChart(body, dir)
	}
	body, err := os.ReadFile(filepath.Join(dir, "crew.yaml"))
	if err != nil {
		return crewDir{}, fmt.Errorf("%w: %q holds no crew (no crew.yaml or Chart.yaml): point --crew at a directory kubectl kmoot crew init wrote", ErrNotACrew, dir)
	}
	first, _, _ := strings.Cut(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n---")
	var crew struct {
		Kind     string `json:"kind"`
		Metadata struct {
			Name      string `json:"name"`
			Namespace string `json:"namespace"`
		} `json:"metadata"`
	}
	if err := yaml.Unmarshal([]byte(first), &crew); err != nil || crew.Kind != "Crew" || crew.Metadata.Name == "" {
		return crewDir{}, fmt.Errorf("%w: %s/crew.yaml does not start with a Crew: point --crew at a directory kubectl kmoot crew init wrote", ErrNotACrew, dir)
	}
	if ns := crew.Metadata.Namespace; ns == "" || len(ns) > 63 || !dnsLabel.MatchString(ns) {
		return crewDir{}, fmt.Errorf("%w: the Crew in %s/crew.yaml names no valid namespace (got %q), and every manifest of a bundle names its namespace; scaffold the crew again with kubectl kmoot crew init, or set metadata.namespace to a DNS label", ErrNotACrew, dir, ns)
	}
	return crewDir{Name: crew.Metadata.Name, Namespace: crew.Metadata.Namespace}, nil
}

func crewFromChart(body []byte, dir string) (crewDir, error) {
	var chart struct {
		Name string `json:"name"`
	}
	if err := yaml.Unmarshal(body, &chart); err != nil || chart.Name == "" {
		return crewDir{}, fmt.Errorf("%w: %s/Chart.yaml names no chart: point --crew at a directory kubectl kmoot crew init wrote", ErrNotACrew, dir)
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
	b.WriteString("  promptRefs: [" + crew.Name + ", " + full + "]\n")
	b.WriteString("  temperature: \"" + spec.temperature + "\"\n  maxTokens: 4096\n")
	b.WriteString("  deployment:\n    replicas: 1\n    port: 8080\n")
	if o.Role == RoleTooler {
		b.WriteString(toolerNote)
	}
	if !crew.Chart {
		b.WriteString("---\n" + promptModuleYAML(crew.Name, crew.Namespace, agentPromptFile(o, full)))
	}
	return b.String()
}

// toolerNote reminds the person that a tooler calls tools it is given.
const toolerNote = `  # A tooler calls tools from an MCP server. Add an MCPServer to the crew, then list the tools
  # this agent may call here:
  #   enabledTools: [tool_name, ...]
`

// systemPrompt is the agent's prompt in ADL, from its purpose, in the pattern of the starter crew's
// agents: a DOMAIN, a DESCRIPTION, and a contribute component of WHEN/THEN rules.
func systemPrompt(name, role, purpose string) string {
	head := "DEFINE DOMAIN " + name + "\nDESCRIPTION " + purpose + "\n\nDEFINE COMPONENT " + role + "\n"
	return head + strings.Join(roleRules(role, purpose), "\n")
}

// roleRules are what the role adds to the shared contribute rules (discussion-protocol), in the
// agent's own module: how a tooler, an analyst or a researcher treats the question its purpose names.
func roleRules(role, purpose string) []string {
	switch role {
	case RoleAnalyst:
		return []string{
			"WHEN the findings of the other agents touch your purpose (" + purpose + ") THEN reason over them and state the conclusion they support",
			"WHEN two findings contradict each other THEN name both and say which one the tool output supports",
			"WHEN the findings are not enough to answer THEN say exactly what is missing",
			"NEVER add a resource, number, or status of your own",
		}
	case RoleResearcher:
		return []string{
			"WHEN the question touches your purpose (" + purpose + ") THEN add background that helps the answer, and say it is background",
			"ALWAYS say where the background comes from",
			"NEVER present background as a finding that settles the question",
		}
	}
	return []string{
		"WHEN you have no tool for the question THEN say so plainly; NEVER answer from memory as if a tool returned it",
		"NEVER report anything the tools did not return",
	}
}
