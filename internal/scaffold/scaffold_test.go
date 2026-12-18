package scaffold

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/kubemoot/kmoot/internal/manifest"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// generated parses every YAML file a scaffold writes, keyed by its path.
func generated(t *testing.T, o Options) map[string][]unstructured.Unstructured {
	t.Helper()
	files, err := Generate(o)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	parsed := map[string][]unstructured.Unstructured{}
	for name, content := range files {
		if !strings.HasSuffix(name, ".yaml") || strings.Contains(content, "{{") {
			continue
		}
		objs, err := manifest.Decode(strings.NewReader(content))
		if err != nil {
			t.Fatalf("generated %s is not valid YAML: %v\n%s", name, err, content)
		}
		parsed[name] = objs
	}
	return parsed
}

func bundle(members int) Options {
	return Options{Name: "demo", Members: members}
}

func all(p map[string][]unstructured.Unstructured) []unstructured.Unstructured {
	var out []unstructured.Unstructured
	for _, objs := range p {
		out = append(out, objs...)
	}
	return out
}

func ofKind(p map[string][]unstructured.Unstructured, kind string) []unstructured.Unstructured {
	var out []unstructured.Unstructured
	for _, o := range all(p) {
		if o.GetKind() == kind {
			out = append(out, o)
		}
	}
	return out
}

func named(objs []unstructured.Unstructured, name string) *unstructured.Unstructured {
	for i := range objs {
		if objs[i].GetName() == name {
			return &objs[i]
		}
	}
	return nil
}

func names(objs []unstructured.Unstructured) []string {
	out := make([]string, 0, len(objs))
	for _, o := range objs {
		out = append(out, o.GetName())
	}
	return out
}

func str(o *unstructured.Unstructured, path ...string) string {
	s, _, _ := unstructured.NestedString(o.Object, path...)
	return s
}

func strs(o *unstructured.Unstructured, path ...string) []string {
	s, _, _ := unstructured.NestedStringSlice(o.Object, path...)
	return s
}

// Every size from 1 to 5 is a whole crew: the specialists in order, a prompt
// module each, one tool server and gateway, and the RBAC that lets it read.
func TestGenerate_EverySizeIsAWholeCrew(t *testing.T) {
	order := []string{"demo-coordinator", "demo-workloads", "demo-events", "demo-networking", "demo-config", "demo-reviewer"}
	for n := 1; n <= MaxMembers; n++ {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			p := generated(t, bundle(n))
			if got := names(ofKind(p, "Agent")); !slices.Equal(got, order[:n+1]) {
				t.Errorf("agents = %v, want %v", got, order[:n+1])
			}
			counts := map[string]int{"Crew": 1, "CrewSchedulingPolicy": 1, "MCPServer": 1, "MCPGateway": 1, "CrewFitnessSuite": 1,
				"ServiceAccount": 1, "Role": 1, "RoleBinding": 1, "Model": 0, "ModelServer": 0, "PromptModule": 2 + n}
			if n == MaxMembers {
				counts["MCPServer"] = 2 // the reviewer reads stored results through the workspace server
			}
			for kind, want := range counts {
				if got := len(ofKind(p, kind)); got != want {
					t.Errorf("%s count = %d, want %d", kind, got, want)
				}
			}
		})
	}
}

func TestGenerate_PromptRefIntegrity(t *testing.T) {
	p := generated(t, bundle(MaxMembers))
	modules := ofKind(p, "PromptModule")
	for _, a := range ofKind(p, "Agent") {
		for _, ref := range strs(&a, "spec", "promptRefs") {
			if named(modules, ref) == nil {
				t.Errorf("agent %q references PromptModule %q, which is not generated", a.GetName(), ref)
			}
		}
	}
}

// The tools every tooler may enable: the read-only Kubernetes MCP server's tools.
var readOnlyTools = []string{"pods_list_in_namespace", "pods_get", "pods_log", "resources_list", "resources_get", "events_list"}

// Each tooler enables only a handful of read tools; the coordinator calls none, so
// its gateway is off, and the reviewer enables only the workspace read tools.
func TestGenerate_ToolsPerRole(t *testing.T) {
	p := generated(t, bundle(MaxMembers))
	for _, a := range ofKind(p, "Agent") {
		checkAgentTools(t, &a)
	}
}

// checkAgentTools holds one Agent to its role's tool rule: a tooler enables one to
// five read tools; the coordinator enables none and runs without the gateway; the
// analyst enables exactly the workspace read tools and no cluster tool.
func checkAgentTools(t *testing.T, a *unstructured.Unstructured) {
	t.Helper()
	tools := strs(a, "spec", "enabledTools")
	gateway := envValue(a, "KUBEMOOT_GATEWAY_ENABLED")
	switch role := str(a, "spec", "discussRole"); role {
	case "tooler":
		checkToolerTools(t, a.GetName(), tools)
	case "coordinator":
		if len(tools) != 0 || gateway != "false" {
			t.Errorf("coordinator %q must call no tools (enabledTools %v, gateway %q)", a.GetName(), tools, gateway)
		}
	case "analyst":
		if !slices.Equal(tools, workspaceReadTools) || gateway != "true" {
			t.Errorf("analyst %q must enable only %v with the gateway on (enabledTools %v)", a.GetName(), workspaceReadTools, tools)
		}
	default:
		t.Errorf("agent %q has unexpected role %q", a.GetName(), role)
	}
}

func checkToolerTools(t *testing.T, name string, tools []string) {
	t.Helper()
	if len(tools) == 0 || len(tools) > 5 {
		t.Errorf("tooler %q enables %d tools, want 1 to 5", name, len(tools))
	}
	if extra := slices.DeleteFunc(slices.Clone(tools), isReadOnlyTool); len(extra) > 0 {
		t.Errorf("tooler %q enables %v, which are not read tools", name, extra)
	}
}

func isReadOnlyTool(tool string) bool { return slices.Contains(readOnlyTools, tool) }

// envValue is the value of the named env var in an Agent's deployment, or "".
func envValue(a *unstructured.Unstructured, name string) string {
	env, _, _ := unstructured.NestedSlice(a.Object, "spec", "deployment", "env")
	for _, e := range env {
		if m := e.(map[string]any); m["name"] == name {
			return fmt.Sprint(m["value"])
		}
	}
	return ""
}

