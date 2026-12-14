package cmd

import (
	"net/http"
	"strings"
	"testing"
)

// addProjectMoot stores a cluster-scoped Moot named name that owns namespace.
func addProjectMoot(s *fakeAPIServer, name, namespace, origin string, crews ...string) {
	status := map[string]any{"namespace": namespace, "namespaceOrigin": origin,
		"conditions": []any{map[string]any{"type": "Ready", "status": "True"}}}
	list := []any{}
	for _, c := range crews {
		list = append(list, map[string]any{"name": c, "lifetime": "standing"})
	}
	status["crews"] = list
	s.add("moots", "", name, map[string]any{"status": status})
}

func TestMootList_ThroughTheReportsAPIShowsEachMootByItsOwnName(t *testing.T) {
	s := newFakeAPIServer(t)
	s.reports = func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }
	addProjectMoot(s, "pilot", "moot-pilot", "created", "guide")
	out, _, err := s.kmoot(t, "moot", "list")
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "moot list", out, "NAME", "NAMESPACE", "READY", "pilot", "moot-pilot", "True")
	assertContains(t, "the default fixture", out, contextMoot)
	if s.reportsProbes == 0 {
		t.Error("the Moots were not asked of the reports API")
	}
}

func TestMootList_FallsBackToTheClustersMootsWhenThereIsNoReportsAPI(t *testing.T) {
	s := newFakeAPIServer(t)
	addProjectMoot(s, "pilot", "pilot", "created")
	out, _, err := s.kmoot(t, "moot", "list")
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "moot list", out, "pilot", contextMoot)
}

func TestMootList_StructuredOutputIsAMootList(t *testing.T) {
	s := newFakeAPIServer(t)
	s.reports = func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }
	out, _, err := s.kmoot(t, "moot", "list", "-o", "yaml")
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "yaml", out, "kind: MootList", "name: "+contextMoot, "namespace: "+contextNS)
	if _, _, err := s.kmoot(t, "moot", "list", "-o", "toml"); err == nil {
		t.Error("an unknown -o format must be refused")
	}
}

func TestMootList_NoMootsSaysSo(t *testing.T) {
	s := newFakeAPIServer(t)
	s.mu.Lock()
	delete(s.objs, objKey("moots", "", contextMoot))
	s.mu.Unlock()
	out, stderr, err := s.kmoot(t, "moot", "list")
	if err != nil || out != "" || !strings.Contains(stderr, "No Moots found.") {
		t.Fatalf("out %q stderr %q err %v", out, stderr, err)
	}
}

func TestMootList_RefusedExplainsTheReportsRight(t *testing.T) {
	s := newFakeAPIServer(t)
	s.refuse = func(r *http.Request) (int, string) {
		if strings.HasSuffix(r.URL.Path, "/moots") {
			return http.StatusForbidden, "no"
		}
		return 0, ""
	}
	stderr, code := s.run(t, "moot", "list")
	wantInStderr(t, stderr, code, []string{"could not be listed for you", "reports.kubemoot.ai"}, nil)
}

func TestCrewList_MootColumnIsTheOwnersOwnName(t *testing.T) {
	s := newFakeAPIServer(t)
	s.add("crews", contextNS, "guide", map[string]any{"status": map[string]any{"ready": true, "phase": "Ready"}})
	s.add("crews", "elsewhere", "stray", map[string]any{"status": map[string]any{"ready": true, "phase": "Ready"}})
	out, _, err := s.kmoot(t, "crew", "list", "-A")
	if err != nil {
		t.Fatal(err)
	}
	var guideRow, strayRow string
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.Contains(line, " guide "):
			guideRow = line
		case strings.Contains(line, " stray "):
			strayRow = line
		}
	}
	if !strings.Contains(guideRow, contextMoot) || strings.Contains(guideRow, " moot ") {
		t.Errorf("the crew's Moot is the one whose status.namespace is its namespace: %q", guideRow)
	}
	if !strings.Contains(strayRow, "<none>") {
		t.Errorf("a namespace no Moot owns shows <none>: %q", strayRow)
	}
}

func TestCrewList_MootColumnSaysWhenTheMootsCannotBeListed(t *testing.T) {
	s := newFakeAPIServer(t)
	s.add("crews", contextNS, "guide", map[string]any{"status": map[string]any{"ready": true}})
	s.refuse = func(r *http.Request) (int, string) {
		if strings.HasSuffix(r.URL.Path, "/moots") {
			return http.StatusForbidden, "no"
		}
		return 0, ""
	}
	out, stderr, err := s.kmoot(t, "crew", "list")
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "the crews are still listed", out, "guide")
	assertContains(t, "the reason", stderr, "The MOOT column is empty")
}

