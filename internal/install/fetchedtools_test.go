package install

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/kubemoot/kmctl/internal/clierr"
	"github.com/kubemoot/kmctl/internal/toolcache"
)

const (
	envHelm    = "KUBEMOOT_HELM"
	envKind    = "KUBEMOOT_KIND"
	pinnedNote = " (pinned)"
)

func noOverrides(t *testing.T) {
	t.Helper()
	t.Setenv(envHelm, "")
	t.Setenv(envKind, "")
}

// ranTool says whether the install ran the program of that name (not merely a command that mentions it).
func ranTool(rig *installRig, tool string) bool {
	for _, c := range *rig.runner.calls {
		if c.Name == tool {
			return true
		}
	}
	return false
}

// A dry run runs no pinned helm or kind: it fetches nothing and prints the pinned versions.
func TestDryRunRunsNeitherHelmNorKindAndNamesTheirVersions(t *testing.T) {
	noOverrides(t)
	rig := newRig(t, rigServer, depsOpts{})
	err := rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true, DryRun: true})
	expect(t, err == nil, dryRunFailed, err, rig.out)
	expect(t, !ranTool(rig, toolHelm) && !ranTool(rig, toolKind), "a dry run ran helm or kind: %v", rig.runner.ran())
	out := flatten(rig.out.String())
	expectContains(t, out, "helm "+toolcache.Version(toolHelm)+pinnedNote, "kind "+toolcache.Version(toolKind)+pinnedNote, "a dry run fetches nothing")
}

// The program the person names is theirs: a dry run runs it, and says so.
func TestDryRunWithOverridesRunsThemAndSaysSo(t *testing.T) {
	ownTools(t)
	rig := newRig(t, rigServer, depsOpts{})
	err := rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true, DryRun: true})
	expect(t, err == nil, dryRunFailed, err, rig.out)
	out := flatten(rig.out.String())
	expectContains(t, out, "(KUBEMOOT_HELM, used as given)", "(KUBEMOOT_KIND, used as given)")
	expectAbsent(t, out, "(pinned)", "fetches nothing")
	expect(t, rig.runner.has("kind", "version"), "the named kind was not asked its version: %v", rig.runner.ran())
}

func TestRealInstallRecordsTheToolsItRan(t *testing.T) {
	noOverrides(t)
	rig := newRig(t, rigServer, depsOpts{})
	expect(t, rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true}) == nil, "install\n%s", rig.out)
	rec := rig.record(t, "kind-kubemoot")
	expect(t, rec.Has(keyToolHelm, toolcache.Version(toolHelm)+pinnedNote) && rec.Has(keyToolKind, toolcache.Version(toolKind)+pinnedNote), "record: %v", rec.lines)
	own := newRig(t, rigServer, depsOpts{})
	ownTools(t)
	expect(t, own.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true}) == nil, "install\n%s", own.out)
	got := own.record(t, "prod").Get(keyToolHelm)
	expect(t, strings.Contains(got, "KUBEMOOT_HELM, used as given"), "the record names the override: %q", got)
	expect(t, own.record(t, "prod").Get(keyToolKind) == "", "an existing context runs no kind")
}

func TestAnOverrideThatIsNotAProgramRefusesBeforeAnyChange(t *testing.T) {
	noOverrides(t)
	t.Setenv(envHelm, filepath.Join(t.TempDir(), "missing"))
	rig := newRig(t, rigServer, depsOpts{})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true})
	ce, ok := clierr.As(err)
	expect(t, ok && strings.Contains(ce.Message, "KUBEMOOT_HELM names") && strings.Contains(ce.Message, "Nothing was changed"), "err: %v", err)
	expect(t, !rig.runner.has("helm", "upgrade"), "changed something: %v", rig.runner.ran())
}

func TestDryRunRunnerBlocksOnlyThePinnedTools(t *testing.T) {
	noOverrides(t)
	rig := newRig(t, rigServer, depsOpts{})
	d := dryRunRunner{rig.Run}
	for _, tool := range []string{toolHelm, toolKind} {
		if _, err := d.Run(context.Background(), "", tool, "version"); !errors.Is(err, errDryRunFetch) {
			t.Errorf("%s ran in a dry run: %v", tool, err)
		}
	}
	if _, err := d.WithKubeconfig("/x").Run(context.Background(), "", toolHelm, "version"); !errors.Is(err, errDryRunFetch) {
		t.Errorf("a runner with a kubeconfig runs helm in a dry run: %v", err)
	}
	if _, err := d.Run(context.Background(), "", toolKubectl, "version"); err != nil {
		t.Errorf("kubectl is not fetched and runs: %v", err)
	}
	own := filepath.Join(t.TempDir(), "helm")
	_ = os.WriteFile(own, nil, 0o755)
	t.Setenv(envHelm, own)
	if _, err := d.Run(context.Background(), "", toolHelm, "version"); err != nil {
		t.Errorf("the person's own helm runs in a dry run: %v", err)
	}
}

