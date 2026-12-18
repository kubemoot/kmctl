package cmd

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kubemoot/kmoot/internal/client"
	"github.com/kubemoot/kmoot/internal/scaffold"
)

// fakePrompter records calls and returns canned answers, or err from every prompt.
type fakePrompter struct {
	textVal string
	intVal  int
	err     error
	called  bool
}

func (f *fakePrompter) Text(string, string) (string, error) {
	f.called = true
	return f.textVal, f.err
}
func (f *fakePrompter) Int(string, int) (int, error) { f.called = true; return f.intVal, f.err }

func changedSet(names ...string) func(string) bool {
	set := map[string]bool{}
	for _, n := range names {
		set[n] = true
	}
	return func(s string) bool { return set[s] }
}

func TestGather_NoInputKeepsTheMembersDefault(t *testing.T) {
	opts := scaffold.Options{Name: "demo", Members: 1}
	fp := &fakePrompter{intVal: 4}
	if err := gather(&opts, changedSet(), true, fp); err != nil {
		t.Fatalf("gather: %v", err)
	}
	if fp.called {
		t.Error("--no-input must never prompt")
	}
	if opts.Members != 1 {
		t.Errorf("members = %d, want the default 1", opts.Members)
	}
}

func TestGather_FlagsProvided_NoPrompting(t *testing.T) {
	opts := scaffold.Options{Name: "demo", Members: 4}
	fp := &fakePrompter{}
	// Both inputs marked as set via flags -> prompter must not be called.
	if err := gather(&opts, changedSet("display-name", "members"), false, fp); err != nil {
		t.Fatalf("gather: %v", err)
	}
	if fp.called {
		t.Error("prompter was called despite all flags being provided")
	}
	if opts.Members != 4 {
		t.Errorf("members changed unexpectedly: %d", opts.Members)
	}
}

func TestGather_PromptsFillMissing(t *testing.T) {
	opts := scaffold.Options{Name: "demo", Template: scaffold.TemplateKubernetesReader, Members: 1}
	fp := &fakePrompter{textVal: "  Demo Crew ", intVal: 5}
	if err := gather(&opts, changedSet(), false, fp); err != nil {
		t.Fatalf("gather: %v", err)
	}
	if opts.DisplayName != "Demo Crew" || opts.Members != 5 {
		t.Errorf("prompted values not applied: %+v", opts)
	}
}

func TestCreateCommand_RequiresName(t *testing.T) {
	cmd := newCrewInitCommand(client.NewFactory())
	cmd.SetArgs([]string{})
	if err := cmd.Execute(); err == nil {
		t.Fatal("expected error when NAME is missing")
	}
}

// TestCreateCommand_ScaffoldsAndHints exercises the create RunE success path:
// scaffold files are written and the apply next-step hint is printed. Kept
// hermetic by pointing KUBECONFIG at an absent file so the catalog check fails
// closed (no warning) and the test never reaches a real cluster.
func TestCreateCommand_ScaffoldsAndHints(t *testing.T) {
	t.Setenv("KUBECONFIG", t.TempDir()+"/absent-kubeconfig")
	dir := t.TempDir()
	cmd := newCrewInitCommand(client.NewFactory())
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"demo", "--no-input", "--template", "kubernetes-reader", "--members", "2", "--dir", dir})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("create: %v", err)
	}
	want := "Next: (kubectl get moot demo >/dev/null 2>&1 || kubectl create -f " + dir + "/demo-moot.yaml) && kubectl wait --for=jsonpath='{.status.namespace}'=demo moot/demo --timeout=2m && kubectl apply -f " + dir + "/demo/access && kubectl kmoot apply -f " + dir + "/demo"
	if !strings.Contains(errBuf.String(), want) || strings.Contains(out.String(), "Next:") {
		t.Fatalf("the next step goes to stderr: want %q, got %q", want, errBuf.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "demo", "access", "rbac.yaml")); err != nil {
		t.Errorf("the bundle needs its RBAC in access/: %v", err)
	}
	moot, err := os.ReadFile(filepath.Join(dir, "demo-moot.yaml"))
	if err != nil || !strings.Contains(string(moot), "kind: Moot") || !strings.Contains(string(moot), "allowAnonymous: true") {
		t.Errorf("the try-out Moot is written beside the crew's directory: %v\n%s", err, moot)
	}
	if !strings.Contains(out.String(), filepath.Join(dir, "demo-moot.yaml")) {
		t.Errorf("the summary lists the Moot file:\n%s", out.String())
	}
}

