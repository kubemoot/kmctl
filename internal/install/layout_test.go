package install

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"k8s.io/apimachinery/pkg/runtime"
)

var updateGolden = flag.Bool("update-install", false, "rewrite the golden files of the install screens")

// screenRig is an install onto a new kind cluster with the host Ollama, with a fixed command name and question
// order, drawn at a width. The Crew carries the example questions of the second test.
func screenRig(t *testing.T, width int, objs []runtime.Object, failHelm ...bool) *installRig {
	t.Helper()
	o := &ollamaFake{tags: []string{"qwen3:8b", "nomic-embed-text:latest"}}
	rig := newRig(t, "ollama-host", depsOpts{http: o, respond: func(c call) (string, error) {
		if c.Name == "kind" && len(c.Args) > 0 && c.Args[0] == "version" {
			return "kind v0.33.0 go1.26 linux/amd64", nil
		}
		if len(failHelm) > 0 && failHelm[0] && isHelmInstall(c) {
			return "", errors.New("Error: INSTALLATION FAILED: the server could not find the requested resource")
		}
		return "", nil
	}, accel: map[string]string{"nvidia-smi": smi5070}, embedModel: "nomic-embed-text",
		cluster: newTestCluster(t, clusterOpts{objects: objs})})
	rig.width = width
	// fixed relative directories, so the length of a path (and so a wrapped line) is the same on every machine
	base := filepath.Join("testdata", "golden-run")
	rig.ConfigDir, rig.StateDir = filepath.Join(base, "config"), filepath.Join(base, "state")
	for _, d := range []string{rig.ConfigDir, rig.StateDir} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	rig.Command = func() string { return "kubectl kmoot" }
	rig.Perm = func(n int) []int {
		order := make([]int, n)
		for i := range order {
			order[i] = i
		}
		return order
	}
	return rig
}

func screenOptions(extra func(*Options)) Options {
	o := Options{NewKind: true, ModelServer: "host", Model: "qwen3:8b", Yes: true, Version: "0.99.0"}
	if extra != nil {
		extra(&o)
	}
	return o
}

func checkGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *updateGolden {
		if err := os.WriteFile(path, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("no golden file (run with -update-install): %v", err)
	}
	if string(want) != got {
		t.Errorf("%s differs from its golden file; got:\n%s\nwant:\n%s", name, got, want)
	}
}

func TestPlanScreenGolden(t *testing.T) {
	for _, width := range []int{80, 140} {
		rig := screenRig(t, width, readyObjects("ollama-host"))
		expect(t, rig.install("", screenOptions(func(o *Options) { o.DryRun = true })) == nil, "dry run failed")
		checkGolden(t, fmt.Sprintf("plan-%d.golden", width), rig.fixed(rig.out.String()))
	}
}

// endScreen is what the install prints after its last step, at a width.
func endScreen(t *testing.T, width int) string {
	t.Helper()
	annotation := `["` + cookieQuestion + `", "` + shipQuestion + `", "A third question?", "A fourth question?"]`
	rig := screenRig(t, width, annotateCrew(readyObjects("ollama-host"), annotation))
	expect(t, rig.install("", screenOptions(nil)) == nil, "install failed\n%s", rig.out)
	out := rig.out.String()
	if !strings.Contains(out, "\n\u2500\u2500 Kubemoot 0.99.0 is installed") {
		t.Fatalf("no end screen:\n%s", out)
	}
	return rig.fixed(out[strings.Index(out, "\n\u2500\u2500 Kubemoot 0.99.0 is installed"):])
}

func TestEndScreenGolden(t *testing.T) {
	skipLinuxCommandsOnWindowsHost(t)
	for _, width := range []int{80, 100, 140} {
		checkGolden(t, fmt.Sprintf("end-%d.golden", width), endScreen(t, width))
	}
}

func TestEndScreenKeepsCommandsWholeAndLabelsAligned(t *testing.T) {
	out := endScreen(t, 60)
	for _, cmd := range []string{
		"       kubectl kmoot --context kind-kubemoot conversation ask hello '" + cookieQuestion + "' -n hello",
		"       kubectl --context kind-kubemoot port-forward -n kubemoot svc/kubemoot-operator-dashboard 8080:80",
		"       kubectl kmoot uninstall --context kind-kubemoot",
	} {
		expectContains(t, out, "\n"+cmd+"\n")
	}
	for _, l := range strings.Split(out, "\n") {
		if utf8.RuneCountInString(l) > 59 && !strings.HasPrefix(l, "       ") {
			t.Errorf("a line that is not a command is wider than the terminal: %q", l)
		}
	}
	rows := []string{"  Context  ", "  Models   ", "  Record   "}
	for _, r := range rows {
		expectContains(t, out, "\n"+r)
	}
}