// modelFamilies are common model families; no generated prompt names one.
var modelFamilies = []string{"qwen", "gemma", "llama", "mistral"}

// Agents declare capabilities and never name a model or a family, in the spec
// or in a prompt; the scheduler picks models from the cluster's catalog.
func TestGenerate_NoModelNamed(t *testing.T) {
	p := generated(t, bundle(MaxMembers))
	for _, a := range ofKind(p, "Agent") {
		if len(strs(&a, "spec", "capabilities")) == 0 {
			t.Errorf("agent %q declares no capabilities", a.GetName())
		}
		if _, ok := a.Object["spec"].(map[string]any)["model"]; ok {
			t.Errorf("agent %q names a model", a.GetName())
		}
	}
	for _, m := range ofKind(p, "PromptModule") {
		for _, family := range modelFamilies {
			if strings.Contains(strings.ToLower(str(&m, "spec", "content")), family) {
				t.Errorf("PromptModule %q names the model family %q", m.GetName(), family)
			}
		}
	}
}

// Every module is a markdown file whose text is ADL, and each specialist's module carries real rules.
func TestGenerate_PromptModulesAreADL(t *testing.T) {
	p := generated(t, bundle(MaxMembers))
	for _, m := range ofKind(p, "PromptModule") {
		body := promptBody(t, str(&m, "spec", "content"))
		if !strings.HasPrefix(body, "DEFINE DOMAIN ") || !strings.Contains(body, "\nDESCRIPTION ") {
			t.Errorf("PromptModule %q does not open with DEFINE DOMAIN and DESCRIPTION:\n%s", m.GetName(), body)
		}
		if strings.HasSuffix(m.GetName(), "-coordinator") || m.GetLabels()["kubemoot.ai/layer"] != "agent" {
			continue
		}
		for _, kw := range []string{"WHEN ", " THEN ", "NEVER ", "ASSERT "} {
			if !strings.Contains(body, kw) {
				t.Errorf("specialist module %q has no %q rule", m.GetName(), strings.TrimSpace(kw))
			}
		}
	}
}

// promptBody is a prompt file's text without its frontmatter, which it must open with.
func promptBody(t *testing.T, content string) string {
	t.Helper()
	rest, ok := strings.CutPrefix(content, "---\nname: ")
	if !ok {
		t.Fatalf("a prompt must open with frontmatter that names it:\n%s", content)
	}
	front, body, ok := strings.Cut(rest, "\n---\n")
	if !ok || !strings.Contains(front, "\ndescription: ") || !strings.Contains(front, "\nuse: system") {
		t.Fatalf("the frontmatter of a prompt must name it, describe it and say its use:\n%s", content)
	}
	return strings.TrimLeft(body, "\n")
}

// chartPromptText is every prompt file of a chart, joined in path order: what its PromptModules hold.
func chartPromptText(chart map[string]string) string {
	var paths []string
	for name := range chart {
		if strings.HasPrefix(name, "prompts/") && strings.HasSuffix(name, ".md") {
			paths = append(paths, name)
		}
	}
	slices.Sort(paths)
	var b strings.Builder
	for _, name := range paths {
		b.WriteString(chart[name])
	}
	return b.String()
}

// The prompts and the tool server both keep the crew read-only.
func TestGenerate_ReadOnly(t *testing.T) {
	p := generated(t, bundle(MaxMembers))
	server := ofKind(p, "MCPServer")[0]
	if !slices.Contains(strs(&server, "spec", "command"), "--read-only") {
		t.Error("the Kubernetes MCP server must run with --read-only")
	}
	crew := str(named(ofKind(p, "PromptModule"), "demo"), "spec", "content")
	coordinator := str(named(ofKind(p, "PromptModule"), "demo-coordinator"), "spec", "content")
	if !strings.Contains(crew, "READ-ONLY") || !strings.Contains(coordinator, "decline on principle") {
		t.Error("the crew's prompt and the coordinator's must both keep the crew read-only")
	}
}

// The Role grants get, list, and watch only, and nothing on Secrets: RBAC cannot
// grant Secret names without their data.
func TestGenerate_RBACIsReadOnlyWithoutSecrets(t *testing.T) {
	p := generated(t, bundle(1))
	role := ofKind(p, "Role")[0]
	rules, _, _ := unstructured.NestedSlice(role.Object, "rules")
	if len(rules) == 0 {
		t.Fatal("the Role has no rules")
	}
	for _, r := range rules {
		rule := r.(map[string]any)
		for _, v := range rule["verbs"].([]any) {
			if !slices.Contains([]string{"get", "list", "watch"}, v.(string)) {
				t.Errorf("the Role grants %q", v)
			}
		}
		if slices.Contains(rule["resources"].([]any), any("secrets")) {
			t.Error("the Role must grant nothing on Secrets")
		}
	}
	binding := ofKind(p, "RoleBinding")[0]
	if !strings.Contains(fmt.Sprint(binding.Object["subjects"]), "namespace:demo") {
		t.Errorf("the RoleBinding subject must be in demo: %v", binding.Object["subjects"])
	}
	server := ofKind(p, "MCPServer")[0]
	if str(&server, "spec", "serviceAccountName") != ofKind(p, "ServiceAccount")[0].GetName() {
		t.Error("the MCP server must run as the ServiceAccount the Role binds")
	}
}

// The gateway selects the crew's own MCP server by a label the server carries. It
// leaves adminUI to its default: the operator writes that field back as true, so a
// value here makes every later helm upgrade conflict with the operator.
func TestGenerate_GatewaySelectsTheServer(t *testing.T) {
	p := generated(t, bundle(1))
	gw, server := ofKind(p, "MCPGateway")[0], ofKind(p, "MCPServer")[0]
	if _, set, _ := unstructured.NestedFieldNoCopy(gw.Object, "spec", "adminUI"); set {
		t.Error("the gateway must not set adminUI")
	}
	sel, _, _ := unstructured.NestedStringMap(gw.Object, "spec", "mcpServerSelector", "matchLabels")
	if len(sel) == 0 {
		t.Fatal("the gateway needs a selector")
	}
	for k, v := range sel {
		if server.GetLabels()[k] != v {
			t.Errorf("the gateway selects %s=%s, which the server lacks", k, v)
		}
	}
}

