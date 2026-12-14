package install

import (
	"context"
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
	envHelm = "KUBEMOOT_HELM"
	envKind = "KUBEMOOT_KIND"
)

func noOverrides(t *testing.T) {
	t.Helper()
	t.Setenv(envHelm, "")
	t.Setenv(envKind, "")
}

// A dry run runs no pinned helm or kind: it fetches nothing and prints the pinned versions.
func TestDryRunRunsNeitherHelmNorKindAndNamesTheirVersions(t *testing.T) {
	noOverrides(t)
	rig := newRig(t, "ollama-local", depsOpts{})
	err := rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true, DryRun: true})
	expect(t, err == nil, "dry run: %v\n%s", err, rig.out)
	expect(t, !rig.runner.has("helm") && !rig.runner.has("kind"), "a dry run ran helm or kind: %v", rig.runner.ran())
	out := flatten(rig.out.String())
	expectContains(t, out, "helm "+toolcache.Version(toolHelm)+" (pinned)", "kind "+toolcache.Version(toolKind)+" (pinned)", "a dry run fetches nothing")
}

// The program the person names is theirs: a dry run runs it, and says so.
func TestDryRunWithOverridesRunsThemAndSaysSo(t *testing.T) {
	ownTools(t)
	rig := newRig(t, "ollama-local", depsOpts{})
	err := rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true, DryRun: true})
	expect(t, err == nil, "dry run: %v\n%s", err, rig.out)
	out := flatten(rig.out.String())
	expectContains(t, out, "(KUBEMOOT_HELM, used as given)", "(KUBEMOOT_KIND, used as given)")
	expectAbsent(t, out, "(pinned)", "fetches nothing")
	expect(t, rig.runner.has("kind", "get", "clusters"), "the named kind was not asked: %v", rig.runner.ran())
}

func TestRealInstallRecordsTheToolsItRan(t *testing.T) {
	noOverrides(t)
	rig := newRig(t, "ollama-local", depsOpts{})
	expect(t, rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true}) == nil, "install\n%s", rig.out)
	rec := rig.record(t, "kind-kubemoot")
	expect(t, rec.Has(keyToolHelm, toolcache.Version(toolHelm)+" (pinned)") && rec.Has(keyToolKind, toolcache.Version(toolKind)+" (pinned)"), "record: %v", rec.lines)
	own := newRig(t, "ollama-local", depsOpts{})
	ownTools(t)
	expect(t, own.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true}) == nil, "install\n%s", own.out)
	got := own.record(t, "prod").Get(keyToolHelm)
	expect(t, strings.Contains(got, "KUBEMOOT_HELM, used as given"), "the record names the override: %q", got)
	expect(t, own.record(t, "prod").Get(keyToolKind) == "", "an existing context runs no kind")
}

func TestAnOverrideThatIsNotAProgramRefusesBeforeAnyChange(t *testing.T) {
	noOverrides(t)
	t.Setenv(envHelm, filepath.Join(t.TempDir(), "missing"))
	rig := newRig(t, "ollama-local", depsOpts{})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true})
	ce, ok := clierr.As(err)
	expect(t, ok && strings.Contains(ce.Message, "KUBEMOOT_HELM names") && strings.Contains(ce.Message, "Nothing was changed"), "err: %v", err)
	expect(t, !rig.runner.has("helm", "upgrade"), "changed something: %v", rig.runner.ran())
}

func TestDryRunRunnerBlocksOnlyThePinnedTools(t *testing.T) {
	noOverrides(t)
	rig := newRig(t, "ollama-local", depsOpts{})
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
	d := &Deps{GOOS: "windows", Have: func(string) bool { return false }}
	ce, ok := clierr.As(kindUnsupported(d))
	expect(t, ok && strings.Contains(ce.Hint, "KUBEMOOT_KIND") && strings.Contains(ce.Hint, "--context"), "hint: %v", ce)
	expect(t, kindUnsupported(&Deps{Have: func(string) bool { return true }}) == nil, "kind is there")
}

// A helm on PATH is never the one that runs: the resolver answers with the pinned copy in kmoot's cache.
func TestPinnedToolIgnoresAHelmOnPATH(t *testing.T) {
	if !toolcache.Pinned(toolHelm, runtime.GOOS, runtime.GOARCH) {
		t.Skip("no pinned helm for this platform")
	}
	noOverrides(t)
	cacheHome := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheHome)
	t.Setenv("HOME", cacheHome)
	t.Setenv("LocalAppData", cacheHome)
	base, err := os.UserCacheDir()
	if err != nil {
		t.Skip("no user cache directory")
	}
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	pinned := filepath.Join(base, "kubemoot", "tools", toolHelm, toolcache.Version(toolHelm), toolHelm+exe)
	decoyDir := t.TempDir()
	for _, f := range []string{pinned, filepath.Join(decoyDir, toolHelm+exe)} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", decoyDir)
	got, err := toolResolver()(t.Context(), toolHelm)
	expect(t, err == nil && got == pinned, "helm resolved to %q (%v), want the pinned %q", got, err, pinned)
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
