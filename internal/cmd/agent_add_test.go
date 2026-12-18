package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kubemoot/kmoot/internal/client"
	"github.com/kubemoot/kmoot/internal/scaffold"
)

// scriptedPrompter answers each question in order and records the questions.
type scriptedPrompter struct {
	answers   []string
	questions []string
}

func (p *scriptedPrompter) Text(label, def string) (string, error) {
	p.questions = append(p.questions, label)
	if len(p.answers) == 0 {
		return def, nil
	}
	a := p.answers[0]
	p.answers = p.answers[1:]
	return a, nil
}

func (p *scriptedPrompter) Int(string, int) (int, error) { return 0, nil }

func newCrewFiles(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if _, err := scaffold.Write(scaffold.Options{Name: "demo", OutputDir: dir}); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "demo")
}

func agentAdd(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	cmd := newAgentAddCommand(client.NewFactory())
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs(args)
	err = cmd.Execute()
	return out.String(), errBuf.String(), err
}

func TestAgentAdd_WritesTheAgentAndSaysWhatToDoNext(t *testing.T) {
	crew := newCrewFiles(t)
	out, errOut, err := agentAdd(t, "pods", "--crew", crew, "--role", "tooler", "--purpose", "Reads the pods", "--category", "kubernetes", "--no-input")
	if err != nil {
		t.Fatal(err)
	}
	body, rerr := os.ReadFile(filepath.Join(crew, "agent-pods.yaml"))
	if rerr != nil || !strings.Contains(string(body), "kubemoot.ai/category: \"kubernetes\"") || !strings.Contains(string(body), "discussRole: tooler") {
		t.Errorf("file: %v\n%s", rerr, body)
	}
	if !strings.Contains(out, "Added agent pods (tooler)") || !strings.Contains(errOut, "kubectl kmoot apply -f "+crew) {
		t.Errorf("stdout %q stderr %q", out, errOut)
	}
}

func TestAgentAdd_EveryRoleIsOfferedAndTheCoordinatorIsNot(t *testing.T) {
	for _, role := range []string{"tooler", "analyst", "researcher"} {
		if _, _, err := agentAdd(t, "a-"+role, "--crew", newCrewFiles(t), "--role", role, "--purpose", "p", "--no-input"); err != nil {
			t.Errorf("%s: %v", role, err)
		}
	}
	for _, role := range []string{"coordinator", "asked", "generic", ""} {
		_, _, err := agentAdd(t, "x", "--crew", newCrewFiles(t), "--role", role, "--purpose", "p", "--no-input")
		if err == nil || exitCode(err) != 2 {
			t.Errorf("role %q: want a usage error, got %v", role, err)
		}
	}
}

func TestAgentAdd_UsageErrorsAreFoundBeforeAnythingIsWritten(t *testing.T) {
	crew := newCrewFiles(t)
	for name, args := range map[string][]string{
		"no purpose with --no-input": {"x", "--crew", crew, "--role", "tooler", "--no-input"},
		"bad name":                   {"Bad_Name", "--crew", crew, "--role", "tooler", "--purpose", "p", "--no-input"},
		"the coordinator's name":     {"coordinator", "--crew", crew, "--role", "tooler", "--purpose", "p", "--no-input"},
		"bad category":               {"x", "--crew", crew, "--role", "tooler", "--purpose", "p", "--category", "two words", "--no-input"},
		"no crew flag":               {"x", "--role", "tooler", "--purpose", "p", "--no-input"},
	} {
		_, _, err := agentAdd(t, args...)
		if err == nil || exitCode(err) != 2 {
			t.Errorf("%s: want a usage error (exit 2), got %v (exit %d)", name, err, exitCode(err))
		}
	}
	if entries, _ := filepath.Glob(filepath.Join(crew, "agent-*.yaml")); len(entries) != 0 {
		t.Errorf("a refused add wrote %v", entries)
	}
}