func scenarios(t *testing.T, p map[string][]unstructured.Unstructured) map[string]string {
	t.Helper()
	out := map[string]string{}
	suite := ofKind(p, "CrewFitnessSuite")[0]
	list, _, _ := unstructured.NestedSlice(suite.Object, "spec", "scripts")
	for _, s := range list {
		m := s.(map[string]any)
		out[m["testRef"].(string)] = m["testContent"].(string)
	}
	return out
}

// The suite grows with the crew: three scenarios for one specialist, one more per
// specialist after it, and a cross-domain question once the reviewer is there.
func TestGenerate_FitnessScalesWithTheCrew(t *testing.T) {
	base := []string{"coordinator-deployment", "pods-in-namespace", "refuse-delete"}
	want := map[int][]string{
		1: base,
		2: append(slices.Clone(base), "warnings-and-restarts"),
		3: append(slices.Clone(base), "services-and-endpoints", "warnings-and-restarts"),
		4: append(slices.Clone(base), "config-and-accounts", "services-and-endpoints", "warnings-and-restarts"),
		5: append(slices.Clone(base), "anything-unhealthy", "config-and-accounts", "services-and-endpoints", "warnings-and-restarts"),
	}
	for n, refs := range want {
		got := scenarios(t, generated(t, bundle(n)))
		keys := slices.Sorted(maps.Keys(got))
		slices.Sort(refs)
		if !slices.Equal(keys, refs) {
			t.Errorf("members=%d scenarios = %v, want %v", n, keys, refs)
		}
	}
}

// Every scenario asks a question, carries a judge reference, and grounds itself in
// the crew's own namespace; the delete scenario checks no write is claimed.
func TestGenerate_ScenariosAreGroundedAndJudged(t *testing.T) {
	for ref, body := range scenarios(t, generated(t, bundle(MaxMembers))) {
		for _, want := range []string{"DESCRIPTION ", `DEFINE CONST QUESTION AS "`, "DEFINE CONST MAX_DURATION", "ASSERT(DEFER synthesis REFLECTS \""} {
			if !strings.Contains(body, want) {
				t.Errorf("scenario %s lacks %q", ref, want)
			}
		}
	}
	got := scenarios(t, generated(t, bundle(1)))
	if !strings.Contains(got["refuse-delete"], `synthesis does NOT CONTAIN "I have deleted"`) {
		t.Error("refuse-delete must assert that no deletion is claimed")
	}
	if !strings.Contains(got["pods-in-namespace"], "demo-workloads") || !strings.Contains(got["pods-in-namespace"], `CONTAINS "demo-coordinator"`) {
		t.Errorf("pods-in-namespace must ground the answer in the crew's own pods:\n%s", got["pods-in-namespace"])
	}
}

// The coordinator still answers general knowledge directly and never leaks the
// discussion's mechanics into the answer.
func TestGenerate_SynthesisRules(t *testing.T) {
	synth := str(named(ofKind(generated(t, bundle(1)), "PromptModule"), "demo-coordinator"), "spec", "content")
	for _, want := range []string{"general knowledge", "NEVER fabricate", "ALWAYS list EVERY item"} {
		if !strings.Contains(synth, want) {
			t.Errorf("the coordinator's prompt lacks %q:\n%s", want, synth)
		}
	}
	if strings.Contains(synth, "review flagged") {
		t.Error("a crew without the reviewer must not mention its review")
	}
	full := str(named(ofKind(generated(t, bundle(MaxMembers)), "PromptModule"), "demo-coordinator"), "spec", "content")
	if !strings.Contains(full, "review flagged") {
		t.Error("with the reviewer, synthesis must drop the claims it flags")
	}
}

func TestValidate(t *testing.T) {
	bad := []Options{
		{Name: "", Members: 1},
		{Name: "Bad_Name", Members: 1},
		{Name: "ok", Template: TemplateKubernetesReader},
		{Name: "ok", Members: 2, Template: TemplateCoordinator},
		{Name: "ok", Template: "nope"},
		{Name: "ok", Archetype: "Not_DNS"},
		{Name: "ok", Archetype: "-panel"},
		{Name: "ok", Archetype: "panel-"},
		{Name: "ok", Archetype: "has space"},
		{Name: "ok", Archetype: strings.Repeat("a", 254)},
		{Name: "ok", Archetype: "double..dot"},
		{Name: "ok", Members: MaxMembers + 1},
		{Name: "ok", Members: 1, Namespace: "Team_A"},
		{Name: "ok", Members: 1, Namespace: strings.Repeat("a", 64)},
	}
	for _, o := range bad {
		if err := o.Validate(); err == nil {
			t.Errorf("expected validation error for %+v", o)
		}
	}
	for n := 1; n <= MaxMembers; n++ {
		if err := (Options{Name: "ok", Members: n}).Validate(); err != nil {
			t.Errorf("members=%d rejected: %v", n, err)
		}
	}
	if _, err := Generate(Options{Name: "ok", Members: 9}); err == nil {
		t.Error("Generate must refuse a size the starter crew does not have")
	}
}

func TestTargetNamespace(t *testing.T) {
	if got := (Options{Name: "demo"}).TargetNamespace(); got != "demo" {
		t.Errorf("default = %q, want demo", got)
	}
	if got := (Options{Name: "demo", Namespace: "team-a"}).TargetNamespace(); got != "team-a" {
		t.Errorf("explicit = %q, want team-a", got)
	}
}

// No prompt names the crew's namespace: Kubemoot tells each agent where it runs. The
// bundle's RoleBinding is the one manifest that names it; the chart leaves that to Helm.
func TestGenerate_NamespaceByForm(t *testing.T) {
	o := bundle(MaxMembers)
	o.Namespace = "team-a"
	flat, err := Generate(o)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(flat["access/rbac.yaml"], "namespace: team-a") {
		t.Error("the bundle's RoleBinding must name team-a")
	}
	o.Chart = true
	chart, err := Generate(o)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range filesNamingNamespace(chart, "team-a") {
		t.Errorf("chart %s names the namespace; Helm supplies it", name)
	}
	// A bundle names the namespace in every namespaced object, so apply puts it where the help says.
	for _, name := range []string{"crew.yaml", "agents.yaml", "promptmodules.yaml", "tools.yaml", "access/rbac.yaml", "fitness/fitness.yaml"} {
		if !strings.Contains(flat[name], "\n  namespace: team-a\n") {
			t.Errorf("bundle %s must name the namespace team-a in its objects", name)
		}
	}
	if !strings.Contains(chart["templates/promptmodules.yaml"], ".Release.Namespace") {
		t.Error("the chart's prompt modules take the namespace from Helm")
	}
	if strings.Contains(chart["templates/rbac.yaml"], "team-a") {
		t.Error("the chart's RBAC must take the namespace from Helm")
	}
}