// The editor files point at the schema the flag names, and a URL an editor cannot
// fetch is refused before anything is written.
func TestCreateCommand_SchemaURL(t *testing.T) {
	t.Setenv("KUBECONFIG", t.TempDir()+"/absent-kubeconfig")
	const mirror = "https://mirror.example.com/kubemoot_v1alpha1.json"
	dir := t.TempDir()
	cmd := newCrewInitCommand(client.NewFactory())
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"demo", "--no-input", "--dir", dir, "--schema-url", mirror})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("create: %v", err)
	}
	settings, err := os.ReadFile(filepath.Join(dir, "demo", ".vscode", "settings.json"))
	if err != nil || !strings.Contains(string(settings), mirror) || strings.Contains(string(settings), "github.com") {
		t.Errorf("settings.json does not point only at the mirror (%v): %s", err, settings)
	}

	bad := newCrewInitCommand(client.NewFactory())
	bad.SetOut(&bytes.Buffer{})
	bad.SetErr(&bytes.Buffer{})
	bad.SetArgs([]string{"other", "--no-input", "--dir", dir, "--schema-url", "not a url"})
	if err := bad.Execute(); err == nil || !strings.Contains(err.Error(), "--schema-url") {
		t.Fatalf("a bad --schema-url was accepted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "other")); !os.IsNotExist(err) {
		t.Errorf("a refused scaffold wrote files: %v", err)
	}
}

// The bundle binds its RBAC to a namespace, so -n decides it,
// and the hint applies to the same namespace.
func TestCreateCommand_BundleFollowsTheNamespaceFlag(t *testing.T) {
	t.Setenv("KUBECONFIG", t.TempDir()+"/absent-kubeconfig")
	dir := t.TempDir()
	f := client.NewFactory()
	team := "team-a"
	f.ConfigFlags.Namespace = &team
	cmd := newCrewInitCommand(f)
	var out bytes.Buffer
	cmd.SetOut(&out)
	var errBuf bytes.Buffer
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"demo", "--no-input", "--template", "kubernetes-reader", "--dir", dir})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("create: %v", err)
	}
	if !strings.Contains(errBuf.String(), "moot/team-a") {
		t.Errorf("want the next step to wait for the Moot team-a, got %q", errBuf.String())
	}
	crew, err := os.ReadFile(filepath.Join(dir, "demo", "crew.yaml"))
	if err != nil || !strings.Contains(string(crew), "namespace: team-a") {
		t.Errorf("the Crew must name its namespace team-a (err %v):\n%s", err, crew)
	}
	rbac, err := os.ReadFile(filepath.Join(dir, "demo", "access", "rbac.yaml"))
	if err != nil || !strings.Contains(string(rbac), "namespace: team-a") {
		t.Errorf("the RoleBinding must name team-a (err %v):\n%s", err, rbac)
	}
}

func TestExplicitNamespace(t *testing.T) {
	f := client.NewFactory()
	f.ConfigFlags.Namespace = nil
	if got := explicitNamespace(f); got != "" {
		t.Errorf("no namespace flag: got %q, want empty", got)
	}
	empty, set := "", "team-a"
	f.ConfigFlags.Namespace = &empty
	if got := explicitNamespace(f); got != "" {
		t.Errorf("empty -n: got %q, want empty", got)
	}
	f.ConfigFlags.Namespace = &set
	if got := explicitNamespace(f); got != "team-a" {
		t.Errorf("-n team-a: got %q", got)
	}
}

