//go:build medium

package main

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kubemoot/kmctl/internal/toolcache"
)

// Medium tier (Staging, the platforms job): the real kubectl-kmoot binary, built for the host platform, runs
// `install --dry-run` on a machine that has no helm and no kind, with an empty home. The dry run must print the plan
// with the pinned versions, fetch nothing (the cache stays empty) and exit 0, also where Docker is not installed (the
// hosted Windows and macOS runners): it says Docker is missing and does not crash. Run it by hand with
//
//	go test -tags medium -run DryRun .
//
// The timeout is a safety net: a freshly built .exe can wait on a virus scan before its first run.

const (
	dryRunSafetyNet  = 10 * time.Minute
	dryRunManifests  = "internal/install/testdata/manifests"
	dryRunFetchesNot = "a dry run fetches nothing"
	pathVariable     = "PATH"
)

// hasProgram says whether dir holds a program called name (with the .exe a Windows program carries).
func hasProgram(dir, name string) bool {
	for _, file := range []string{name, name + ".exe"} {
		if st, err := os.Stat(filepath.Join(dir, file)); err == nil && st.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// pathWithout is the PATH without the directories that hold a helm or a kind.
func pathWithout(path string) string {
	var keep []string
	for _, dir := range filepath.SplitList(path) {
		if !hasProgram(dir, "helm") && !hasProgram(dir, "kind") {
			keep = append(keep, dir)
		}
	}
	return strings.Join(keep, string(os.PathListSeparator))
}

// dryRunEnv is the environment of the run: the machine's own, but with a PATH that holds no helm or kind, a home, a
// cache and a configuration directory that are empty and new, and no KUBEMOOT_HELM, KUBEMOOT_KIND or kubeconfig.
func dryRunEnv(home string) []string {
	set := map[string]string{
		"HOME": home, "USERPROFILE": home, "XDG_CACHE_HOME": filepath.Join(home, ".cache"), "XDG_CONFIG_HOME": filepath.Join(home, ".config"),
		"LocalAppData": filepath.Join(home, "AppData", "Local"), "AppData": filepath.Join(home, "AppData", "Roaming"),
		"KUBECONFIG": filepath.Join(home, "no-kubeconfig"),
	}
	drop := map[string]bool{"KUBEMOOT_HELM": true, "KUBEMOOT_KIND": true, "OLLAMA_HOST": true, "KMOOT_MANIFESTS": true}
	var env []string
	for _, kv := range os.Environ() {
		key, value, _ := strings.Cut(kv, "=")
		switch {
		case strings.EqualFold(key, pathVariable):
			env = append(env, key+"="+pathWithout(value))
		case drop[strings.ToUpper(key)]:
		default:
			if _, ok := lookupFold(set, key); !ok {
				env = append(env, kv)
			}
		}
	}
	for key, value := range set {
		env = append(env, key+"="+value)
	}
	return env
}

// lookupFold finds key in set ignoring case (Windows names its variables either way).
func lookupFold(set map[string]string, key string) (string, bool) {
	for k, v := range set {
		if strings.EqualFold(k, key) {
			return v, true
		}
	}
	return "", false
}

// buildKmoot builds the plugin for the host platform into a new directory.
func buildKmoot(t *testing.T) string {
	t.Helper()
	name := "kubectl-kmoot"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	out := filepath.Join(t.TempDir(), name)
	ctx, cancel := context.WithTimeout(context.Background(), dryRunSafetyNet)
	defer cancel()
	if b, err := exec.CommandContext(ctx, "go", "build", "-o", out, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, b)
	}
	return out
}

// filesUnder lists the regular files under dir.
func filesUnder(t *testing.T, dir string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			files = append(files, path)
		}
		return err
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return files
}

// runDryRun runs the built plugin's install --dry-run in home and returns what it printed; it must exit 0.
func runDryRun(t *testing.T, binary, home string) string {
	t.Helper()
	manifests, err := filepath.Abs(dryRunManifests)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), dryRunSafetyNet)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "install", "--dry-run", "--yes", "--plain", "--new-kind", "--model-server", "cpu", "--manifests", manifests)
	cmd.Env = dryRunEnv(home)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("the dry run must exit 0: %v\n%s", err, out.String())
	}
	return out.String()
}

// fetchedUnder lists what the dry run left under home that looks like a fetched tool or its cache.
func fetchedUnder(t *testing.T, home string) []string {
	t.Helper()
	var fetched []string
	for _, f := range filesUnder(t, home) {
		base := strings.ToLower(filepath.Base(f))
		if strings.HasPrefix(base, "helm") || strings.HasPrefix(base, "kind") || strings.Contains(filepath.ToSlash(f), "/kubemoot/tools/") {
			fetched = append(fetched, f)
		}
	}
	return fetched
}

func TestRealDryRunPrintsThePlanAndFetchesNothing(t *testing.T) {
	home := t.TempDir()
	text := runDryRun(t, buildKmoot(t), home)
	for _, want := range []string{
		"Dry run: nothing was changed",
		"helm " + toolcache.Version(toolcache.Helm), "kind " + toolcache.Version(toolcache.Kind), dryRunFetchesNot,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the plan lacks %q:\n%s", want, text)
		}
	}
	if _, err := exec.LookPath("docker"); err != nil && !strings.Contains(strings.ToLower(text), "docker") {
		t.Errorf("Docker is not installed and the plan does not say so:\n%s", text)
	}
	for _, f := range fetchedUnder(t, home) {
		t.Errorf("the dry run fetched %s", f)
	}
}