func TestPlanLabelsAlignInOneColumnAndValuesHangUnderTheValue(t *testing.T) {
	rig := screenRig(t, 70, readyObjects("ollama-host"))
	expect(t, rig.install("", screenOptions(func(o *Options) { o.DryRun = true })) == nil, "dry run failed")
	out := rig.out.String()
	section := out[strings.Index(out, "What the install will do"):]
	section = section[strings.Index(section, "\n\n")+2:]
	section = "\n" + section[:strings.Index(section, "\n\n")+1]
	labels := []string{"Mode", "Model server", "Cluster memory", "Model file", "Left out", "kmoot", "Where", "Kubernetes", "Tools", "Accelerator", "Model", "Embeddings", "Installs"}
	column := strings.Index(strings.Split(section, "\n")[1], "a new kind")
	for _, l := range strings.Split(section, "\n")[1:] {
		if l != "" {
			checkRowLine(t, l, labels, column)
		}
	}
	expect(t, column > 0, "no rows found:\n%s", section)
	expectContains(t, flatten(section), "Embeddings nomic-embed-text (expected; confirmed at install")
}

// checkRowLine holds a line of a section to the column: a row starts its value there, a wrapped value hangs there.
func checkRowLine(t *testing.T, l string, labels []string, column int) {
	t.Helper()
	trimmed := strings.TrimLeft(l, " ")
	for _, label := range labels {
		if strings.HasPrefix(trimmed, label+" ") && len(l)-len(trimmed) == 2 {
			at := len(l) - len(strings.TrimLeft(trimmed[len(label):], " "))
			expect(t, at == column, "value starts at %d, not %d: %q", at, column, l)
			return
		}
	}
	expect(t, len(l)-len(trimmed) == column, "a wrapped value hangs at %d, not under the value column %d: %q", len(l)-len(trimmed), column, l)
}

func TestInstallOutputHasNoBoxesAndNoWarningLines(t *testing.T) {
	for name, opts := range map[string]Options{
		"plan":    screenOptions(func(o *Options) { o.DryRun = true }),
		"install": screenOptions(nil),
		"opt-ins": screenOptions(func(o *Options) {
			o.DryRun, o.AllowUnsigned, o.Version, o.Source, o.Manifests = true, true, "0.98.0-rc.5", "oci://harbor.test/kubemoot", mustAbs(t, "testdata/manifests")
		}),
	} {
		rig := screenRig(t, 100, readyObjects("ollama-host"))
		err := rig.install("", opts)
		expect(t, err == nil, "%s failed: %v", name, err)
		expectAbsent(t, rig.out.String(), "\u256d", "\u2570", "+---", "WARNING", "\x1b[")
	}
}

func TestOptInsAreRowsOfOneShortLineEach(t *testing.T) {
	rig := screenRig(t, 100, readyObjects("ollama-host"))
	err := rig.install("", screenOptions(func(o *Options) {
		o.DryRun, o.AllowUnsigned, o.Version, o.Source, o.Manifests = true, true, "0.98.0-rc.5", "oci://harbor.test/kubemoot", mustAbs(t, "testdata/manifests")
	}))
	expect(t, err == nil, "dry run failed: %v", err)
	out := rig.out.String()
	expectContains(t, out, "  Not verified  --source: charts and images from harbor.test, not the public release\n                --manifests: ", "\n                --allow-unsigned: the manifests' signature is not verified")
}