// Interactive gathering asks only for what no flag set, and stops at a prompt error.
func TestGather_AsksOnlyForUnsetInputs(t *testing.T) {
	opts := scaffold.Options{Name: "demo", Members: 2}
	fp := &fakePrompter{textVal: "Demo", intVal: 4}
	if err := gather(&opts, changedSet("members"), false, fp); err != nil {
		t.Fatalf("gather: %v", err)
	}
	if opts.Members != 2 || opts.DisplayName != "Demo" {
		t.Errorf("want members kept and the display name asked: %+v", opts)
	}
	failing := &fakePrompter{err: errors.New("interrupted")}
	if err := gather(&opts, changedSet(), false, failing); err == nil || err.Error() != "interrupted" {
		t.Errorf("want the prompt error, got %v", err)
	}
}

// The flags that fed Model objects are gone: a crew ships no models and names no
// model server, so --servers, --model-family, and the older --providers are
// unknown flags, and no models.yaml is written.
func TestCreateCommand_NoModelFlags(t *testing.T) {
	t.Setenv("KUBECONFIG", t.TempDir()+"/absent-kubeconfig")
	for _, flag := range []string{"--servers", "--model-family", "--providers"} {
		cmd := newCrewInitCommand(client.NewFactory())
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs([]string{"demo", "--no-input", flag, "x", "--dir", t.TempDir()})
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "unknown flag: "+flag) {
			t.Errorf("want %s rejected as an unknown flag, got %v", flag, err)
		}
	}
	dir := t.TempDir()
	cmd := newCrewInitCommand(client.NewFactory())
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"demo", "--no-input", "--dir", dir})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "demo", "models.yaml")); !os.IsNotExist(err) {
		t.Errorf("a crew ships no models.yaml: %v", err)
	}
}

func TestCreateCommand_RejectsTooManyMembers(t *testing.T) {
	t.Setenv("KUBECONFIG", t.TempDir()+"/absent-kubeconfig")
	cmd := newCrewInitCommand(client.NewFactory())
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"demo", "--no-input", "--template", "kubernetes-reader", "--members", "6", "--dir", t.TempDir()})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "1 to 5") {
		t.Fatalf("want a 1 to 5 members error, got %v", err)
	}
}

func TestCreateCommand_HelpListsTheSpecialists(t *testing.T) {
	long := newCrewInitCommand(client.NewFactory()).Long
	for _, key := range []string{"1. workloads", "2. events", "3. networking", "4. config", "5. reviewer"} {
		if !strings.Contains(long, key) {
			t.Errorf("help lacks %q:\n%s", key, long)
		}
	}
}

func TestCreateCommand_ChartHintsHelm(t *testing.T) {
	t.Setenv("KUBECONFIG", t.TempDir()+"/absent-kubeconfig")
	dir := t.TempDir()
	cmd := newCrewInitCommand(client.NewFactory())
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"demo", "--chart", "--no-input", "--template", "kubernetes-reader", "--members", "1", "--dir", dir})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("create: %v", err)
	}
	want := "Next: (kubectl get moot demo >/dev/null 2>&1 || kubectl create -f " + dir + "/demo-moot.yaml) && kubectl wait --for=jsonpath='{.status.namespace}'=demo moot/demo --timeout=2m && helm upgrade --install demo " + dir + "/demo --namespace demo"
	if !strings.Contains(errBuf.String(), want) {
		t.Fatalf("want %q, got %q", want, errBuf.String())
	}
}

// --display-name lands on the Crew and the chart, and the summary names both names.
func TestCreateCommand_DisplayName(t *testing.T) {
	t.Setenv("KUBECONFIG", t.TempDir()+"/absent-kubeconfig")
	dir := t.TempDir()
	cmd := newCrewInitCommand(client.NewFactory())
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"team-health-guide", "--display-name", "Team Health Guide", "--chart", "--no-input", "--dir", dir})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("create: %v", err)
	}
	if !strings.Contains(out.String(), `Scaffolded crew "Team Health Guide" (team-health-guide)`) {
		t.Errorf("the summary names the display name and the technical name: %q", out.String())
	}
	for _, file := range []string{"Chart.yaml", "templates/crew.yaml"} {
		body, err := os.ReadFile(filepath.Join(dir, "team-health-guide", file))
		if err != nil || !strings.Contains(string(body), `kubemoot.ai/display-name: "Team Health Guide"`) {
			t.Errorf("%s lacks the display name (err %v):\n%s", file, err, body)
		}
	}
}

