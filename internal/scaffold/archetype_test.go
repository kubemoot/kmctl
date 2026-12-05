package scaffold

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/kubemoot/kmctl/internal/manifest"
)

func coordinatorOnly(chart bool) Options { return Options{Name: "demo", Chart: chart} }

func TestArchetypeName(t *testing.T) {
	for _, tc := range []struct {
		o    Options
		want string
	}{
		{Options{}, ArchetypeCoordinator},
		{Options{Members: 2}, ArchetypeKubernetesReader},
		{Options{Archetype: ArchetypeKubernetesReader}, ArchetypeKubernetesReader},
		{Options{Archetype: ArchetypeCoordinator}, ArchetypeCoordinator},
	} {
		if got := tc.o.ArchetypeName(); got != tc.want {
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
	if len(ofKind(p, "Crew")) != 1 || len(ofKind(p, "CrewSchedulingPolicy")) != 1 || len(ofKind(p, "PromptModule")) != 3 {
		t.Error("want one Crew, one CrewSchedulingPolicy and the coordinator's three prompt modules")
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
	for _, want := range []string{"one coordinator and nothing else", "answers each question from its coordinator", "kmctl agent add", "--archetype=kubernetes-reader", "--role tooler"} {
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
	err := Options{Name: "demo", Archetype: ArchetypeCoordinator, Members: 3}.Validate()
	if err == nil || !strings.Contains(err.Error(), "--archetype=kubernetes-reader") {
		t.Errorf("members on a coordinator crew: %v", err)
	}
}

// The Kubernetes-reading starter is unchanged behind its archetype.
func TestKubernetesReaderArchetype_KeepsTheStarter(t *testing.T) {
	p := generated(t, Options{Name: "demo", Archetype: ArchetypeKubernetesReader, Members: MaxMembers})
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
		path, err := AddAgent(AgentOptions{Dir: dir, Name: "pods", Purpose: "Reads the pods and says which are unhealthy", Role: role, Category: "kubernetes"})
		if err != nil {
			t.Fatalf("%s: %v", role, err)
		}
		body, _ := os.ReadFile(path)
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
	for _, want := range []string{"DEFINE DOMAIN pods", "DESCRIPTION Reads the pods and says which are unhealthy", "DEFINE COMPONENT contribute", "NOTHING_TO_ADD"} {
		if !strings.Contains(content, want) {
			t.Errorf("%s: prompt lacks %q:\n%s", role, want, content)
		}
	}
	refs, _, _ := unstructured.NestedStringSlice(agent.Object, "spec", "promptRefs")
	if len(refs) != 1 || refs[0] != module.GetName() {
		t.Errorf("promptRefs = %v, module %s", refs, module.GetName())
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
	path, err := AddAgent(AgentOptions{Dir: dir, Name: "writer", Purpose: "Drafts answers", Role: RoleAnalyst})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(filepath.Dir(path)) != "templates" {
		t.Errorf("written to %s", path)
	}
	body, _ := os.ReadFile(path)
	if strings.Contains(string(body), "namespace:") || strings.Contains(string(body), CategoryLabel) {
		t.Errorf("a chart agent names a namespace, or a category it was not given:\n%s", body)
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