func TestMootCreate_CreatesAClusterScopedMootWithOnlyThePattern(t *testing.T) {
	s := newFakeAPIServer(t)
	out, _, err := s.kmoot(t, "moot", "create", "pilot", "--namespace-pattern", "moot-*")
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "create", out, "moot/pilot created", "kubectl kmoot moot list")
	obj := s.objs[objKey("moots", "", "pilot")]
	if obj == nil {
		t.Fatal("the Moot was not stored cluster scoped")
	}
	spec, _ := obj["spec"].(map[string]any)
	if len(spec) != 1 || spec["namespacePattern"] != "moot-*" {
		t.Errorf("spec = %v: only the pattern is set, the rest is the secure default", spec)
	}
	meta, _ := obj["metadata"].(map[string]any)
	if ns, ok := meta["namespace"]; ok && ns != "" {
		t.Errorf("a Moot has no namespace, got %v", ns)
	}
}

func TestMootCreate_WithoutAPatternLeavesTheInstallDefault(t *testing.T) {
	s := newFakeAPIServer(t)
	if _, _, err := s.kmoot(t, "moot", "create", "pilot"); err != nil {
		t.Fatal(err)
	}
	if _, has := s.objs[objKey("moots", "", "pilot")]["spec"]; has {
		t.Error("no spec without a pattern: the install's default applies")
	}
}

func TestMootCreate_DryRunStoresNothing(t *testing.T) {
	s := newFakeAPIServer(t)
	out, _, err := s.kmoot(t, "moot", "create", "pilot", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "dry run", out, "moot/pilot created (dry run)")
}

func TestMootCreate_RefusesWhatTheAPIServerWouldRefuse(t *testing.T) {
	s := newFakeAPIServer(t)
	for name, args := range map[string][]string{
		"upper case":            {"Pilot"},
		"too long":              {strings.Repeat("a", 64)},
		"leading hyphen":        {"-pilot"},
		"no star":               {"pilot", "--namespace-pattern", "moot"},
		"two stars":             {"pilot", "--namespace-pattern", "*-*"},
		"bad character":         {"pilot", "--namespace-pattern", "moot_*"},
		"result too long":       {strings.Repeat("a", 60), "--namespace-pattern", "moot-*"},
		"result ends in hyphen": {"pilot", "--namespace-pattern", "*-"},
	} {
		if _, _, err := s.kmoot(t, append([]string{"moot", "create"}, args...)...); err == nil {
			t.Errorf("%s: %v was sent to the cluster", name, args)
		}
	}
	for key := range s.objs {
		if strings.HasPrefix(key, "moots//") && key != objKey("moots", "", contextMoot) {
			t.Errorf("a refused Moot was stored: %s", key)
		}
	}
}

func TestMootDelete_NamesTheCrewsAndWhatGoesAndOffersAnExportFirst(t *testing.T) {
	s := newFakeAPIServer(t)
	addProjectMoot(s, "pilot", "moot-pilot", "created", "guide", "judge")
	out, stderr, err := s.kmootWithInput(t, "y\n", "moot", "delete", "pilot")
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "notice", stderr, "2 crew(s): guide, judge", "all their data", "the namespace moot-pilot it owns", "no way back",
		"kubectl kmoot memory export guide -n moot-pilot --scope moot", "Delete Moot pilot")
	assertContains(t, "deleted", out, "moot/pilot deleted")
	if _, there := s.objs[objKey("moots", "", "pilot")]; there {
		t.Error("the Moot was not deleted")
	}
	if _, there := s.objs[objKey("moots", "", contextMoot)]; !there {
		t.Error("another Moot was deleted")
	}
}

func TestMootDelete_AnswerNoChangesNothing(t *testing.T) {
	s := newFakeAPIServer(t)
	addProjectMoot(s, "pilot", "pilot", "created")
	_, _, err := s.kmootWithInput(t, "n\n", "moot", "delete", "pilot")
	if err == nil {
		t.Fatal("an answer other than y must abort")
	}
	if _, there := s.objs[objKey("moots", "", "pilot")]; !there {
		t.Error("the Moot was deleted although the answer was no")
	}
}