func TestCreateCommand_RefusesBadNames(t *testing.T) {
	cases := map[string][]string{
		"lowercase letters, digits and hyphens": {"Homelab Guide"},
		"one line":                              {"demo", "--display-name", "two\nlines"},
		"keep it to 36":                         {strings.Repeat("a", 37)},
	}
	for want, args := range cases {
		t.Setenv("KUBECONFIG", t.TempDir()+"/absent-kubeconfig")
		cmd := newCrewInitCommand(client.NewFactory())
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs(append(args, "--no-input", "--dir", t.TempDir()))
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: want an error saying %q, got %v", args, want, err)
		}
	}
}

// Without --display-name the Crew's display name is its technical name.
func TestCreateCommand_DisplayNameDefaultsToName(t *testing.T) {
	t.Setenv("KUBECONFIG", t.TempDir()+"/absent-kubeconfig")
	dir := t.TempDir()
	cmd := newCrewInitCommand(client.NewFactory())
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"demo", "--no-input", "--dir", dir})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("create: %v", err)
	}
	body, err := os.ReadFile(filepath.Join(dir, "demo", "crew.yaml"))
	if err != nil || !strings.Contains(string(body), `kubemoot.ai/display-name: "demo"`) {
		t.Errorf("crew.yaml must default the display name to demo (err %v):\n%s", err, body)
	}
	if !strings.Contains(out.String(), `Scaffolded crew "demo" (`) {
		t.Errorf("summary: %q", out.String())
	}
}

func TestAskDisplayName_PassesThePromptError(t *testing.T) {
	opts := scaffold.Options{Name: "demo"}
	if err := askDisplayName(&opts, &fakePrompter{err: errors.New("interrupted")}); err == nil {
		t.Fatal("want the prompt error")
	}
	if opts.DisplayName != "" {
		t.Errorf("a failed prompt must leave the display name unset, got %q", opts.DisplayName)
	}
}

func TestCrewNamed(t *testing.T) {
	if got := crewNamed(scaffold.Options{Name: "demo"}); got != `"demo"` {
		t.Errorf("no display name: %s", got)
	}
	if got := crewNamed(scaffold.Options{Name: "demo", DisplayName: "demo"}); got != `"demo"` {
		t.Errorf("display name equal to the name: %s", got)
	}
	if got := crewNamed(scaffold.Options{Name: "demo", DisplayName: "Demo Crew"}); got != `"Demo Crew" (demo)` {
		t.Errorf("display name: %s", got)
	}
}

// --moot names the project: the Moot, its namespace and the namespace every manifest names.
func TestCrewInit_MootFlagNamesTheNamespace(t *testing.T) {
	t.Setenv("KUBECONFIG", t.TempDir()+"/absent-kubeconfig")
	dir := t.TempDir()
	team := "ignored"
	f := client.NewFactory()
	f.ConfigFlags.Namespace = &team
	cmd := newCrewInitCommand(f)
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"demo", "--no-input", "--moot", "team-b", "--dir", dir})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	crew, _ := os.ReadFile(filepath.Join(dir, "demo", "crew.yaml"))
	if !strings.Contains(string(crew), "namespace: team-b") || strings.Contains(string(crew), "ignored") {
		t.Errorf("--moot must win over -n:\n%s", crew)
	}
	moot, _ := os.ReadFile(filepath.Join(dir, "demo-moot.yaml"))
	if !strings.Contains(string(moot), "name: team-b") {
		t.Errorf("the Moot is named team-b:\n%s", moot)
	}
}

// A bad name or Moot is a usage error, refused before anything is written.
func TestCrewInit_InvalidNamesAreUsageErrors(t *testing.T) {
	for _, args := range [][]string{{"Bad_Name"}, {"demo", "--moot", "Not A Label"}, {"demo", "--members", "9"}} {
		dir := t.TempDir()
		cmd := newCrewInitCommand(client.NewFactory())
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs(append(args, "--no-input", "--dir", dir))
		err := cmd.Execute()
		if err == nil || !isUsageError(err) {
			t.Errorf("%v: want a usage error, got %v", args, err)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Errorf("%v: a refused scaffold wrote files", args)
		}
	}
}