func mustAbs(t *testing.T, p string) string {
	t.Helper()
	abs, err := filepath.Abs(p)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

// fixed replaces the temporary directories of a run with fixed names, so a golden file does not change.
func (r *installRig) fixed(out string) string {
	// The separator after a directory is the host's; the goldens are written with "/".
	return strings.NewReplacer(r.StateDir+string(filepath.Separator), "STATE_DIR/", r.ConfigDir+string(filepath.Separator), "CONFIG_DIR/",
		r.StateDir, "STATE_DIR", r.ConfigDir, "CONFIG_DIR").Replace(out)
}

// skipLinuxCommandsOnWindowsHost skips a golden that prints a command with a path in it. The goldens are a Linux
// user's screen (the rig's GOOS is linux), but on a Windows host filepath builds the path with backslashes, which the
// Linux quoting then quotes: a screen no real machine shows. The Windows form is covered by selfcmd's tests.
func skipLinuxCommandsOnWindowsHost(t *testing.T) {
	t.Helper()
	if filepath.Separator == '\\' {
		t.Skip("a Windows host cannot build the Linux paths this golden prints")
	}
}

// sectionRules are the titles of the sections of a whole install, in order; each opens with a rule.
func TestEverySectionOpensWithATitledRuleAndOneBlankLineSeparatesThem(t *testing.T) {
	rig := screenRig(t, 100, readyObjects("ollama-host"))
	expect(t, rig.install("", screenOptions(nil)) == nil, "install failed")
	lines := strings.Split(rig.out.String(), "\n")
	var rules []int
	for i, l := range lines {
		if strings.HasPrefix(l, "\u2500\u2500 ") {
			rules = append(rules, i)
			expect(t, utf8.RuneCountInString(l) == 99, "the rule is the width of the terminal, less one: %d %q", utf8.RuneCountInString(l), l)
		}
	}
	titles := []string{"Kubemoot Installer", "Checking this machine", "Your choices", "What the install will do", "Installing", "Kubemoot 0.99.0 is installed (kind-kubemoot)", "Next steps"}
	expect(t, len(rules) == len(titles), "%d rules for %d sections:\n%s", len(rules), len(titles), rig.out)
	for i, at := range rules {
		expectContains(t, lines[at], "\u2500\u2500 "+titles[i])
		expect(t, at > 0 && lines[at-1] == "" && (at < 2 || lines[at-2] != ""), "one blank line before %q", lines[at])
	}
	expectAbsent(t, rig.out.String(), "\n\n\n")
}

func TestRulesFallBackToHyphensAndPlainOutputUsesEightyColumns(t *testing.T) {
	rig := screenRig(t, 0, readyObjects("ollama-host"))
	expect(t, rig.install("", screenOptions(func(o *Options) { o.DryRun = true })) == nil, "dry run failed")
	for _, l := range strings.Split(rig.out.String(), "\n") {
		if strings.HasPrefix(l, "\u2500\u2500 ") {
			expect(t, utf8.RuneCountInString(l) == 80, "a rule is 80 columns without a terminal: %d", utf8.RuneCountInString(l))
		}
	}
	u := &UI{Out: rig.out, ASCII: true, width: 50}
	rule := u.rule("Next steps")
	expect(t, strings.HasPrefix(rule, "-- Next steps -") && utf8.RuneCountInString(rule) == 49 && !strings.Contains(rule, "\u2500"), "ascii rule: %q", rule)
}

// installTrail is the part of the output from the "Installing" rule on, with the paths made stable.
func installTrail(t *testing.T, width int, ascii bool, failAt string) string {
	t.Helper()
	rig := screenRig(t, width, readyObjects("ollama-host"), failAt != "")
	rig.ascii = ascii
	err := rig.install("", screenOptions(nil))
	expect(t, (err != nil) == (failAt != ""), "install error %v for failAt %q", err, failAt)
	out := rig.out.String()
	at := strings.Index(out, "Installing "+strings.Repeat("\u2500", 3))
	if ascii {
		at = strings.Index(out, "-- Installing ---")
	}
	if at < 0 {
		t.Fatalf("no Installing section:\n%s", out)
	}
	return rig.fixed(out[at:])
}

func TestTrailGolden(t *testing.T) {
	skipLinuxCommandsOnWindowsHost(t)
	for _, width := range []int{80, 100, 140} {
		checkGolden(t, fmt.Sprintf("trail-%d.golden", width), installTrail(t, width, false, ""))
		checkGolden(t, fmt.Sprintf("trail-ascii-%d.golden", width), installTrail(t, width, true, ""))
		checkGolden(t, fmt.Sprintf("trail-failed-%d.golden", width), installTrail(t, width, false, "helm"))
	}
}

// Every finished step ends with its time in the same column: two columns short of the rule's end.
func TestTrailTimesShareOneColumnAndFailureIsFramed(t *testing.T) {
	for _, width := range []int{80, 100, 140} {
		out := installTrail(t, width, false, "")
		end := min(width, ruleMax) - 2
		done := 0
		for _, l := range strings.Split(out, "\n") {
			if strings.HasPrefix(l, "  \u25c7  ") {
				done++
				expect(t, utf8.RuneCountInString(l) == end, "width %d: time ends at column %d, got %d: %q", width, end, utf8.RuneCountInString(l), l)
			}
		}
		expect(t, done >= 5, "finished steps: %d", done)
		expectContains(t, out, "  \u250c  Kubemoot 0.99.0 into kind-kubemoot\n  \u2502\n", "\n  \u2502\n  \u2514  Installed in ")
	}
	failed := installTrail(t, 100, false, "helm")
	expectContains(t, failed, "  \u25b2  ", "\n  \u2502  ", "\n  \u2514  Install stopped at step ")
	expectAbsent(t, failed, "Installed in", "Step ")
}

// isHelmInstall is a call that installs or upgrades a Helm release.
func isHelmInstall(c call) bool {
	return c.Name == "helm" && len(c.Args) > 0 && (c.Args[0] == "install" || c.Args[0] == "upgrade")
}

func TestTitleRuleHoldsTheVersionAtItsRightEnd(t *testing.T) {
	for _, ascii := range []bool{false, true} {
		var buf strings.Builder
		u := &UI{Out: &buf, Plain: true, ASCII: ascii, width: 100}
		u.Title("Kubemoot Installer", "kmoot dev", "Installs Kubemoot.")
		lines := strings.Split(buf.String(), "\n")
		rule := lines[1]
		expect(t, utf8.RuneCountInString(rule) == 99, "rule width %d: %q", utf8.RuneCountInString(rule), rule)
		dash := map[bool]string{false: "─", true: "-"}[ascii]
		expect(t, strings.HasPrefix(rule, strings.Repeat(dash, 2)+" Kubemoot Installer "+dash) && strings.HasSuffix(rule, " kmoot dev "+strings.Repeat(dash, 2)), "rule: %q", rule)
		expect(t, lines[2] == "" && lines[3] == "  Installs Kubemoot.", "one blank line, then the summary: %q", lines)
	}
}

// A flag answers a question: its answer shows as an aligned row in the choices section, and no question is shown.
func TestChoicesSectionShowsFlagAnswersAsAlignedRows(t *testing.T) {
	rig := screenRig(t, 100, readyObjects("ollama-host"))
	expect(t, rig.install("", screenOptions(func(o *Options) { o.DryRun = true })) == nil, "dry run failed")
	out := rig.out.String()
	section := out[strings.Index(out, "Your choices"):]
	section = section[:strings.Index(section, "What the install will do")]
	for _, label := range []string{"Where         ", "Model server  ", "Model         "} {
		expectContains(t, section, "\n  "+label)
	}
	expectAbsent(t, section, "?")
}

// The choices section is never empty: a question that was asked leaves its answer as a row, as a flag does.
func TestChoicesSectionHoldsARowForEveryAnsweredQuestion(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	expect(t, rig.install("1\ny\n", Options{ModelServer: "cpu"}) == nil, "install failed\n%s", rig.out)
	out := rig.out.String()
	section := out[strings.Index(out, "Your choices"):]
	section = section[:strings.Index(section, "What the install will do")]
	expectContains(t, section, "\n  Where ", "\n  Model server ", "\n  Model ")
}

// A styled title rule is as wide as the other rules: the color codes do not count as columns.
func TestStyledTitleRuleHasTheWidthOfThePlainOne(t *testing.T) {
	var plain, styled strings.Builder
	(&UI{Out: &plain, width: 120}).Title("Kubemoot Installer", "kmoot dev", "x")
	(&UI{Out: &styled, Styled: true, width: 120}).Title("Kubemoot Installer", "kmoot dev", "x")
	p := strings.Split(plain.String(), "\n")[1]
	s := ansi.Strip(strings.Split(styled.String(), "\n")[1])
	expect(t, utf8.RuneCountInString(p) == 100 && p == s, "plain %d %q, styled %q", utf8.RuneCountInString(p), p, s)
}