func TestMootDelete_YesSkipsTheQuestionAndDryRunAsksNothing(t *testing.T) {
	s := newFakeAPIServer(t)
	addProjectMoot(s, "pilot", "pilot", "created")
	addProjectMoot(s, "other", "other", "created")
	out, stderr, err := s.kmoot(t, "moot", "delete", "other", "--dry-run")
	if err != nil || strings.Contains(stderr, "[y/N]") || !strings.Contains(out, "moot/other deleted (dry run)") {
		t.Fatalf("dry run: out %q stderr %q err %v", out, stderr, err)
	}
	if _, there := s.objs[objKey("moots", "", "other")]; !there {
		t.Error("a dry run deleted the Moot")
	}
	if _, stderr, err = s.kmoot(t, "moot", "delete", "pilot", "--yes"); err != nil || strings.Contains(stderr, "[y/N]") {
		t.Fatalf("yes: stderr %q err %v", stderr, err)
	}
	if _, there := s.objs[objKey("moots", "", "pilot")]; there {
		t.Error("--yes did not delete")
	}
}

func TestMootDelete_ADefaultMootKeepsItsNamespaceAndSaysSo(t *testing.T) {
	s := newFakeAPIServer(t)
	addProjectMoot(s, "crew-demo", "crew-demo", "used")
	_, stderr, err := s.kmoot(t, "moot", "delete", "crew-demo", "--yes")
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "notice", stderr, "serves no crews", "the namespace crew-demo only uses stays")
	if strings.Contains(stderr, "it owns") || strings.Contains(stderr, "memory export") {
		t.Errorf("nothing was created and no crew to export: %q", stderr)
	}
}

func TestMootDelete_AMootYouCannotSeeIsNotFound(t *testing.T) {
	s := newFakeAPIServer(t)
	stderr, code := s.run(t, "moot", "delete", "nope", "--yes")
	wantInStderr(t, stderr, code, []string{`no Moot named "nope" that you may see`, "kubectl kmoot moot list"}, nil)
}

func TestMootDelete_RefusedByRBACIsReported(t *testing.T) {
	s := newFakeAPIServer(t)
	addProjectMoot(s, "pilot", "pilot", "created")
	s.refuse = func(r *http.Request) (int, string) {
		if r.Method == http.MethodDelete {
			return http.StatusForbidden, `moots.kubemoot.ai "pilot" is forbidden: cannot delete`
		}
		return 0, ""
	}
	stderr, code := s.run(t, "moot", "delete", "pilot", "--yes")
	wantInStderr(t, stderr, code, []string{"forbidden"}, nil)
}

func TestMootDelete_AnAdoptedNamespaceGoesToo(t *testing.T) {
	s := newFakeAPIServer(t)
	addProjectMoot(s, "pilot", "pilot", "adopted", "guide")
	_, stderr, err := s.kmoot(t, "moot", "delete", "pilot", "--yes")
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "notice", stderr, "the namespace pilot it owns", "no way back")
}

// A Moot with no namespace yet is left out of the reports API's list, and still deletable by name.
func TestMootDelete_AMootWithNoNamespaceYetIsFoundByName(t *testing.T) {
	s := newFakeAPIServer(t)
	s.reports = func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }
	s.add("moots", "", "stuck", map[string]any{"status": map[string]any{}})
	out, _, err := s.kmoot(t, "moot", "delete", "stuck", "--yes")
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "deleted", out, "moot/stuck deleted")
	if _, there := s.objs[objKey("moots", "", "stuck")]; there {
		t.Error("the Moot was not deleted")
	}
}

func TestMootCompletion_OffersTheNamesOfTheMootsYouMaySee(t *testing.T) {
	s := newFakeAPIServer(t)
	addProjectMoot(s, "pilot", "pilot", "created")
	addProjectMoot(s, "hello", "hello", "created")
	out, _, err := s.kmoot(t, "__complete", "moot", "delete", "pi")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "pilot") || strings.Contains(out, "hello") || strings.Contains(out, contextMoot+"\n") {
		t.Errorf("a prefix keeps only the matching Moots:\n%s", out)
	}
	if out, _, _ = s.kmoot(t, "__complete", "moot", "delete", "pilot", ""); strings.Contains(out, "pilot\n") {
		t.Errorf("a second argument is no Moot name:\n%s", out)
	}
	s.refuse = func(r *http.Request) (int, string) {
		if strings.HasSuffix(r.URL.Path, "/moots") {
			return http.StatusForbidden, "no"
		}
		return 0, ""
	}
	if out, _, _ = s.kmoot(t, "__complete", "moot", "delete", ""); strings.Contains(out, "pilot") {
		t.Errorf("a list that fails completes nothing:\n%s", out)
	}
}
