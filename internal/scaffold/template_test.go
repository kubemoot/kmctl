package scaffold

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/kubemoot/kmoot/internal/manifest"
)

func coordinatorOnly(chart bool) Options { return Options{Name: "demo", Chart: chart} }

func TestTemplateName(t *testing.T) {
	for _, tc := range []struct {
		o    Options
		want string
	}{
		{Options{}, TemplateCoordinator},
		{Options{Members: 2}, TemplateKubernetesReader},
		{Options{Template: TemplateKubernetesReader}, TemplateKubernetesReader},
		{Options{Template: TemplateCoordinator}, TemplateCoordinator},
	} {
		if got := tc.o.TemplateName(); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.o, got, tc.want)
		}
	}
}

// A new crew is one coordinator, with no tool server, RBAC or fitness suite.
func TestCoordinatorCrew_IsOneCoordinatorAndNothingElse(t *testing.T) {
	p := generated(t, coordinatorOnly(false))
	agents := ofKind(p, "Agent")
	if len(agents) != 1 || agents[0].GetName() != "demo-coordinator" {
		t.Fatalf("want one coordinator, got %d agents", len(agents))
	}
	if role, _, _ := unstructured.NestedString(agents[0].Object, "spec", "discussRole"); role != "coordinator" {
		t.Errorf("role = %q", role)
	}
	if len(ofKind(p, "Crew")) != 1 || len(ofKind(p, "CrewSchedulingPolicy")) != 1 || len(ofKind(p, "PromptModule")) != 2 {
		t.Error("want one Crew, one CrewSchedulingPolicy and two prompt modules: the crew's and the coordinator's")
	}
}

func TestCoordinatorCrew_HasNoToolsRBACOrFitness(t *testing.T) {
	p := generated(t, coordinatorOnly(false))
	for _, kind := range []string{"MCPServer", "MCPGateway", "Role", "RoleBinding", "ServiceAccount", "CrewFitnessSuite"} {
		if n := len(ofKind(p, kind)); n != 0 {
			t.Errorf("a coordinator crew has %d %s", n, kind)
		}
	}
	files, err := Generate(coordinatorOnly(false))
	if err != nil {
		t.Fatal(err)
	}
	for name := range files {
		if strings.HasPrefix(name, "access/") || strings.HasPrefix(name, "fitness/") || name == "tools.yaml" {
			t.Errorf("a coordinator crew writes %s", name)
		}
	}
}

func TestCoordinatorCrew_BundleNamesItsNamespaceAndTheChartDoesNot(t *testing.T) {
	for _, o := range []Options{coordinatorOnly(false), coordinatorOnly(true)} {
		files, err := Generate(o)
		if err != nil {
			t.Fatal(err)
		}
		agents := files["agents.yaml"]
		if o.Chart {
			agents = files["templates/agents.yaml"]
			if files["Chart.yaml"] == "" || files["values.yaml"] == "" {
				t.Error("the chart lacks Chart.yaml or values.yaml")
			}
		}
		if got := strings.Contains(agents, "namespace: demo"); got == o.Chart {
			t.Errorf("chart=%v: namespace named = %v", o.Chart, got)
		}
	}
}

func TestCoordinatorCrew_ReadmeSaysItAnswersFromItsCoordinatorUntilAgentsAreAdded(t *testing.T) {
	files, err := Generate(coordinatorOnly(false))
	if err != nil {
		t.Fatal(err)
	}
	readme := files["README.md"]
	for _, want := range []string{"one coordinator and nothing else", "answers each question from its coordinator", "kubectl kmoot agent add", "--template=kubernetes-reader", "--role tooler"} {
		if !strings.Contains(readme, want) {
			t.Errorf("README lacks %q", want)
		}
	}
	for _, bad := range []string{"\u2013", "\u2014"} {
		if strings.Contains(readme, bad) {
			t.Error("README has a dash")
		}
	}
}

func TestCoordinatorCrew_RejectsMembers(t *testing.T) {
	err := Options{Name: "demo", Template: TemplateCoordinator, Members: 3}.Validate()
	if err == nil || !strings.Contains(err.Error(), "--template=kubernetes-reader") {
		t.Errorf("members on a coordinator crew: %v", err)
	}
}

