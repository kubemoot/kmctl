package scaffold

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/kubemoot/kmoot/internal/manifest"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata/golden")

// goldenCases are the scaffolds kept byte for byte in testdata/golden, so a change
// to any template shows up as a reviewable diff of what users get.
var goldenCases = map[string]Options{
	"coordinator-bundle": {Name: "hello"},
	"coordinator-chart":  {Name: "hello", Chart: true},
	"chart-1":            {Name: "hello", Members: 1, Chart: true},
	"chart-5":            {Name: "hello", Members: 5, Chart: true},
	"bundle-1":           {Name: "hello", Members: 1},
	// A named CrewArchetype in the Crew's spec.archetype.
	"coordinator-archetype": {Name: "hello", Archetype: "my-panel"},
	// With a display name: the Crew's annotation, the chart's annotation, and the README title.
	"chart-display":  {Name: "team-health-guide", DisplayName: "Team Health Guide", Members: 1, Chart: true},
	"bundle-display": {Name: "lab-ops-crew-2", DisplayName: `Lab-Ops "Crew" #2`, Members: 1},
}

func TestGenerate_Golden(t *testing.T) {
	for name, o := range goldenCases {
		t.Run(name, func(t *testing.T) {
			files, err := Generate(o)
			if err != nil {
				t.Fatalf("Generate: %v", err)
			}
			root := filepath.Join("testdata", "golden", name)
			if *update {
				// Start from an empty tree, so a file no longer generated goes away.
				if err := os.RemoveAll(root); err != nil {
					t.Fatal(err)
				}
			}
			for rel, content := range files {
				assertGolden(t, filepath.Join(root, filepath.FromSlash(rel)), content)
			}
			assertNoExtraGolden(t, root, files)
		})
	}
}

func TestGenerateMoot_Golden(t *testing.T) {
	text, err := GenerateMoot(Options{Name: "hello", Members: 1})
	if err != nil {
		t.Fatal(err)
	}
	assertGolden(t, filepath.Join("testdata", "golden", "hello-moot.yaml"), text)
}

// assertGolden compares got with the golden file at path, after rewriting the file
// with got when the test runs with -update.
func assertGolden(t *testing.T, path, got string) {
	t.Helper()
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("missing golden %s (run go test ./internal/scaffold -update): %v", path, err)
	}
	if string(want) != got {
		t.Errorf("%s differs from its golden file; run go test ./internal/scaffold -update and review the diff", path)
	}
}

func assertNoExtraGolden(t *testing.T, root string, files map[string]string) {
	t.Helper()
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		if _, ok := files[filepath.ToSlash(rel)]; !ok {
			t.Errorf("golden file %s is no longer generated", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// helmGolden are the chart-1 scaffold as helm renders it into namespace team-a, for
// each value of access.clusterWide, kept byte for byte so the switch's effect on the
// prompts and the RBAC shows as a reviewable diff.
var helmGolden = map[string][]string{
	"namespaced.yaml":   nil,
	"cluster-wide.yaml": {"--set", "access.clusterWide=true"},
}

func TestChart_HelmRenderedGolden(t *testing.T) {
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm is not on PATH")
	}
	dir := t.TempDir()
	o := goldenCases["chart-1"]
	o.OutputDir = dir
	if _, err := Write(o); err != nil {
		t.Fatal(err)
	}
	for file, extra := range helmGolden {
		t.Run(file, func(t *testing.T) {
			got := helmTemplate(t, helm, filepath.Join(dir, o.Name), extra)
			assertGolden(t, filepath.Join("testdata", "golden", "helm", file), got)
		})
	}
}

// The chart renders with the real helm when it is installed: a Role by default,
// a ClusterRole with access.clusterWide, and the release namespace in the binding only; the prompts name none.
func TestChart_HelmRenders(t *testing.T) {
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm is not on PATH")
	}
	dir := t.TempDir()
	if _, err := Write(Options{Name: "hello", Members: MaxMembers, OutputDir: dir, Chart: true}); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		extra  []string
		prompt string // how the prompts name the release namespace
	}{
		"Role":        {nil, "ALWAYS pass that namespace to every tool that takes a namespace"},
		"ClusterRole": {[]string{"--set", "access.clusterWide=true"}, "ASSERT this crew reads every namespace in the cluster"},
	}
	for kind, c := range cases {
		extra := c.extra
		out := helmTemplate(t, helm, filepath.Join(dir, "hello"), extra)
		kinds := kindCounts(t, out)
		if kinds[kind] != 1 || kinds[kind+"Binding"] != 1 {
			t.Errorf("%v: want one %s and its binding, got %v", extra, kind, kinds)
		}
		if !strings.Contains(out, c.prompt) || !strings.Contains(out, "namespace: team-a") {
			t.Errorf("%v: the scope rule must render and the release namespace must reach the binding", extra)
		}
		if strings.Contains(out, "the namespace team-a") || strings.Contains(out, `namespace "team-a"`) {
			t.Errorf("%v: the prompts must not name the release namespace", extra)
		}
	}
}

