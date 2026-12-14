package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const twoCrewManifest = `apiVersion: kubemoot.ai/v1alpha1
kind: Crew
metadata:
  name: one
spec: {}
---
apiVersion: kubemoot.ai/v1alpha1
kind: Crew
metadata:
  name: two
spec: {}
`

// An apply says, per object, whether it created, configured or left it unchanged.
func TestApply_ReportsCreatedConfiguredUnchanged(t *testing.T) {
	s := newFakeAPIServer(t)
	path := writeManifest(t, crewManifest)
	for _, step := range []struct{ manifest, want string }{
		{crewManifest, "crew/demo created"},
		{crewManifest, "crew/demo unchanged"},
		{crewManifest + "", "crew/demo unchanged"},
	} {
		out, _, err := s.kmoot(t, "apply", "-f", writeManifest(t, step.manifest))
		if err != nil || strings.TrimSpace(out) != step.want {
			t.Fatalf("got %q, %v; want %q", out, err, step.want)
		}
	}
	changed := strings.Replace(crewManifest, "spec: {}", "spec:\n  description: changed", 1)
	out, _, err := s.kmoot(t, "apply", "-f", writeManifest(t, changed))
	if err != nil || strings.TrimSpace(out) != "crew/demo configured" {
		t.Errorf("a changed object is configured: %q, %v", out, err)
	}
	out, _, _ = s.kmoot(t, "apply", "-f", path, "--dry-run")
	if !strings.Contains(out, "(dry run)") {
		t.Errorf("a dry run says so: %q", out)
	}
}

func TestApply_OutputFormats(t *testing.T) {
	s := newFakeAPIServer(t)
	out, _, err := s.kmoot(t, "apply", "-f", writeManifest(t, twoCrewManifest), "-o", "name")
	if err != nil || out != "crew.kubemoot.ai/one\ncrew.kubemoot.ai/two\n" {
		t.Errorf("-o name: %q, %v", out, err)
	}
}

func TestApply_OutputStructured(t *testing.T) {
	s := newFakeAPIServer(t)
	out, _, err := s.kmoot(t, "apply", "-f", writeManifest(t, twoCrewManifest), "-o", "json")
	var list struct {
		Kind  string           `json:"kind"`
		Items []map[string]any `json:"items"`
	}
	if err != nil || json.Unmarshal([]byte(out), &list) != nil || list.Kind != "List" || len(list.Items) != 2 {
		t.Errorf("two objects print one List: %q, %v", out, err)
	}
	out, _, err = s.kmoot(t, "apply", "-f", writeManifest(t, crewManifest), "-o", "yaml")
	if err != nil || !strings.Contains(out, "kind: Crew") || strings.Contains(out, "managedFields") {
		t.Errorf("one object prints itself: %q, %v", out, err)
	}
	if _, _, err := s.kmoot(t, "apply", "-f", writeManifest(t, crewManifest), "-o", "bogus"); err == nil {
		t.Error("an unknown -o is refused")
	}
}

// With no -n, a manifest's own namespace wins over the kubeconfig's; -n must agree with it.
func TestApply_NamespaceAsKubectlChooses(t *testing.T) {
	s := newFakeAPIServer(t)
	named := strings.Replace(crewManifest, "name: demo", "name: demo\n  namespace: project-x", 1)
	if _, _, err := s.kmoot(t, "apply", "-f", writeManifest(t, named)); err != nil {
		t.Fatal(err)
	}
	if s.objs[objKey("crews", "project-x", "demo")] == nil || s.get("crews", "demo") != nil {
		t.Error("the manifest's namespace, not the kubeconfig's, must be used")
	}
	if _, _, err := s.kmoot(t, "apply", "-f", writeManifest(t, crewManifest)); err != nil || s.get("crews", "demo") == nil {
		t.Errorf("a manifest with no namespace uses the kubeconfig's: %v", err)
	}
}

func TestApply_ExplicitNamespaceMustAgree(t *testing.T) {
	s := newFakeAPIServer(t)
	named := strings.Replace(crewManifest, "name: demo", "name: demo\n  namespace: project-x", 1)
	if _, _, err := s.kmoot(t, "apply", "-n", "project-x", "-f", writeManifest(t, named)); err != nil {
		t.Errorf("-n that agrees with the manifest is fine: %v", err)
	}
	_, _, err := s.kmoot(t, "apply", "-n", "other", "-f", writeManifest(t, named))
	if err == nil || !strings.Contains(err.Error(), `names namespace "project-x" but -n says "other"`) {
		t.Errorf("-n that disagrees is a conflict, got %v", err)
	}
	if _, _, err := s.kmoot(t, "apply", "-n", "other", "-f", writeManifest(t, crewManifest)); err != nil || s.objs[objKey("crews", "other", "demo")] == nil {
		t.Errorf("-n sets the namespace of a manifest that names none: %v", err)
	}
}