func TestAgentAdd_NotACrewDirectoryOrADuplicateIsAFailureNotAUsageError(t *testing.T) {
	_, _, err := agentAdd(t, "x", "--crew", t.TempDir(), "--role", "tooler", "--purpose", "p", "--no-input")
	if err == nil || !strings.Contains(err.Error(), "holds no crew") || exitCode(err) != 1 {
		t.Errorf("not a crew: %v (exit %d)", err, exitCode(err))
	}
	crew := newCrewFiles(t)
	args := []string{"x", "--crew", crew, "--role", "tooler", "--purpose", "p", "--no-input"}
	if _, _, err := agentAdd(t, args...); err != nil {
		t.Fatal(err)
	}
	if _, _, err := agentAdd(t, args...); err == nil || !strings.Contains(err.Error(), "already exists") || exitCode(err) != 1 {
		t.Errorf("a duplicate: %v (exit %d)", err, exitCode(err))
	}
}

func TestAgentAdd_AFullNameOverTheLimitIsAUsageError(t *testing.T) {
	crew := newCrewFiles(t) // the crew is "demo": "demo-" plus 48 is 53
	_, _, err := agentAdd(t, strings.Repeat("a", 48), "--crew", crew, "--role", "tooler", "--purpose", "p", "--no-input")
	if err == nil || !strings.Contains(err.Error(), "too long") || exitCode(err) != 2 {
		t.Errorf("over 52: %v (exit %d)", err, exitCode(err))
	}
	if _, _, err := agentAdd(t, strings.Repeat("a", 47), "--crew", crew, "--role", "tooler", "--purpose", "p", "--no-input"); err != nil {
		t.Errorf("exactly 52: %v", err)
	}
}

func TestAgentAdd_AChartCrewGetsATemplate(t *testing.T) {
	dir := t.TempDir()
	if _, err := scaffold.Write(scaffold.Options{Name: "demo", OutputDir: dir, Chart: true}); err != nil {
		t.Fatal(err)
	}
	out, _, err := agentAdd(t, "pods", "--crew", filepath.Join(dir, "demo"), "--role", "analyst", "--purpose", "p", "--no-input")
	if err != nil || !strings.Contains(out, filepath.Join("templates", "agent-pods.yaml")) {
		t.Errorf("chart crew: %v\n%s", err, out)
	}
}

func TestAgentAdd_AMalformedCrewFileIsAFailureWithAWayOut(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "crew.yaml"), []byte("kind: [unclosed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := agentAdd(t, "x", "--crew", dir, "--role", "tooler", "--purpose", "p", "--no-input")
	if err == nil || !strings.Contains(err.Error(), "kubectl kmoot crew init") || exitCode(err) != 1 {
		t.Errorf("malformed crew.yaml: %v (exit %d)", err, exitCode(err))
	}
}

// Interactive mode asks for the purpose and the role, never for the optional category, and explains
// each choice in plain words.
func TestAgentAdd_InteractiveExplainsEachChoice(t *testing.T) {
	crew := newCrewFiles(t)
	cmd := newAgentAddCommand(client.NewFactory())
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	_ = cmd.ParseFlags([]string{"--crew", crew})
	p := &scriptedPrompter{answers: []string{"Reads the pods", " Analyst "}}
	if err := runAgentAdd(cmd, "pods", agentAddInputs{crew: crew}, p); err != nil {
		t.Fatal(err)
	}
	if len(p.questions) != 2 {
		t.Fatalf("questions = %d: %q", len(p.questions), p.questions)
	}
	roleQ := p.questions[1]
	for _, want := range []string{"tooler: calls tools and reports what they return", "analyst: reasons over what the others found", "researcher: adds background"} {
		if !strings.Contains(roleQ, want) {
			t.Errorf("the role question lacks %q:\n%s", want, roleQ)
		}
	}
	if !strings.Contains(p.questions[0], "plain words") {
		t.Errorf("questions: %q", p.questions)
	}
	body, _ := os.ReadFile(filepath.Join(crew, "agent-pods.yaml"))
	if !strings.Contains(string(body), "discussRole: analyst") {
		t.Errorf("the typed role was not used:\n%s", body)
	}
}