// The chart deploys its fitness files as a ConfigMap, built by Helm from fitness/.
func TestChart_HelmDeploysItsScenarios(t *testing.T) {
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm is not on PATH")
	}
	dir := t.TempDir()
	if _, err := Write(Options{Name: "hello", Members: 2, OutputDir: dir, Chart: true}); err != nil {
		t.Fatal(err)
	}
	fitness, err := os.ReadFile(filepath.Join(dir, "hello", "fitness", "fitness.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	out := helmTemplate(t, helm, filepath.Join(dir, "hello"), []string{"--show-only", "templates/fitness-scenarios.yaml"})
	if cm := scenariosConfigMap(t, out, "hello"); cm.data["fitness.yaml"] != string(fitness) || len(cm.data) != 1 {
		t.Errorf("the ConfigMap must hold exactly fitness/fitness.yaml, got keys %d", len(cm.data))
	}
}

// helmTemplate renders the chart into namespace team-a.
func helmTemplate(t *testing.T, helm, chart string, extra []string) string {
	t.Helper()
	args := append([]string{"template", "hello", chart, "--namespace", "team-a"}, extra...)
	out, err := exec.Command(helm, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("helm %v: %v\n%s", args, err, out)
	}
	return normalizeHelmOutput(string(out))
}

// blankBeforeSeparator matches the blank lines helm 4 leaves between a rendered
// template and the next document separator, which helm 3 omits.
var blankBeforeSeparator = regexp.MustCompile(`\n(?:[ \t]*\n)+---`)

// normalizeHelmOutput drops the blank lines before each "---" separator, so the helm
// goldens compare the rendered manifests, not the layout of whichever helm renders them.
func normalizeHelmOutput(s string) string {
	return blankBeforeSeparator.ReplaceAllString(s, "\n---")
}

func TestNormalizeHelmOutput(t *testing.T) {
	helm3 := "# Source: a.yaml\nkind: A\n---\n# Source: b.yaml\nkind: B\n"
	cases := map[string]struct{ in, want string }{
		"helm 3 layout is unchanged":           {helm3, helm3},
		"helm 4 blank line before separator":   {"# Source: a.yaml\nkind: A\n\n---\n# Source: b.yaml\nkind: B\n", helm3},
		"several blank and whitespace lines":   {"kind: A\n\n  \n\t\n---\nkind: B\n", "kind: A\n---\nkind: B\n"},
		"blank line inside a document is kept": {"kind: A\n\nspec: {}\n---\nkind: B\n", "kind: A\n\nspec: {}\n---\nkind: B\n"},
		"no separator":                         {"kind: A\n\n", "kind: A\n\n"},
		"empty":                                {"", ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if got := normalizeHelmOutput(c.in); got != c.want {
				t.Errorf("normalizeHelmOutput(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func kindCounts(t *testing.T, yaml string) map[string]int {
	t.Helper()
	objs, err := manifest.Decode(strings.NewReader(yaml))
	if err != nil {
		t.Fatalf("helm output is not YAML: %v", err)
	}
	kinds := map[string]int{}
	for _, o := range objs {
		kinds[o.GetKind()]++
	}
	return kinds
}