// A scaffolded bundle applies into the namespace it names, from any kubeconfig namespace.
func TestApply_ScaffoldLandsInItsOwnNamespace(t *testing.T) {
	s := newFakeAPIServer(t)
	dir := t.TempDir()
	if _, _, err := s.kmoot(t, "crew", "init", "hello", "--no-input", "--dir", dir); err != nil {
		t.Fatal(err)
	}
	out, _, err := s.kmoot(t, "apply", "-f", filepath.Join(dir, "hello"))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if s.objs[objKey("crews", "hello", "hello")] == nil {
		t.Errorf("the crew must land in namespace hello, not %s; stored: %v", contextNS, keysOf(s.objs))
	}
	if s.get("crews", "hello") != nil {
		t.Errorf("nothing lands in the kubeconfig's namespace %s", contextNS)
	}
}

func keysOf(m map[string]map[string]any) []string {
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

// A namespace that does not exist gets the hint to create its Moot.
func TestApply_MissingNamespaceHintsTheMoot(t *testing.T) {
	s := newFakeAPIServer(t)
	s.missingNS = map[string]bool{contextNS: true}
	stderr, code := s.run(t, "apply", "-f", writeManifest(t, crewManifest))
	if code != 1 || !strings.Contains(stderr, `namespace "team-a" does not exist`) || !strings.Contains(stderr, "kubectl kmoot moot create team-a") {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
}

func TestMissingNamespace_OnlyForNamespaces(t *testing.T) {
	if missingNamespace(nil) != nil || missingNamespace(os.ErrNotExist) != nil {
		t.Error("only a 404 for a namespace is explained")
	}
}

// delete -f carries on past an object that is gone, reports it, and exits 1; --ignore-not-found makes it silent and 0.
func TestDeleteFile_IsIdempotent(t *testing.T) {
	s := newFakeAPIServer(t)
	s.add("crews", contextNS, "one", nil)
	path := writeManifest(t, twoCrewManifest)

	stderr, code := s.run(t, "delete", "-f", path, "--yes")
	if code != 1 || !strings.Contains(stderr, "not found, so not deleted: crew/two") {
		t.Errorf("exit %d, stderr %q; want the missing object reported and exit 1", code, stderr)
	}
	if s.get("crews", "one") != nil {
		t.Error("the object that exists was not deleted: delete must carry on past the missing one")
	}
	stderr, code = s.run(t, "delete", "-f", path, "--yes", "--ignore-not-found")
	if code != 0 || stderr != "" {
		t.Errorf("--ignore-not-found: exit %d, stderr %q; want silence and 0", code, stderr)
	}
	stderr, code = s.run(t, "delete", "crew", "one", "--yes", "--ignore-not-found")
	if code != 0 || stderr != "" {
		t.Errorf("by name: exit %d, stderr %q", code, stderr)
	}
}

func TestDelete_ListsOneObjectPerLineAndSupportsOutput(t *testing.T) {
	s := newFakeAPIServer(t)
	s.add("crews", contextNS, "one", nil)
	s.add("crews", contextNS, "two", nil)
	out, errOut, err := s.kmootWithInput(t, "y\n", "delete", "-f", writeManifest(t, twoCrewManifest), "-o", "name")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"\n  crew/one (namespace team-a)\n", "\n  crew/two (namespace team-a)\n", "Delete these 2 objects?"} {
		if !strings.Contains("\n"+errOut, line) && !strings.Contains(errOut, strings.TrimPrefix(line, "\n")) {
			t.Errorf("stderr lacks %q:\n%s", line, errOut)
		}
	}
	if out != "crew.kubemoot.ai/one\ncrew.kubemoot.ai/two\n" {
		t.Errorf("-o name: %q", out)
	}
	if s.get("crews", "one") != nil || s.get("crews", "two") != nil {
		t.Error("both are deleted")
	}
}

func TestDelete_DryRunAndUsageErrors(t *testing.T) {
	s := newFakeAPIServer(t)
	s.add("crews", contextNS, "one", nil)
	out, errOut, err := s.kmoot(t, "delete", "crew", "one", "--dry-run")
	if err != nil || out != "crew/one deleted (dry run)\n" || strings.Contains(errOut, "[y/N]") || s.get("crews", "one") == nil {
		t.Errorf("dry run: %q %q %v", out, errOut, err)
	}
	for _, args := range [][]string{{"delete"}, {"delete", "crew"}, {"delete", "-f", "x", "crew", "one"}, {"delete", "nonsense", "x"}} {
		if _, code := s.run(t, args...); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
	if _, code := s.run(t, "apply"); code != 2 {
		t.Errorf("apply without -f is a usage error, exit %d", code)
	}
}