// kubectl kmoot create still scaffolds, hidden, and says on stderr that crew init replaces it.
func TestCreateAlias_IsHiddenDeprecatedAndWorks(t *testing.T) {
	t.Setenv("KUBECONFIG", t.TempDir()+"/absent-kubeconfig")
	dir := t.TempDir()
	cmd := newCreateAliasCommand(client.NewFactory())
	if !cmd.Hidden {
		t.Error("the deprecated alias must be hidden from help")
	}
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"demo", "--no-input", "--dir", dir})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(errBuf.String(), "deprecated"); n != 1 || !strings.Contains(errBuf.String(), "kubectl kmoot crew init NAME") {
		t.Errorf("want one deprecation line pointing at crew init, got %q", errBuf.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "demo", "crew.yaml")); err != nil {
		t.Errorf("the alias must still scaffold: %v", err)
	}
}

func initCmd(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	t.Setenv("KUBECONFIG", t.TempDir()+"/absent-kubeconfig")
	cmd := newCrewInitCommand(client.NewFactory())
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs(args)
	err = cmd.Execute()
	return out.String(), errBuf.String(), err
}

// A new crew is one coordinator, and the output says how to add agents.
func TestCrewInit_DefaultsToOneCoordinator(t *testing.T) {
	dir := t.TempDir()
	out, errOut, err := initCmd(t, "demo", "--no-input", "--dir", dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "(one coordinator)") {
		t.Errorf("summary: %q", out)
	}
	for _, want := range []string{"kubectl kmoot apply -f " + dir + "/demo", "kubectl kmoot agent add NAME --crew " + dir + "/demo", "kubectl kmoot crew wait demo", "apply -f " + dir + "/demo again"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("the next step lacks %q: %q", want, errOut)
		}
	}
	if strings.Contains(errOut, "access") {
		t.Errorf("a coordinator crew has no access/ to apply: %q", errOut)
	}
	agents, _ := os.ReadFile(filepath.Join(dir, "demo", "agents.yaml"))
	if strings.Count(string(agents), "kind: Agent") != 1 {
		t.Errorf("want one Agent:\n%s", agents)
	}
	if _, err := os.Stat(filepath.Join(dir, "demo", "access")); err == nil {
		t.Error("a coordinator crew writes no access/")
	}
}

func TestCrewInit_MembersNeedTheKubernetesReader(t *testing.T) {
	_, _, err := initCmd(t, "demo", "--no-input", "--members", "3", "--dir", t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "--template=kubernetes-reader") || exitCode(err) != 2 {
		t.Errorf("members on the default template: %v (exit %d)", err, exitCode(err))
	}
	_, _, err = initCmd(t, "demo", "--no-input", "--template", "bogus", "--dir", t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "unknown template") || exitCode(err) != 2 {
		t.Errorf("an unknown template: %v (exit %d)", err, exitCode(err))
	}
}

func TestCrewInit_KubernetesReaderDefaultsToOneSpecialist(t *testing.T) {
	dir := t.TempDir()
	out, _, err := initCmd(t, "demo", "--no-input", "--template=kubernetes-reader", "--dir", dir)
	if err != nil || !strings.Contains(out, "1 agent(s) beside the coordinator") {
		t.Errorf("%v %q", err, out)
	}
}

// Interactive init asks for the display name and no longer for a number of specialists.
func TestGather_DoesNotAskForSpecialistsOfACoordinatorCrew(t *testing.T) {
	opts := scaffold.Options{Name: "demo", Template: scaffold.TemplateCoordinator}
	fp := &fakePrompter{textVal: "Demo", intVal: 5}
	if err := gather(&opts, changedSet(), false, fp); err != nil {
		t.Fatal(err)
	}
	if opts.Members != 0 || opts.DisplayName != "Demo" {
		t.Errorf("options: %+v", opts)
	}
}