func TestAgentAdd_FlagsGivenAreNotAsked(t *testing.T) {
	crew := newCrewFiles(t)
	cmd := newAgentAddCommand(client.NewFactory())
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	_ = cmd.ParseFlags([]string{"--crew", crew, "--category", ""})
	p := &scriptedPrompter{}
	in := agentAddInputs{crew: crew, purpose: "p", role: "researcher"}
	if err := runAgentAdd(cmd, "web", in, p); err != nil {
		t.Fatal(err)
	}
	if len(p.questions) != 0 {
		t.Errorf("asked %q although every input was a flag", p.questions)
	}
}

func TestAgentAdd_HelpNamesTheRealRoles(t *testing.T) {
	long := newAgentAddCommand(client.NewFactory()).Long
	for _, want := range []string{"tooler", "analyst", "researcher", "calls tools and reports what they return", "kubemoot.ai/category"} {
		if !strings.Contains(long, want) {
			t.Errorf("help lacks %q", want)
		}
	}
	if strings.Contains(long, "  asked ") {
		t.Error("help names a role Kubemoot does not have")
	}
}

func TestAgentListAndCrewDescribe_ShowTheCategory(t *testing.T) {
	s := newFakeAPIServer(t)
	seedCrew(s, contextNS)
	obj := s.objs[objKey("agents", contextNS, "demo-workloads")]
	labels := obj["metadata"].(map[string]any)["labels"].(map[string]any)
	labels["kubemoot.ai/category"] = "kubernetes"
	out, _, err := s.kmoot(t, "agent", "list")
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "agent list", out, "CATEGORY", "kubernetes")
	if !strings.Contains(out, "<none>") {
		t.Errorf("an agent without a category shows <none>:\n%s", out)
	}
	desc, _, err := s.kmoot(t, "crew", "describe", "demo")
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "crew describe", desc, "CATEGORY", "kubernetes")
	yml, _, err := s.kmoot(t, "agent", "list", "-o", "name")
	if err != nil || strings.Contains(yml, "CATEGORY") {
		t.Errorf("-o name is unchanged: %q %v", yml, err)
	}
}

// With one of --purpose and --role missing, interactive mode asks for just that one.
func TestAgentAdd_InteractiveAsksOnlyForWhatIsMissing(t *testing.T) {
	cases := map[string]struct {
		in      agentAddInputs
		answers []string
		want    string
	}{
		"purpose missing": {agentAddInputs{role: "researcher"}, []string{"Looks things up"}, "discussRole: researcher"},
		"role missing":    {agentAddInputs{purpose: "Looks things up"}, []string{"analyst"}, "discussRole: analyst"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			crew := newCrewFiles(t)
			c.in.crew = crew
			cmd := newAgentAddCommand(client.NewFactory())
			cmd.SetOut(&bytes.Buffer{})
			cmd.SetErr(&bytes.Buffer{})
			p := &scriptedPrompter{answers: c.answers}
			if err := runAgentAdd(cmd, "pods", c.in, p); err != nil {
				t.Fatal(err)
			}
			if len(p.questions) != 1 {
				t.Errorf("asked %d questions: %q", len(p.questions), p.questions)
			}
			body, _ := os.ReadFile(filepath.Join(crew, "agent-pods.yaml"))
			if !strings.Contains(string(body), c.want) || !strings.Contains(string(body), "Looks things up") {
				t.Errorf("the answer was not used:\n%s", body)
			}
		})
	}
}

// In a chart the command lists the Agent, its markdown prompt and the order file it wrote.
func TestAgentAdd_ChartListsThePromptFiles(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := initCmd(t, "demo", "--chart", "--no-input", "--dir", dir); err != nil {
		t.Fatal(err)
	}
	cmd := newAgentAddCommand(client.NewFactory())
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"pods", "--crew", filepath.Join(dir, "demo"), "--role", "tooler", "--purpose", "Reads pods", "--no-input"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"templates/agent-pods.yaml", "prompts/agents/demo-pods/AGENT.md", "prompts/order.yaml"} {
		if !strings.Contains(out.String(), filepath.FromSlash(want)) {
			t.Errorf("the output lacks %q:\n%s", want, out.String())
		}
	}
}