// The Kubernetes-reading starter stays available behind its template.
func TestKubernetesReaderTemplate_KeepsTheStarter(t *testing.T) {
	p := generated(t, Options{Name: "demo", Template: TemplateKubernetesReader, Members: MaxMembers})
	if n := len(ofKind(p, "Agent")); n != MaxMembers+1 {
		t.Errorf("agents = %d, want %d", n, MaxMembers+1)
	}
}

func newCrewDir(t *testing.T, chart bool) string {
	t.Helper()
	dir := t.TempDir()
	if _, err := Write(Options{Name: "demo", OutputDir: dir, Chart: chart}); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "demo")
}

func TestAddAgent_WritesAnAgentAndItsPromptInADL(t *testing.T) {
	for _, role := range RoleNames() {
		dir := newCrewDir(t, false)
		paths, err := AddAgent(AgentOptions{Dir: dir, Name: "pods", Purpose: "Reads the pods and says which are unhealthy", Role: role, Category: "kubernetes"})
		if err != nil || len(paths) != 1 {
			t.Fatalf("%s: %v %v", role, paths, err)
		}
		body, _ := os.ReadFile(paths[0])
		objs := decodeFile(t, string(body))
		checkAgentObject(t, role, &objs[0])
		checkPromptObject(t, role, &objs[0], &objs[1])
	}
}

func checkAgentObject(t *testing.T, role string, agent *unstructured.Unstructured) {
	t.Helper()
	if agent.GetKind() != "Agent" || agent.GetName() != "demo-pods" || agent.GetNamespace() != "demo" {
		t.Errorf("%s: agent %s/%s", role, agent.GetNamespace(), agent.GetName())
	}
	if got, _, _ := unstructured.NestedString(agent.Object, "spec", "discussRole"); got != role {
		t.Errorf("discussRole = %q, want %q", got, role)
	}
	if agent.GetLabels()[CategoryLabel] != "kubernetes" || agent.GetLabels()["kubemoot.ai/crew"] != "demo" {
		t.Errorf("labels = %v", agent.GetLabels())
	}
}

func checkPromptObject(t *testing.T, role string, agent, module *unstructured.Unstructured) {
	t.Helper()
	content, _, _ := unstructured.NestedString(module.Object, "spec", "content")
	for _, want := range []string{"DEFINE DOMAIN pods", "DESCRIPTION Reads the pods and says which are unhealthy", "DEFINE COMPONENT " + role} {
		if !strings.Contains(content, want) {
			t.Errorf("%s: prompt lacks %q:\n%s", role, want, content)
		}
	}
	refs, _, _ := unstructured.NestedStringSlice(agent.Object, "spec", "promptRefs")
	if want := []string{"demo", "demo-pods"}; !reflect.DeepEqual(refs, want) || module.GetName() != "demo-pods" {
		t.Errorf("promptRefs = %v, module %s", refs, module.GetName())
	}
	if file, _, _ := unstructured.NestedString(module.Object, "spec", "file"); file != agentFile {
		t.Errorf("%s: spec.file = %q, want AGENT.md", role, file)
	}
	if labels := module.GetLabels(); labels[labelLayer] != "agent" || labels["kubemoot.ai/agent"] != "demo-pods" || labels["kubemoot.ai/crew"] != "demo" {
		t.Errorf("%s: module labels = %v", role, labels)
	}
	if body := promptBody(t, content); !strings.HasPrefix(body, "DEFINE DOMAIN pods") {
		t.Errorf("%s: the module's markdown must open with its frontmatter and then the ADL:\n%s", role, content)
	}
}

func decodeFile(t *testing.T, content string) []unstructured.Unstructured {
	t.Helper()
	objs, err := manifest.Decode(strings.NewReader(content))
	if err != nil {
		t.Fatalf("not valid YAML: %v\n%s", err, content)
	}
	return objs
}

func TestAddAgent_ChartAgentGoesInTemplatesWithoutANamespace(t *testing.T) {
	dir := newCrewDir(t, true)
	paths, err := AddAgent(AgentOptions{Dir: dir, Name: "writer", Purpose: "Drafts answers", Role: RoleAnalyst})
	if err != nil || len(paths) != 3 {
		t.Fatalf("%v %v", paths, err)
	}
	if filepath.Base(filepath.Dir(paths[0])) != "templates" {
		t.Errorf("written to %s", paths[0])
	}
	body, _ := os.ReadFile(paths[0])
	if strings.Contains(string(body), "namespace:") || strings.Contains(string(body), CategoryLabel) || strings.Contains(string(body), "kind: PromptModule") {
		t.Errorf("a chart agent names a namespace, a category it was not given, or holds its prompt:\n%s", body)
	}
}