func TestHaveToolCountsPinnedAndNamedHelmAndKind(t *testing.T) {
	noOverrides(t)
	expect(t, haveTool(toolHelm) && haveTool(toolKind) == toolcache.Pinned(toolKind, runtime.GOOS, runtime.GOARCH), "helm and kind are present where pinned")
	t.Setenv(envKind, "/anywhere/kind")
	expect(t, haveTool(toolKind), "a named kind is present")
	expect(t, !haveTool("no-such-tool-on-this-machine"), "an unknown tool is looked up on PATH")
}

func TestKindUnsupportedNamesTheOverrideAndTheContextFlag(t *testing.T) {
	d := &Deps{GOOS: "windows", GOARCH: "arm64", Have: func(string) bool { return false }}
	ce, ok := clierr.As(kindUnsupported(d))
	expect(t, ok && strings.Contains(ce.Hint, "KUBEMOOT_KIND") && strings.Contains(ce.Hint, "--context"), "hint: %v", ce)
	expect(t, strings.Contains(ce.Hint, "windows/arm64"), "the platform comes from the Deps, not the test machine: %v", ce.Hint)
	expect(t, kindUnsupported(&Deps{Have: func(string) bool { return true }}) == nil, "kind is there")
}

// A helm on PATH is never the one that runs: the resolver answers with the pinned copy in kmoot's cache.
func TestPinnedToolIgnoresAHelmOnPATH(t *testing.T) {
	noOverrides(t)
	const platform = "linux/amd64"
	program := []byte("x")
	sum := sha256.Sum256(program)
	src := toolcache.Source{Version: "v0.0.1", URL: "https://example.invalid/helm", SHA256: hex.EncodeToString(sum[:])}
	cache := &toolcache.Cache{Dir: t.TempDir(), GOOS: "linux", GOARCH: "amd64", Table: map[string]map[string]toolcache.Source{toolHelm: {platform: src}}}
	pinned := filepath.Join(cache.Dir, toolHelm, src.Version, toolHelm)
	decoyDir := t.TempDir()
	for _, f := range []string{pinned, filepath.Join(decoyDir, toolHelm)} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, program, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", decoyDir)
	got, err := resolverFor(cache, nil)(t.Context(), toolHelm)
	expect(t, err == nil && got == pinned, "helm resolved to %q (%v), want the pinned %q", got, err, pinned)
	other, err := resolverFor(cache, nil)(t.Context(), toolKubectl)
	expect(t, err == nil && other == toolKubectl, "a tool kmoot does not pin keeps its name: %q %v", other, err)
}

// An override is used as given, as an absolute path: a bare name is not searched for on PATH.
func TestOverrideRunsAsAnAbsolutePath(t *testing.T) {
	onPath := t.TempDir()
	expect(t, os.WriteFile(filepath.Join(onPath, toolHelm), []byte("x"), 0o755) == nil, "decoy")
	t.Setenv("PATH", onPath)
	cwd := t.TempDir()
	t.Chdir(cwd)
	t.Setenv(envHelm, toolHelm)
	got, err := resolverFor(nil, errors.New("no cache"))(t.Context(), toolHelm)
	expect(t, err == nil && filepath.IsAbs(got) && got != filepath.Join(onPath, toolHelm), "the override resolved to %q (%v)", got, err)
	err = toolOverrides()
	expect(t, err != nil, "a bare name that is not in the current directory must be refused, whatever PATH holds")
}

// No code under internal/ looks helm or kind up on PATH; the tests that name them as decoys are not code.
func TestNoCodeLooksForHelmOrKindOnPath(t *testing.T) {
	lookup := regexp.MustCompile(`LookPath\(\s*(toolHelm|toolKind|"helm"|"kind")`)
	count := 0
	err := filepath.WalkDir("..", func(path string, e os.DirEntry, err error) error {
		if err != nil || e.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		count++
		src, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		if lookup.Match(src) {
			t.Errorf("%s looks helm or kind up on PATH", path)
		}
		return nil
	})
	expect(t, err == nil && count > 10, "walked %d files: %v", count, err)
}