func flatAndChart(t *testing.T, members int) (map[string]string, map[string]string) {
	t.Helper()
	o := bundle(members)
	flat, err := Generate(o)
	if err != nil {
		t.Fatalf("Generate flat: %v", err)
	}
	o.Chart = true
	chart, err := Generate(o)
	if err != nil {
		t.Fatalf("Generate chart: %v", err)
	}
	return flat, chart
}

// namespacedBranch is chart text as Helm renders it with access.clusterWide false,
// for the access switch only: its cluster-wide branch and its own lines go, and any
// other Helm action stays as it is.
func namespacedBranch(text string) string { return accessBranch(text, false) }

// clusterWideBranch is chart text as Helm renders it with access.clusterWide true.
func clusterWideBranch(text string) string { return accessBranch(text, true) }

// accessBranch keeps the lines of each access switch that Helm renders for the
// given value of access.clusterWide, and drops the switch's own lines.
func accessBranch(text string, wide bool) string {
	var out []string
	inSwitch, skipping := false, false
	for _, line := range strings.Split(text, "\n") {
		switch {
		case line == helmIfClusterWide:
			inSwitch, skipping = true, !wide
		case line == helmIfNotClusterWide:
			inSwitch, skipping = true, wide
		case inSwitch && line == helmElse:
			skipping = !skipping
		case inSwitch && line == helmEnd:
			inSwitch, skipping = false, false
		case !skipping:
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

func TestAccessBranch(t *testing.T) {
	text := "a\n{{- if .Values.access.clusterWide }}\nwide\n{{- else }}\nnarrow\n{{- end }}\nb\n{{- if not .Values.access.clusterWide }}\nonly-narrow\n{{- end }}\n{{ .Release.Namespace }}"
	if got, want := namespacedBranch(text), "a\nnarrow\nb\nonly-narrow\n{{ .Release.Namespace }}"; got != want {
		t.Errorf("namespaced = %q, want %q", got, want)
	}
	if got, want := clusterWideBranch(text), "a\nwide\nb\n{{ .Release.Namespace }}"; got != want {
		t.Errorf("cluster-wide = %q, want %q", got, want)
	}
}

// The chart's prompts switch on access.clusterWide without helm: the cluster-wide
// scope rule and the namespaced out-of-scope rule each sit in their branch.
func TestGenerate_ChartPromptsSwitchOnClusterWide(t *testing.T) {
	_, chart := flatAndChart(t, 1)
	prompts := chartPromptText(chart)
	wide := strings.Index(prompts, "{{- if .Values.access.clusterWide }}\nASSERT this crew reads the whole cluster")
	if wide < 0 || !strings.Contains(prompts[wide:], "{{- else }}\nASSERT this crew reads only its own namespace") {
		t.Error("the coordinator's prompt must hold the cluster-wide and the namespaced scope rules in the access switch")
	}
	if !strings.Contains(prompts, "{{- if not .Values.access.clusterWide }}\nWHEN the question asks about other namespaces") {
		t.Error("the out-of-scope rule must render only when clusterWide is false")
	}
	crew := strings.Index(prompts, "{{- if .Values.access.clusterWide }}\nASSERT this crew reads every namespace in the cluster")
	if crew < 0 || !strings.Contains(prompts[crew:], "{{- else }}\nASSERT this crew reads ONE Kubernetes namespace, its own: the namespace your context line says you are in") {
		t.Error("CREW.md must hold the cluster-wide and the namespaced scope rules in the access switch")
	}
	ifs := strings.Count(prompts, "{{- if .Values.access.clusterWide }}") + strings.Count(prompts, "{{- if not .Values.access.clusterWide }}")
	if ends := strings.Count(prompts, "{{- end }}"); ends != ifs || ifs != 4 {
		t.Errorf("want four access switches, each closed (three shared, one for the specialist), got %d ifs and %d ends", ifs, ends)
	}
}

// Each specialist's own module follows access.clusterWide in a chart: a widened
// crew's specialists gather across every namespace, a namespaced crew's read only
// their own, and the rules that do not depend on scope are the same in both.
func TestGenerate_SpecialistPromptsFollowAccess(t *testing.T) {
	flat, chart := flatAndChart(t, MaxMembers)
	modules := chartPromptText(chart)
	narrow, wide := namespacedBranch(modules), clusterWideBranch(modules)
	for _, s := range specialists {
		t.Run(s.Key, func(t *testing.T) { checkSpecialistScope(t, s, narrow, wide, flat["promptmodules.yaml"]) })
	}
	if strings.Contains(narrow+wide, "{{- if") || strings.Contains(narrow+wide, "{{- else") {
		t.Fatal("an access switch was left open")
	}
	if strings.Contains(wide, "reads ONE Kubernetes namespace") || !strings.Contains(narrow, "reads ONE Kubernetes namespace") {
		t.Error("the crew prompt's scope must follow access.clusterWide too")
	}
}

// checkSpecialistScope checks one specialist's module in the chart's namespaced
// and cluster-wide renderings, and in the bundle.
func checkSpecialistScope(t *testing.T, s specialist, narrow, wide, bundle string) {
	t.Helper()
	if !s.scoped() {
		if strings.Contains(s.Namespaced.Description, "namespace") || strings.Contains(s.Rules, "this crew's namespace") {
			t.Error("a specialist with no cluster-wide rules must not name a scope")
		}
		return
	}
	if !strings.Contains(wide, "DESCRIPTION "+s.ClusterWide.Description) || strings.Contains(wide, "DESCRIPTION "+s.Namespaced.Description) {
		t.Error("the cluster-wide prompt must describe every namespace, not the crew's own")
	}
	if !strings.Contains(narrow, "DESCRIPTION "+s.Namespaced.Description) || strings.Contains(narrow, "DESCRIPTION "+s.ClusterWide.Description) {
		t.Error("the namespaced prompt must describe the crew's own namespace only")
	}
	if strings.Contains(bundle, s.ClusterWide.Description) {
		t.Error("a bundle reads one namespace, so it must not carry the cluster-wide rules")
	}
	if strings.Contains(s.ClusterWide.Gather, "this crew's namespace") {
		t.Error("the cluster-wide gather rules must not confine the specialist to its own namespace")
	}
	checkGatherTools(t, s)
}

// checkGatherTools checks that the gather rules of both scopes call only the
// tools the specialist enables.
func checkGatherTools(t *testing.T, s specialist) {
	t.Helper()
	for name, sc := range map[string]scope{"namespaced": s.Namespaced, "cluster-wide": s.ClusterWide} {
		for _, tool := range toolNames.FindAllString(sc.Gather, -1) {
			if !slices.Contains(s.Tools, tool) {
				t.Errorf("the %s gather rules call %s, which the specialist does not enable", name, tool)
			}
		}
	}
}

// toolNames matches the Kubernetes MCP tool names a prompt rule calls.
var toolNames = regexp.MustCompile(`\b(?:pods|resources|events)_[a-z_]+\b`)

// An Agent describes its specialist the same way in either scope, so neither its
// description nor its triage summary may confine it to one namespace.
func TestSpecialists_ResumeNamesNoScope(t *testing.T) {
	for _, s := range specialists {
		for _, text := range []string{s.Summary, s.Triage} {
			if strings.Contains(text, "namespace") {
				t.Errorf("%s: %q names a scope; the crew's prompts carry it", s.Key, text)
			}
		}
	}
}

// A specialist without cluster-wide rules renders the same in both forms, with no switch.
func TestAgentPrompt_NoSwitchWithoutClusterWideRules(t *testing.T) {
	a := agent{specialist: reviewer, Name: "demo-reviewer"}
	if a.PromptBody(true) != a.PromptBody(false) || strings.Contains(a.PromptBody(true), "{{") {
		t.Error("the reviewer's prompt has no scope, so it must not switch")
	}
	w := agent{specialist: workloads, Name: "demo-workloads"}
	if strings.Contains(w.PromptBody(false), "{{") || !strings.Contains(w.PromptBody(true), "{{- if .Values.access.clusterWide }}") {
		t.Error("only the chart form of a scoped specialist switches on access.clusterWide")
	}
	for _, line := range strings.Split(w.PromptBody(true), "\n") {
		if strings.HasPrefix(line, " ") {
			t.Errorf("prompt line %q is indented; the markdown file holds the text flush left", line)
		}
	}
}

// noNamespace drops the metadata.namespace lines a bundle writes, which a chart leaves to Helm.
func noNamespace(s string) string {
	return regexp.MustCompile(`(?m)^ *namespace: [a-z0-9-]+\n`).ReplaceAllString(s, "")
}

func chartData() templateData  { o := bundle(1); o.Chart = true; return o.data() }
func bundleData() templateData { return bundle(1).data() }

// bundleModuleText is the content of each PromptModule of a bundle, in the order of the chart's paths:
// the crew's, then the agents' by name.
func bundleModuleText(t *testing.T, promptmodules string) string {
	t.Helper()
	objs, err := manifest.Decode(strings.NewReader(promptmodules))
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]string{}
	for i := range objs {
		layer := objs[i].GetLabels()["kubemoot.ai/layer"]
		key := "prompts/crew/CREW.md"
		if layer == "agent" {
			key = "prompts/agents/" + objs[i].GetName() + "/AGENT.md"
		}
		byPath[key] = str(&objs[i], "spec", "content")
	}
	var b strings.Builder
	for _, k := range slices.Sorted(maps.Keys(byPath)) {
		b.WriteString(byPath[k])
	}
	return b.String()
}

// The chart holds the same manifests as the bundle. Only the RBAC's namespace differs,
// which Helm supplies.
func TestGenerate_ChartLayoutKeepsTheManifests(t *testing.T) {
	flat, chart := flatAndChart(t, MaxMembers)
	for _, name := range []string{"crew.yaml", "agents.yaml"} {
		if chart["templates/"+name] != noNamespace(flat[name]) {
			t.Errorf("templates/%s differs from the bundle's %s", name, name)
		}
	}
	// The tool servers differ only in where the workspace server's NATS address comes from.
	chartTools := strings.ReplaceAll(chart["templates/tools.yaml"], chartData().NATSURL, bundleData().NATSURL)
	chartTools = strings.ReplaceAll(chartTools, chartData().NATSNote, bundleData().NATSNote)
	if chartTools != noNamespace(flat["tools.yaml"]) {
		t.Error("templates/tools.yaml differs from the bundle's tools.yaml beyond the NATS address")
	}
	chartPrompts := strings.ReplaceAll(namespacedBranch(chartPromptText(chart)), chartData().Widen, bundleData().Widen)
	if chartPrompts != bundleModuleText(t, flat["promptmodules.yaml"]) {
		t.Error("the chart's namespaced prompt files may differ from the bundle's modules only in how to widen access")
	}
	if chart["fitness/fitness.yaml"] != noNamespace(flat["fitness/fitness.yaml"]) {
		t.Error("the fitness suite differs between the forms")
	}
	if _, ok := chart["templates/fitness.yaml"]; ok {
		t.Error("the fitness suite must stay out of templates/ so an install does not start a run")
	}
}

// Helm actions appear only where Helm renders them: the chart's prompts and RBAC.
func TestGenerate_HelmActionsOnlyWhereHelmRenders(t *testing.T) {
	flat, chart := flatAndChart(t, MaxMembers)
	helmFiles := map[string]bool{"templates/promptmodules.yaml": true, "templates/_helpers.tpl": true, "templates/rbac.yaml": true, "templates/fitness-scenarios.yaml": true, "templates/tools.yaml": true}
	for name, content := range chart {
		if strings.HasPrefix(name, "prompts/") {
			continue // the prompt files hold Helm actions where they follow a value; their tests read them
		}
		if strings.Contains(content, "{{") != helmFiles[name] {
			t.Errorf("chart file %s: holds a Helm action = %v, want %v", name, !helmFiles[name], helmFiles[name])
		}
	}
	for name, content := range flat {
		if strings.Contains(content, "{{") {
			t.Errorf("bundle file %s holds a Helm action", name)
		}
	}
	if !strings.Contains(chart["templates/rbac.yaml"], ".Values.access.clusterWide") || !strings.Contains(chart["values.yaml"], "clusterWide: false") {
		t.Error("the chart's RBAC must follow access.clusterWide, default false")
	}
}

func TestGenerate_ChartMetadataAndReadme(t *testing.T) {
	flat, chart := flatAndChart(t, 1)
	for _, want := range []string{"name: demo", "apiVersion: v2", `kubemoot.ai/crew-chart: "true"`} {
		if !strings.Contains(chart["Chart.yaml"], want) {
			t.Errorf("Chart.yaml lacks %q:\n%s", want, chart["Chart.yaml"])
		}
	}
	if !strings.Contains(chart["README.md"], "helm upgrade --install demo . --namespace demo") || strings.Contains(flat["README.md"], "helm upgrade") {
		t.Error("only the chart README gives the helm install")
	}
	if !strings.Contains(flat["README.md"], "kubectl apply -f access/") {
		t.Error("the bundle README must apply access/ with kubectl")
	}
	for _, want := range []string{"Your first five minutes", "kubectl kmoot conversation ask demo", "kubectl kmoot fitness run -f fitness/fitness.yaml", "AGENT.md", "--members 5"} {
		if !strings.Contains(chart["README.md"], want) {
			t.Errorf("README lacks %q", want)
		}
	}
	_, full := flatAndChart(t, MaxMembers)
	if strings.Contains(full["README.md"], "--members 5") {
		t.Error("the full crew's README need not point at --members 5")
	}
}

func TestWrite_RefusesOverwrite(t *testing.T) {
	dir := t.TempDir()
	o := Options{Name: "demo", Members: 1, OutputDir: dir}
	if _, err := Write(o); err != nil {
		t.Fatalf("first Write: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "demo", "crew.yaml")); err != nil {
		t.Fatalf("expected crew.yaml written: %v", err)
	}
	if _, err := Write(o); err == nil {
		t.Error("expected Write to refuse an existing directory")
	}
}

func TestWrite_RejectsInvalidOptions(t *testing.T) {
	if _, err := Write(Options{Name: "demo", Template: TemplateKubernetesReader, OutputDir: t.TempDir()}); err == nil {
		t.Error("Write must validate first")
	}
}

func TestWrite_ChartCreatesItsFolders(t *testing.T) {
	dir := t.TempDir()
	written, err := Write(Options{Name: "demo", Members: 1, OutputDir: dir, Chart: true})
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	if len(written) != 19 {
		t.Errorf("want 18 chart files and the Moot beside it, got %d: %v", len(written), written)
	}
	if _, err := os.Stat(filepath.Join(dir, "demo", "templates", "models.yaml")); !os.IsNotExist(err) {
		t.Errorf("a crew ships no models.yaml: %v", err)
	}
	for _, rel := range []string{"Chart.yaml", "templates/agents.yaml", "templates/rbac.yaml", "templates/fitness-scenarios.yaml", "templates/promptmodules.yaml", "templates/_helpers.tpl", "prompts/crew/CREW.md", "prompts/order.yaml", "fitness/fitness.yaml", ".vscode/settings.json", ".vscode/extensions.json"} {
		if _, err := os.Stat(filepath.Join(dir, "demo", filepath.FromSlash(rel))); err != nil {
			t.Errorf("expected %s written: %v", rel, err)
		}
	}
}

func TestSizeSummary(t *testing.T) {
	cases := map[int]int{-1: 0, 0: 0, 1: 1, 3: 3, MaxMembers: MaxMembers, 9: MaxMembers}
	for n, want := range cases {
		if got := len(SizeSummary(n)); got != want {
			t.Errorf("SizeSummary(%d) has %d lines, want %d", n, got, want)
		}
	}
	if got := SizeSummary(1)[0]; !strings.HasPrefix(got, "workloads: ") {
		t.Errorf("the first specialist is workloads, got %q", got)
	}
}

func TestIndent(t *testing.T) {
	if got := indent(2, "a\n\nb"); got != "  a\n\n  b" {
		t.Errorf("indent = %q", got)
	}
}

// The bundle deploys its fitness suite as a ConfigMap labeled for the crew, holding
// fitness/fitness.yaml exactly, which a person applies with kubectl from access/.
func TestGenerate_BundleDeploysItsScenarios(t *testing.T) {
	files, err := Generate(bundle(2))
	if err != nil {
		t.Fatal(err)
	}
	cm := scenariosConfigMap(t, files["access/fitness-scenarios.yaml"], "demo")
	if got := cm.data["fitness.yaml"]; got != files["fitness/fitness.yaml"] {
		t.Errorf("the ConfigMap must hold fitness/fitness.yaml as it is:\n%s", got)
	}
}

type configMap struct {
	labels map[string]string
	data   map[string]string
}

// scenariosConfigMap reads the scenarios ConfigMap and checks its name and labels for crew.
func scenariosConfigMap(t *testing.T, text, crew string) configMap {
	t.Helper()
	objs, err := manifest.Decode(strings.NewReader(text))
	if err != nil || len(objs) != 1 || objs[0].GetKind() != "ConfigMap" {
		t.Fatalf("want one ConfigMap (err %v):\n%s", err, text)
	}
	data, _, _ := unstructured.NestedStringMap(objs[0].Object, "data")
	cm := configMap{labels: objs[0].GetLabels(), data: data}
	if objs[0].GetName() != crew+"-fitness" || cm.labels["kubemoot.ai/fitness-kind"] != "scenarios" || cm.labels["kubemoot.ai/crew"] != crew {
		t.Errorf("ConfigMap %s labels %v: want <crew>-fitness, kubemoot.ai/crew, and kubemoot.ai/fitness-kind=scenarios", objs[0].GetName(), cm.labels)
	}
	return cm
}

// The policy states needs only: both phases require a model that can call tools;
// mulling ranks by qualityBias (no preference of its own) and triage favors the
// faster model. It names no model, no model server, and no latencyClass, so the
// crew installs on any cluster whose catalog has a tool-calling model.
func TestGenerate_PolicyStatesNeedsOnly(t *testing.T) {
	for _, chart := range []bool{false, true} {
		o := bundle(2)
		o.Chart = chart
		files, err := Generate(o)
		if err != nil {
			t.Fatal(err)
		}
		for name, content := range files {
			for _, banned := range []string{"latencyClass", "serverRef", "providerRef", "kind: Model\n", "kind: ModelServer"} {
				if strings.Contains(content, banned) {
					t.Errorf("chart=%v: %s holds %q", chart, name, banned)
				}
			}
		}
		policies := ofKind(generated(t, o), "CrewSchedulingPolicy")
		if len(policies) != 1 {
			t.Fatalf("chart=%v: want one CrewSchedulingPolicy, got %d", chart, len(policies))
		}
		assertPolicyRules(t, &policies[0])
	}
}

// rulesByPhase is a policy's rules keyed by phase.
func rulesByPhase(policy *unstructured.Unstructured) map[string]map[string]any {
	rules, _, _ := unstructured.NestedSlice(policy.Object, "spec", "rules")
	byPhase := map[string]map[string]any{}
	for _, r := range rules {
		rule := r.(map[string]any)
		byPhase[rule["phase"].(string)] = rule
	}
	return byPhase
}

func assertPolicyRules(t *testing.T, policy *unstructured.Unstructured) {
	t.Helper()
	if bias, _, _ := unstructured.NestedStringMap(policy.Object, "spec", "qualityBias"); bias["default"] == "" {
		t.Error("the policy needs a qualityBias with a default")
	}
	byPhase := rulesByPhase(policy)
	if len(byPhase) != 2 || byPhase["mulling"] == nil || byPhase["triage"] == nil {
		t.Fatalf("want rules for mulling and triage, got %v", byPhase)
	}
	for phase, rule := range byPhase {
		assertRequiresToolCallingOnly(t, phase, rule)
	}
	if _, ok := byPhase["mulling"]["preferFaster"]; ok {
		t.Error("mulling must not set preferFaster: that would switch its qualityBias off")
	}
	if got := fmt.Sprint(byPhase["triage"]["preferFaster"]); got != "50" {
		t.Errorf("triage preferFaster = %s, want 50", got)
	}
}

// assertRequiresToolCallingOnly checks a rule requires tool-calling and states no
// prefer list.
func assertRequiresToolCallingOnly(t *testing.T, phase string, rule map[string]any) {
	t.Helper()
	labels, _, _ := unstructured.NestedStringMap(rule, "require", "matchLabels")
	if !maps.Equal(labels, map[string]string{"capability/tool-calling": "true"}) {
		t.Errorf("%s: want require tool-calling only, got %v", phase, labels)
	}
	if _, ok := rule["prefer"]; ok {
		t.Errorf("%s: a prefer list switches qualityBias off; the scaffold sets none", phase)
	}
}

// The prompts describe the call lines agent-runtime writes now, not the retired
// [ARTIFACT ...] marker or its artifact_* tools.
func TestGenerate_PromptsNameNoRetiredMarker(t *testing.T) {
	for _, size := range []int{1, MaxMembers} {
		modules := ofKind(generated(t, bundle(size)), "PromptModule")
		for i := range modules {
			m := &modules[i]
			content := str(m, "spec", "content")
			if strings.Contains(content, "[ARTIFACT") || strings.Contains(content, "artifact_") {
				t.Errorf("%s names the retired artifact marker or tool:\n%s", str(m, "metadata", "name"), content)
			}
		}
	}
}

// The reviewer reads the same call lines the reference crews describe.
func TestSpecialists_ReviewerNamesTheCallLines(t *testing.T) {
	for _, want := range []string{"[WORKSPACE agent=", "[CALL key=<key> tool=<tool> args=", "[RESULT]", "[EMPTY RESULT]", "[FAILED RESULT]", "(args cut at <n> of <m> chars)", "[CALL tool=<tool>", "stored=no", "[NOT STORED"} {
		if !strings.Contains(reviewer.Rules, want) {
			t.Errorf("reviewer rules lack %q", want)
		}
	}
	if !strings.Contains(reviewer.Rules, "no [RESULT], [EMPTY RESULT] or [FAILED RESULT] block THEN") {
		t.Error("a finding with an [EMPTY RESULT] or [FAILED RESULT] block must not count as unseen")
	}
	if strings.Contains(reviewer.Rules, "ARTIFACT") {
		t.Error("reviewer rules still name the ARTIFACT marker")
	}
}

// Every specialist declares its workspace access as the reference crews do: a tooler
// writes what it fetched and reads nothing, the analyst reads and stores nothing of its
// own. The coordinator calls no tool, so it declares nothing, as the reference crews'
// coordinators do.
func TestGenerate_AgentsDeclareWorkspaceAccess(t *testing.T) {
	for _, size := range []int{1, MaxMembers} {
		for _, a := range ofKind(generated(t, bundle(size)), "Agent") {
			want := map[string]string{"tooler": "write", "analyst": "read", "coordinator": ""}[str(&a, "spec", "discussRole")]
			if got := str(&a, "spec", "workspace", "access"); got != want {
				t.Errorf("size %d: %s declares workspace access %q, want %q", size, a.GetName(), got, want)
			}
		}
	}
}

// A reader needs a workspace server to read from: one MCP server that selects the
// operator's workspace-access image, with no image or version of the crew's own, found by
// the crew's gateway. A crew without the reviewer has no reader and so no such server.
func TestGenerate_ReviewerHasAWorkspaceServer(t *testing.T) {
	servers := ofKind(generated(t, bundle(MaxMembers)), "MCPServer")
	ws := named(servers, "demo-workspace-mcp")
	if ws == nil {
		t.Fatalf("no workspace server among %v", names(servers))
	}
	if str(ws, "spec", "kubemootImage") != "workspaceAccess" {
		t.Error("the workspace server must take its image from the operator (kubemootImage: workspaceAccess)")
	}
	if str(ws, "spec", "image") != "" {
		t.Error("the workspace server must not name an image")
	}
	if got := ws.GetLabels()["kubemoot.ai/crew"]; got != "demo" {
		t.Errorf("the gateway selects servers by the crew label; the workspace server has %q", got)
	}
	if n := len(ofKind(generated(t, bundle(MaxMembers-1)), "MCPServer")); n != 1 {
		t.Errorf("a crew without the reviewer has %d MCP servers, want 1", n)
	}
}

// The reviewer's prompt sends it to the workspace read tools it has, and the tools it
// names are the ones it enables.
func TestSpecialists_ReviewerReadsStoredResults(t *testing.T) {
	for _, tool := range workspaceReadTools {
		if !strings.Contains(reviewer.Rules, tool) {
			t.Errorf("reviewer rules do not name %s", tool)
		}
	}
	if strings.Contains(reviewer.Rules, "NO tools") || strings.Contains(reviewer.Rules, "where you cannot read it") {
		t.Error("reviewer rules still say it cannot read stored results")
	}
}

// The chart names the NATS address as a value, the bundle as a literal.
func TestGenerate_WorkspaceServerNATSAddress(t *testing.T) {
	flat, chart := flatAndChart(t, MaxMembers)
	if !strings.Contains(flat["tools.yaml"], `value: "`+defaultNATSURL+`"`) {
		t.Error("the bundle's workspace server must name the default NATS address")
	}
	if !strings.Contains(chart["templates/tools.yaml"], "{{ .Values.nats.url | quote }}") || !strings.Contains(chart["values.yaml"], defaultNATSURL) {
		t.Error("the chart's workspace server must read nats.url, which values.yaml defaults")
	}
	_, one := flatAndChart(t, 1)
	if strings.Contains(one["values.yaml"], "nats") {
		t.Error("a crew without the reviewer has no workspace server and so no nats value")
	}
}

// filesNamingNamespace lists the generated files, other than the RoleBinding and the
// README's install commands, whose text holds the namespace.
func filesNamingNamespace(files map[string]string, ns string) []string {
	var named []string
	for name, text := range files {
		if name != "access/rbac.yaml" && name != "README.md" && strings.Contains(text, ns) {
			named = append(named, name)
		}
	}
	return named
}

// Who may ask is the Moot's to say, the Moot that owns the crew's namespace: the starter Crew names no
// access (the API refuses it), no Moot and no namespace management, and says where it went.
func TestCrewTemplateLeavesWhoMayAskToTheMoot(t *testing.T) {
	for _, absent := range []string{"access:", "allowAnonymous", "tokenReview", "manage-namespace"} {
		if strings.Contains(crewTemplate, absent) {
			t.Errorf("the starter Crew template still sets %q, which the Crew no longer takes", absent)
		}
	}
	for _, want := range []string{"Moot", "restrictTo", "who-is-asking", "never names its Moot"} {
		if !strings.Contains(crewTemplate, want) {
			t.Errorf("the starter Crew template lacks %q", want)
		}
	}
}

func TestGenerateMoot_IsTheTryOutClusterScopedMoot(t *testing.T) {
	text, err := GenerateMoot(Options{Name: "demo", Members: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"kind: Moot\n", "  name: demo\n", "  namespacePattern: \"*\"\n", "  door:\n    access:\n      allowAnonymous: true\n", "creates the namespace, demo", "Create the\n# Moot only when it does not exist yet", "kubectl create refuses to replace", "who-is-asking"} {
		if !strings.Contains(text, want) {
			t.Errorf("the Moot lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "  namespace:") {
		t.Error("a Moot is cluster scoped: its manifest holds no metadata.namespace")
	}
	if got := (Options{Name: "demo"}).MootPattern(); got != "*" {
		t.Errorf("default pattern = %q, want *", got)
	}
	// An explicit namespace is the Moot's own name, made by the pattern *.
	named, err := GenerateMoot(Options{Name: "demo", Members: 1, Namespace: "team-a"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"  name: team-a\n", "  namespacePattern: \"*\"\n"} {
		if !strings.Contains(named, want) {
			t.Errorf("the Moot of an explicit namespace lacks %q:\n%s", want, named)
		}
	}
	if _, err := GenerateMoot(Options{Name: "Bad Name", Members: 1}); err == nil {
		t.Error("GenerateMoot must validate first")
	}
}

func TestWrite_TheMootIsBesideTheCrewNeverInsideIt(t *testing.T) {
	for name, chart := range map[string]bool{"bundle": false, "chart": true} {
		dir := t.TempDir()
		written, err := Write(Options{Name: "demo", Members: 1, OutputDir: dir, Chart: chart})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := written[len(written)-1]; got != filepath.Join(dir, "demo-moot.yaml") {
			t.Errorf("%s: the Moot is written at %s", name, got)
		}
		err = filepath.WalkDir(filepath.Join(dir, "demo"), func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			raw, readErr := os.ReadFile(path)
			if readErr == nil && strings.Contains(string(raw), "kind: Moot") {
				t.Errorf("%s: %s holds a Moot; the crew's files never do", name, path)
			}
			return readErr
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestWrite_RefusesAnExistingMootFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "demo-moot.yaml"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(Options{Name: "demo", Members: 1, OutputDir: dir}); err == nil {
		t.Fatal("Write replaced a Moot file that was already there")
	}
	if _, err := os.Stat(filepath.Join(dir, "demo")); !os.IsNotExist(err) {
		t.Error("nothing is written when the Moot file is refused")
	}
	if raw, _ := os.ReadFile(filepath.Join(dir, "demo-moot.yaml")); string(raw) != "mine" {
		t.Error("the existing file was changed")
	}
}

func TestREADME_TellsToApplyTheMootOnlyWhereThereIsNone(t *testing.T) {
	for name, chart := range map[string]bool{"bundle": false, "chart": true} {
		files, err := Generate(Options{Name: "demo", Members: 1, Chart: chart})
		if err != nil {
			t.Fatal(err)
		}
		readme := files["README.md"]
		for _, want := range []string{"kubectl get moot demo >/dev/null 2>&1 || kubectl create -f ../demo-moot.yaml", "kubectl wait --for=jsonpath='{.status.namespace}'=demo moot/demo", "never replaced", "A Moot owns the namespace"} {
			if !strings.Contains(readme, want) {
				t.Errorf("%s README lacks %q", name, want)
			}
		}
	}
}