// A chart's agent keeps its prompt as a markdown file the chart's promptmodules.yaml renders, and
// gets its line in prompts/order.yaml.
func TestAddAgent_ChartAgentGetsAMarkdownPromptAndAnOrder(t *testing.T) {
	dir := newCrewDir(t, true)
	if _, err := AddAgent(AgentOptions{Dir: dir, Name: "writer", Purpose: "Drafts answers", Role: RoleAnalyst}); err != nil {
		t.Fatal(err)
	}
	prompt, err := os.ReadFile(filepath.Join(dir, "prompts", "agents", "demo-writer", agentFile))
	if err != nil {
		t.Fatal(err)
	}
	if body := promptBody(t, string(prompt)); !strings.HasPrefix(body, "DEFINE DOMAIN writer") {
		t.Errorf("the prompt must be ADL under its frontmatter:\n%s", prompt)
	}
	order, _ := os.ReadFile(filepath.Join(dir, "prompts", "order.yaml"))
	if !strings.Contains(string(order), "\ndemo-writer: 30\n") || !strings.Contains(string(order), "demo-coordinator: 50") {
		t.Errorf("order.yaml must keep the crew's lines and add the agent's:\n%s", order)
	}
	if _, err := AddAgent(AgentOptions{Dir: dir, Name: "writer", Purpose: "Drafts answers", Role: RoleAnalyst}); !errors.Is(err, ErrAgentExists) {
		t.Errorf("a second agent of the same name: %v", err)
	}
	if err := os.Remove(filepath.Join(dir, "templates", "agent-writer.yaml")); err != nil {
		t.Fatal(err)
	}
	if _, err := AddAgent(AgentOptions{Dir: dir, Name: "writer", Purpose: "Drafts answers", Role: RoleAnalyst}); !errors.Is(err, ErrAgentExists) {
		t.Errorf("an agent whose prompt file exists: %v", err)
	}
}

// A crew scaffolded before prompts/order.yaml existed gets the file with the agent's line.
func TestAddAgent_CreatesOrderYAMLWhenTheCrewHasNone(t *testing.T) {
	dir := newCrewDir(t, true)
	if err := os.Remove(filepath.Join(dir, "prompts", "order.yaml")); err != nil {
		t.Fatal(err)
	}
	if _, err := AddAgent(AgentOptions{Dir: dir, Name: "writer", Purpose: "Drafts answers", Role: RoleAnalyst}); err != nil {
		t.Fatal(err)
	}
	order, _ := os.ReadFile(filepath.Join(dir, "prompts", "order.yaml"))
	if !strings.Contains(string(order), "demo-writer: 30") {
		t.Errorf("order.yaml:\n%s", order)
	}
}