func TestCrewInit_InteractiveSaysTheCrewAnswersFromItsCoordinator(t *testing.T) {
	// A person at a terminal (the injected stdin stands for one) sees the intro; a script does not.
	cmd := newCrewInitCommand(client.NewFactory())
	var errBuf bytes.Buffer
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&errBuf)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs([]string{"demo", "--display-name", "Demo", "--dir", t.TempDir()})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errBuf.String(), "answers from its own knowledge until you add agents") {
		t.Errorf("stderr: %q", errBuf.String())
	}
	_, errOut, err := runWithStdin(t, newCrewInitCommand(client.NewFactory()), "demo", "--display-name", "Demo", "--dir", t.TempDir())
	if err != nil || strings.Contains(errOut, "answers from its own knowledge until you add agents") {
		t.Errorf("without a terminal: %v, stderr %q", err, errOut)
	}
}

// --archetype names the CrewArchetype (default panel) and lands in the Crew's spec.archetype.name; --template
// picks the shape.
func TestCrewInit_ArchetypeNamesTheCrewArchetype(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "panel"},
		{[]string{"--archetype", "my-panel"}, "my-panel"},
		{[]string{"--archetype=my-panel", "--template", "kubernetes-reader"}, "my-panel"},
	} {
		dir := t.TempDir()
		args := append([]string{"demo", "--no-input", "--dir", dir}, tc.args...)
		if _, _, err := initCmd(t, args...); err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		crew, err := os.ReadFile(filepath.Join(dir, "demo", "crew.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(crew), "  archetype:\n    name: "+tc.want+"\n") || strings.Contains(string(crew), "archetypeRef") {
			t.Errorf("%v: the Crew must name archetype %s as a map:\n%s", tc.args, tc.want, crew)
		}
	}
}

func TestCrewInit_ArchetypeIsValidatedAndTheOldMeaningIsGone(t *testing.T) {
	for _, bad := range []string{"Not_DNS", "-x", "has space", "kubernetes-reader", "coordinator"} {
		_, _, err := initCmd(t, "demo", "--no-input", "--archetype", bad, "--dir", t.TempDir())
		if err == nil || exitCode(err) != 2 {
			t.Errorf("--archetype %q: %v (exit %d)", bad, err, exitCode(err))
		}
	}
	_, _, err := initCmd(t, "demo", "--no-input", "--archetype", "kubernetes-reader", "--dir", t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "--template=kubernetes-reader") {
		t.Errorf("the old meaning must point at --template: %v", err)
	}
}

func TestCrewInit_TemplateAndArchetypeFlagsAreDeclared(t *testing.T) {
	cmd := newCrewInitCommand(client.NewFactory())
	if f := cmd.Flags().Lookup("archetype"); f == nil || f.DefValue != scaffold.DefaultArchetype || !strings.Contains(f.Usage, "CrewArchetype") {
		t.Errorf("--archetype: %+v", f)
	}
	if f := cmd.Flags().Lookup("template"); f == nil || !strings.Contains(f.Usage, scaffold.TemplateKubernetesReader) {
		t.Errorf("--template: %+v", f)
	}
	if strings.Contains(cmd.Long, "--archetype=kubernetes-reader") || strings.Contains(cmd.Example, "--archetype=kubernetes-reader") || strings.Contains(cmd.Example, "--archetype kubernetes-reader") {
		t.Error("the help still teaches --archetype as the shape")
	}
}

// The template flag completes to the two scaffold shapes.
func TestCrewInit_TemplateCompletes(t *testing.T) {
	cmd := newCrewInitCommand(client.NewFactory())
	fn, ok := cmd.GetFlagCompletionFunc("template")
	if !ok {
		t.Fatal("--template has no completion")
	}
	got, _ := fn(cmd, nil, "")
	if strings.Join(got, ",") != "coordinator,kubernetes-reader" {
		t.Errorf("completions = %v", got)
	}
	if _, ok := cmd.GetFlagCompletionFunc("archetype"); ok {
		t.Error("--archetype names a cluster's archetype, so it offers no fixed completions")
	}
}