func TestAddAgent_RefusesBadInput(t *testing.T) {
	dir := newCrewDir(t, false)
	good := AgentOptions{Dir: dir, Name: "pods", Purpose: "Reads pods", Role: RoleTooler}
	for name, mutate := range map[string]func(*AgentOptions){
		"coordinator":      func(o *AgentOptions) { o.Name = "coordinator" },
		"empty name":       func(o *AgentOptions) { o.Name = "" },
		"bad name":         func(o *AgentOptions) { o.Name = "Bad_Name" },
		"long name":        func(o *AgentOptions) { o.Name = strings.Repeat("a", 60) },
		"no purpose":       func(o *AgentOptions) { o.Purpose = "  " },
		"long purpose":     func(o *AgentOptions) { o.Purpose = strings.Repeat("x", maxPurpose+1) },
		"multiline":        func(o *AgentOptions) { o.Purpose = "a\nb" },
		"template":         func(o *AgentOptions) { o.Purpose = "uses {{ .Values }}" },
		"unknown role":     func(o *AgentOptions) { o.Role = "asked" },
		"empty role":       func(o *AgentOptions) { o.Role = "" },
		"coordinator role": func(o *AgentOptions) { o.Role = "coordinator" },
		"bad category":     func(o *AgentOptions) { o.Category = "two words" },
		"not a crew dir":   func(o *AgentOptions) { o.Dir = t.TempDir() },
	} {
		o := good
		mutate(&o)
		if _, err := AddAgent(o); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestAddAgent_RefusesToOverwriteOrDuplicate(t *testing.T) {
	dir := newCrewDir(t, false)
	o := AgentOptions{Dir: dir, Name: "pods", Purpose: "Reads pods", Role: RoleTooler}
	if _, err := AddAgent(o); err != nil {
		t.Fatal(err)
	}
	if _, err := AddAgent(o); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("a second agent of the same name: %v", err)
	}
}

func TestAddAgent_LongCrewNamePlusAgentNameIsRefused(t *testing.T) {
	dir := t.TempDir()
	long := strings.Repeat("c", 30)
	if _, err := Write(Options{Name: long, OutputDir: dir}); err != nil {
		t.Fatal(err)
	}
	_, err := AddAgent(AgentOptions{Dir: filepath.Join(dir, long), Name: strings.Repeat("a", 30), Purpose: "p", Role: RoleTooler})
	if err == nil || !strings.Contains(err.Error(), "full name") {
		t.Errorf("a name over the limit: %v", err)
	}
}

func TestRoles_AreTheDocumentedOnes(t *testing.T) {
	if got := strings.Join(RoleNames(), ","); got != "tooler,analyst,researcher" {
		t.Errorf("roles = %s", got)
	}
	for _, r := range Roles() {
		if r.Explain == "" {
			t.Errorf("role %s has no explanation", r.Name)
		}
	}
}

// No crew ships the discussion modules the archetype and the base layer carry, and no agent prompt has the
// -system suffix: a crew holds its own CREW.md and one AGENT.md per agent, as PromptModules with spec.file
// and layer labels.
func TestScaffolds_ShipOnlyTheCrewsOwnPrompts(t *testing.T) {
	for name, o := range map[string]Options{"coordinator": coordinatorOnly(false), "starter": {Name: "demo", Template: TemplateKubernetesReader, Members: 2}} {
		modules := ofKind(generated(t, o), "PromptModule")
		checkNoRetiredModules(t, name, modules)
		crew := named(modules, "demo")
		if crew == nil || str(crew, "spec", "file") != crewFile || crew.GetLabels()[labelLayer] != "crew" {
			t.Errorf("%s: the crew's module must be demo, from CREW.md, in the crew layer", name)
		}
		coord := named(modules, "demo-coordinator")
		if coord == nil || str(coord, "spec", "file") != agentFile || coord.GetLabels()["kubemoot.ai/agent"] != "demo-coordinator" {
			t.Errorf("%s: the coordinator's module must be demo-coordinator, from AGENT.md, labelled with its agent", name)
		}
	}
}

// checkNoRetiredModules fails for a module with a retired name, and for one without spec.file or a layer label.
func checkNoRetiredModules(t *testing.T, scaffold string, modules []unstructured.Unstructured) {
	t.Helper()
	retired := []string{"discussion-protocol", "response-style", "advisory-prompt", "coordinator-decision-logic", "synthesis-prompt", "-system"}
	for i := range modules {
		for _, old := range retired {
			if strings.Contains(modules[i].GetName(), old) {
				t.Errorf("%s: module %q has the retired name %q", scaffold, modules[i].GetName(), old)
			}
		}
		if str(&modules[i], "spec", "file") == "" || modules[i].GetLabels()[labelLayer] == "" {
			t.Errorf("%s: module %q has no spec.file or no layer label", scaffold, modules[i].GetName())
		}
	}
}

// A chart keeps the prompts as markdown files under prompts/, with an order for each module, and its
// promptmodules.yaml renders them; the same names as the bundle's modules.
func TestChart_PromptTreeMirrorsTheReferenceCrews(t *testing.T) {
	_, chart := flatAndChart(t, 2)
	for _, path := range []string{"prompts/crew/CREW.md", "prompts/agents/demo-coordinator/AGENT.md", "prompts/agents/demo-workloads/AGENT.md", "prompts/agents/demo-events/AGENT.md", "prompts/order.yaml", chartPromptModulesFile, "templates/_helpers.tpl"} {
		if chart[path] == "" {
			t.Errorf("the chart lacks %s", path)
		}
	}
	for _, line := range []string{"demo: 10", "demo-workloads: 30", "demo-events: 30", "demo-coordinator: 50"} {
		if !strings.Contains(chart["prompts/order.yaml"], "\n"+line+"\n") {
			t.Errorf("prompts/order.yaml lacks %q:\n%s", line, chart["prompts/order.yaml"])
		}
	}
	for _, want := range []string{"spec:\n  file:", "kubemoot.ai/layer: {{ .layer }}", "kubemoot.ai/agent: {{ .agent }}", "tpl (.root.Files.Get .path)"} {
		if !strings.Contains(chart[chartPromptModulesFile], want) {
			t.Errorf("templates/promptmodules.yaml lacks %q", want)
		}
	}
	for _, name := range []string{"prompts/crew/CREW.md", "prompts/agents/demo-coordinator/AGENT.md"} {
		if !strings.HasPrefix(chart[name], "---\nname: demo") {
			t.Errorf("%s must open with its frontmatter:\n%s", name, chart[name])
		}
	}
}

func TestAddAgent_RefusesAnExistingNameWhateverTheYAMLLooksLike(t *testing.T) {
	object := "apiVersion: kubemoot.ai/v1alpha1\nkind: Agent\nmetadata:\n  name: %s\n"
	cases := map[string]struct{ file, body string }{
		"plain":      {"extra.yaml", fmt.Sprintf(object, "demo-pods")},
		"quoted":     {"extra.yaml", fmt.Sprintf(object, `"demo-pods"`)},
		"single":     {"extra.yaml", fmt.Sprintf(object, "'demo-pods'")},
		"crlf":       {"extra.yaml", strings.ReplaceAll(fmt.Sprintf(object, "demo-pods"), "\n", "\r\n")},
		"subdir":     {"more/extra.yml", fmt.Sprintf(object, "demo-pods")},
		"after sep":  {"extra.yaml", "# first\n---\n" + fmt.Sprintf(object, "demo-pods")},
		"the module": {"extra.yaml", "kind: PromptModule\nmetadata:\n  name: demo-pods\n"},
	}
	for name, c := range cases {
		dir := newCrewDir(t, false)
		full := filepath.Join(dir, c.file)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c.body), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := AddAgent(AgentOptions{Dir: dir, Name: "pods", Purpose: "Reads pods", Role: RoleTooler})
		if !errors.Is(err, ErrAgentExists) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAddAgent_IgnoresANameInAComment(t *testing.T) {
	dir := newCrewDir(t, false)
	note := "# the old agent was name: demo-pods\n# metadata:\n#   name: demo-pods\nkind: ConfigMap\nmetadata:\n  name: other\n"
	if err := os.WriteFile(filepath.Join(dir, "note.yaml"), []byte(note), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := AddAgent(AgentOptions{Dir: dir, Name: "pods", Purpose: "Reads pods", Role: RoleTooler}); err != nil {
		t.Errorf("a comment is not an object: %v", err)
	}
}

func TestAddAgent_RefusesABundleCrewWithoutAValidNamespace(t *testing.T) {
	for _, ns := range []string{"", "Bad_NS", strings.Repeat("a", 64)} {
		dir := t.TempDir()
		crew := "kind: Crew\nmetadata:\n  name: demo\n"
		if ns != "" {
			crew += "  namespace: " + ns + "\n"
		}
		if err := os.WriteFile(filepath.Join(dir, "crew.yaml"), []byte(crew), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := AddAgent(AgentOptions{Dir: dir, Name: "pods", Purpose: "Reads pods", Role: RoleTooler})
		if !errors.Is(err, ErrNotACrew) || !strings.Contains(err.Error(), "namespace") {
			t.Errorf("namespace %q: %v", ns, err)
		}
	}
}

// Two crews fit in one namespace: no two objects of two scaffolded crews, or of a crew and the agents
// added to it, share a kind and name, for each archetype as a bundle and as a chart.
func TestTwoCrews_ShareNoKindAndName(t *testing.T) {
	for _, chart := range []bool{false, true} {
		for _, arch := range []Options{{Template: TemplateCoordinator}, {Template: TemplateKubernetesReader, Members: 2}} {
			seen := map[objectID]string{}
			for _, crew := range []string{"alpha", "beta"} {
				o := arch
				o.Name, o.Chart = crew, chart
				recordObjects(t, o, seen)
			}
		}
	}
}

// recordObjects generates the crew and records every object it holds in seen, failing for one that another crew holds.
func recordObjects(t *testing.T, o Options, seen map[objectID]string) {
	t.Helper()
	files, err := Generate(o)
	if err != nil {
		t.Fatal(err)
	}
	for file, content := range files {
		for _, id := range objectsIn(content) {
			if other, dup := seen[id]; dup {
				t.Errorf("chart=%v %s: %s %q is in %s and in %s/%s", o.Chart, o.Template, id.kind, id.name, other, o.Name, file)
			}
			seen[id] = o.Name + "/" + file
		}
	}
}

// An agent added to a crew references that crew's shared modules, so two crews with an agent of the
// same name do not collide either.
func TestAddAgent_TwoCrewsWithTheSameAgentNameDoNotCollide(t *testing.T) {
	seen := map[objectID]bool{}
	for _, crew := range []string{"alpha", "beta"} {
		dir := t.TempDir()
		if _, err := Write(Options{Name: crew, OutputDir: dir}); err != nil {
			t.Fatal(err)
		}
		paths, err := AddAgent(AgentOptions{Dir: filepath.Join(dir, crew), Name: "pods", Purpose: "Reads pods", Role: RoleTooler})
		if err != nil {
			t.Fatal(err)
		}
		body, _ := os.ReadFile(paths[0])
		for _, id := range objectsIn(string(body)) {
			if seen[id] {
				t.Errorf("%s %q is written for both crews", id.kind, id.name)
			}
			seen[id] = true
		}
	}
}

// The Crew names its CrewArchetype as a reference map, panel unless --archetype says another, in every
// form of every template.
func TestCrew_NamesItsArchetypeAsAReferenceMap(t *testing.T) {
	for _, tc := range []struct{ archetype, want string }{{"", "panel"}, {"panel", "panel"}, {"my-panel.v2", "my-panel.v2"}} {
		for _, o := range []Options{coordinatorOnly(false), coordinatorOnly(true), {Name: "demo", Members: 1}, {Name: "demo", Members: 1, Chart: true}} {
			o.Archetype = tc.archetype
			files, err := Generate(o)
			if err != nil {
				t.Fatalf("%+v: %v", o, err)
			}
			crew := files["crew.yaml"] + files["templates/crew.yaml"]
			want := "spec:\n  # How the crew's agents take part in a discussion: the CrewArchetype that holds those rules, so\n" +
				"  # the crew writes only what is its own. List them with: kubectl kmoot archetype list\n  archetype:\n    name: " + tc.want + "\n"
			if !strings.Contains(crew, want) {
				t.Errorf("template %s chart=%v archetype %q: the Crew must name archetype %s as a map:\n%s", o.TemplateName(), o.Chart, tc.archetype, tc.want, crew)
			}
		}
	}
}

// The Moot names its MootArchetype, commons.
func TestMoot_NamesItsArchetype(t *testing.T) {
	moot, err := GenerateMoot(coordinatorOnly(false))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(moot, "  archetype:\n    name: commons\n") {
		t.Errorf("the Moot must name the MootArchetype commons:\n%s", moot)
	}
}

// archetypeRef was removed from CrewSchedulingPolicy, and the strict API server rejects it: no file of any
// scaffold names it, nor the retired consensus-3 archetype.
func TestScaffolds_NameNoArchetypeRef(t *testing.T) {
	for _, o := range []Options{coordinatorOnly(false), coordinatorOnly(true), {Name: "demo", Members: MaxMembers}, {Name: "demo", Members: MaxMembers, Chart: true}} {
		files, err := Generate(o)
		if err != nil {
			t.Fatal(err)
		}
		for name, content := range files {
			if strings.Contains(content, "archetypeRef") || strings.Contains(content, "consent-3") {
				t.Errorf("template %s chart=%v: %s names archetypeRef or consent-3", o.TemplateName(), o.Chart, name)
			}
		}
	}
}

// The Crew names its CrewSchedulingPolicy by the policy's own name; the policy names no crew.
func TestScaffolds_CrewNamesItsPolicy(t *testing.T) {
	p := generated(t, coordinatorOnly(false))
	crews, policies := ofKind(p, "Crew"), ofKind(p, "CrewSchedulingPolicy")
	if len(crews) != 1 || len(policies) != 1 {
		t.Fatalf("want one Crew and one CrewSchedulingPolicy, got %d and %d", len(crews), len(policies))
	}
	ref, _, _ := unstructured.NestedString(crews[0].Object, "spec", "schedulingPolicyRef")
	if want := crews[0].GetName() + "-scheduling"; ref != want || ref != policies[0].GetName() {
		t.Errorf("schedulingPolicyRef = %q, want %q and the policy's name %q", ref, want, policies[0].GetName())
	}
	if _, found, _ := unstructured.NestedString(policies[0].Object, "spec", "crewRef"); found {
		t.Error("the policy still names a crewRef")
	}
}

func TestCheckArchetype(t *testing.T) {
	for _, ok := range []string{"panel", "a", "p1", "a-b", "a.b", "a-b.c-d", strings.Repeat("a", 253)} {
		if err := CheckArchetype(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "Panel", "-a", "a-", "a_b", "a b", "a..b", ".a", "a.", "kubernetes-reader\n", strings.Repeat("a", 254)} {
		if err := CheckArchetype(bad); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
}

func TestArchetypeOrDefault(t *testing.T) {
	if got := (Options{}).ArchetypeOrDefault(); got != DefaultArchetype || DefaultArchetype != "panel" {
		t.Errorf("default = %q", got)
	}
	if got := (Options{Archetype: "x"}).ArchetypeOrDefault(); got != "x" {
		t.Errorf("explicit = %q", got)
	}
}

// A bad archetype is refused by Validate, naming the flag that picks the shape instead.
func TestValidate_RefusesABadArchetype(t *testing.T) {
	err := Options{Name: "demo", Archetype: "kubernetes_reader"}.Validate()
	if err == nil || !strings.Contains(err.Error(), "DNS-1123") || !strings.Contains(err.Error(), "--template") {
		t.Errorf("a bad archetype: %v", err)
	}
}

// --archetype no longer picks the shape: a template's name is refused and points at --template.
func TestValidate_RefusesATemplateNameAsAnArchetype(t *testing.T) {
	for _, name := range Templates {
		err := Options{Name: "demo", Archetype: name}.Validate()
		if err == nil || !strings.Contains(err.Error(), "--template="+name) {
			t.Errorf("archetype %q: %v", name, err)
		}
	}
}

// A chart renders every markdown file under prompts/crew/ as its own module: a file other than CREW.md
// takes its name without .md, so a second file does not collide with the crew's module.
func TestChart_PromptNameHasABranchForAnyOtherFile(t *testing.T) {
	_, chart := flatAndChart(t, 1)
	tpl := chart[chartPromptModulesFile]
	for _, want := range []string{`{{- $base := base .path -}}`, `{{- else if eq $base "AGENT.md" -}}`, `{{- trimSuffix ".md" $base -}}`} {
		if !strings.Contains(tpl, want) {
			t.Errorf("the promptName define lacks %q", want)
		}
	}
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm is not on PATH")
	}
	root := chartWithSecondCrewFile(t)
	objs := decodeFile(t, helmTemplate(t, helm, root, nil))
	modules := map[string]string{}
	for i := range objs {
		if objs[i].GetKind() == "PromptModule" {
			modules[objs[i].GetName()] = str(&objs[i], "spec", "file")
		}
	}
	if modules["demo"] != crewFile || modules["style"] != "style.md" || modules["demo-coordinator"] != agentFile || len(modules) != 3 {
		t.Errorf("modules by name and file = %v", modules)
	}
}

// chartWithSecondCrewFile is a scaffolded chart with prompts/crew/style.md beside CREW.md, and its order.
func chartWithSecondCrewFile(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if _, err := Write(Options{Name: "demo", Chart: true, OutputDir: dir}); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "demo")
	style := "---\nname: style\ndescription: \"Style\"\nuse: system\n---\n\nALWAYS be brief\n"
	if err := os.WriteFile(filepath.Join(root, "prompts", "crew", "style.md"), []byte(style), 0o644); err != nil {
		t.Fatal(err)
	}
	order, err := os.ReadFile(filepath.Join(root, "prompts", "order.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "prompts", "order.yaml"), append(order, "style: 20\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}
