package cmd

import (
	"net/http"
	"strings"
	"testing"
)

// addLabeled stores a kubemoot.ai object labeled for a crew.
func (s *fakeAPIServer) addLabeled(plural, ns, name, crew string, fields map[string]any) {
	if fields == nil {
		fields = map[string]any{}
	}
	fields["metadata"] = map[string]any{
		"name": name, "namespace": ns, "creationTimestamp": "2026-01-01T00:00:00Z",
		"labels": map[string]any{crewLabel: crew},
	}
	s.add(plural, ns, name, fields)
}

func seedCrew(s *fakeAPIServer, ns string) {
	s.addLabeled("crews", ns, "demo", "demo", map[string]any{
		"spec":   map[string]any{"description": "a guide"},
		"status": map[string]any{"phase": "Ready", "ready": true, "agentCount": 2, "conditions": []any{map[string]any{"type": "Ready", "status": "True", "reason": "Reconciled", "message": "as declared"}}},
	})
	s.addLabeled("agents", ns, "demo-coordinator", "demo", map[string]any{"spec": map[string]any{"type": "coordinator"}, "status": map[string]any{"ready": true, "phase": "Running"}})
	s.addLabeled("agents", ns, "demo-workloads", "demo", nil)
	s.addLabeled("promptmodules", ns, "response-style", "demo", nil)
	s.addLabeled("mcpservers", ns, "demo-kubernetes-mcp", "demo", nil)
	s.addLabeled("promptmodules", ns, "other-crews-prompt", "other", nil)
	s.add("crews", ns, "other", nil)
}

func TestCrewDescribe_ShowsSpecStatusConditionsAgentsAndEvents(t *testing.T) {
	s := newFakeAPIServer(t)
	seedCrew(s, contextNS)
	s.events = map[string][]map[string]any{contextNS: {
		{"type": "Normal", "reason": "Reconciled", "message": "crew is ready", "lastTimestamp": "2026-01-02T00:00:00Z",
			"source": map[string]any{"component": "crew-controller"}, "involvedObject": map[string]any{"name": "demo", "kind": "Crew"}},
		{"type": "Warning", "reason": "Unrelated", "message": "not ours", "involvedObject": map[string]any{"name": "other"}},
	}}
	out, _, err := s.kmctl(t, "crew", "describe", "demo")
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "describe", out,
		"Name:         demo", "Namespace:    team-a", "Moot:         "+contextMoot, "kubemoot.ai/crew=demo",
		"Spec:\n  description: a guide", "Status:\n", "phase: Ready", "Conditions:", "Reconciled   as declared",
		"Agents:", "demo-coordinator   coordinator", "demo-workloads",
		"Events:", "Normal", "crew is ready", "crew-controller")
	if strings.Contains(out, "not ours") {
		t.Errorf("another object's event is shown:\n%s", out)
	}
}

func TestCrewDescribe_EventsAreBestEffortAndMissingCrewIsExplained(t *testing.T) {
	s := newFakeAPIServer(t)
	seedCrew(s, contextNS)
	out, _, err := s.kmctl(t, "crew", "describe", "demo")
	if err != nil || !strings.Contains(out, "Events:  <none>") {
		t.Errorf("no events is <none>: %q, %v", out, err)
	}
	s.refuse = func(r *http.Request) (int, string) {
		if strings.HasSuffix(r.URL.Path, "/events") {
			return http.StatusForbidden, "events is forbidden"
		}
		return 0, ""
	}
	out, _, err = s.kmctl(t, "crew", "describe", "demo")
	if err != nil || !strings.Contains(out, "Events:  could not be read") || !strings.Contains(out, "Name:         demo") {
		t.Errorf("an event read that fails is a note and the rest is printed: %q, %v", out, err)
	}
	s.refuse = nil
	if _, _, err := s.kmctl(t, "crew", "describe", "absent"); err == nil {
		t.Error("a missing crew is an error")
	}
	if _, code := s.run(t, "crew", "describe"); code != 2 {
		t.Errorf("no name is a usage error, exit %d", code)
	}
}

func TestMootDescribeAndGet(t *testing.T) {
	s := newFakeAPIServer(t)
	s.addMoot(map[string]any{"spec": map[string]any{"namespacePattern": "*"}})
	s.mu.Lock()
	moot := s.objs[objKey("moots", "", contextMoot)]
	moot["status"].(map[string]any)["crews"] = []any{map[string]any{"name": "demo"}}
	moot["status"].(map[string]any)["conditions"] = []any{map[string]any{"type": "Ready", "status": "True", "reason": "Ok", "message": "serving"}}
	s.mu.Unlock()
	s.events = map[string][]map[string]any{"default": {{"type": "Normal", "reason": "NamespaceCreated", "message": "made team-a",
		"involvedObject": map[string]any{"name": contextMoot, "kind": "Moot"}}}}

	out, _, err := s.kmctl(t, "moot", "describe", contextMoot)
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "moot describe", out, "Name:         project", "namespacePattern:", "Conditions:", "serving", "Crews:\n  demo", "NamespaceCreated", "made team-a")
	if strings.Contains(out, "\nNamespace:") {
		t.Errorf("a cluster-scoped Moot has no namespace line:\n%s", out)
	}

}

func TestMootGet_FormatsAndMissing(t *testing.T) {
	s := newFakeAPIServer(t)
	out, _, err := s.kmctl(t, "moot", "get", contextMoot)
	assertContainsAll(t, out, err, "NAME", "NAMESPACE", contextMoot, contextNS)
	out, _, err = s.kmctl(t, "moot", "get", contextMoot, "-o", "name")
	if err != nil || out != "moot.kubemoot.ai/project\n" {
		t.Errorf("-o name: %q, %v", out, err)
	}
	out, _, err = s.kmctl(t, "moot", "get", contextMoot, "-o", "yaml")
	if err != nil || !strings.Contains(out, "kind: Moot") || strings.Contains(out, "managedFields") {
		t.Errorf("-o yaml: %q, %v", out, err)
	}
	if _, _, err := s.kmctl(t, "moot", "get", contextMoot, "-o", "wide"); err != nil {
		t.Errorf("-o wide: %v", err)
	}
	if _, _, err := s.kmctl(t, "moot", "get", "absent"); err == nil || !strings.Contains(err.Error(), `no Moot named "absent"`) {
		t.Errorf("a missing Moot is explained, got %v", err)
	}
	if _, code := s.run(t, "moot", "get"); code != 2 {
		t.Errorf("no name is a usage error, exit %d", code)
	}
}

func assertContainsAll(t *testing.T, out string, err error, wants ...string) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "output", out, wants...)
}

// A cluster whose Kubemoot has no Moot resource says so, by the same words for every Moot command.
func TestMootCommands_ClusterWithoutMoots(t *testing.T) {
	s := newFakeAPIServer(t)
	s.refuse = func(r *http.Request) (int, string) {
		if strings.Contains(r.URL.Path, "/moots") && !strings.HasPrefix(r.URL.Path, reportsAPIPath) {
			return http.StatusNotFound, "the server could not find the requested resource"
		}
		return 0, ""
	}
	s.reports = nil
	for _, args := range [][]string{{"moot", "list"}, {"moot", "get", "x"}, {"moot", "describe", "x"}, {"moot", "create", "x"}, {"moot", "delete", "x", "--yes"}} {
		stderr, code := s.run(t, args...)
		if code != 1 || !strings.Contains(stderr, "This cluster's Kubemoot has no Moots; Moots need Kubemoot 0.98 or later") {
			t.Errorf("%v: exit %d, stderr %q", args, code, stderr)
		}
	}
}

func TestCrewDelete_RemovesTheCrewAndWhatIsLabeledForIt(t *testing.T) {
	s := newFakeAPIServer(t)
	seedCrew(s, contextNS)
	out, errOut, err := s.kmctlWithInput(t, "y\n", "crew", "delete", "demo")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"  crew/demo (namespace team-a)\n", "  agent/demo-coordinator (namespace team-a)\n", "  agent/demo-workloads (namespace team-a)\n",
		"  promptmodule/response-style (namespace team-a)\n", "  mcpserver/demo-kubernetes-mcp (namespace team-a)\n", "kubectl delete serviceaccount,role,rolebinding,configmap -n team-a -l kubemoot.ai/crew=demo"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errOut)
		}
	}
	if !strings.Contains(out, "crew/demo deleted") {
		t.Errorf("stdout: %q", out)
	}
	for plural, name := range map[string]string{"crews": "demo", "agents": "demo-coordinator", "promptmodules": "response-style", "mcpservers": "demo-kubernetes-mcp"} {
		if s.get(plural, name) != nil {
			t.Errorf("%s/%s was not deleted", plural, name)
		}
	}
	if s.get("crews", "other") == nil || s.get("promptmodules", "other-crews-prompt") == nil {
		t.Error("another crew's objects were deleted")
	}
}

func TestCrewDelete_DryRunYesAndIgnoreNotFound(t *testing.T) {
	s := newFakeAPIServer(t)
	seedCrew(s, contextNS)
	out, errOut, err := s.kmctl(t, "crew", "delete", "demo", "--dry-run")
	if err != nil || !strings.Contains(out, "crew/demo deleted (dry run)") || strings.Contains(errOut, "[y/N]") || s.get("crews", "demo") == nil {
		t.Errorf("dry run: %q %q %v", out, errOut, err)
	}
	if _, _, err := s.kmctl(t, "crew", "delete", "demo", "--yes"); err != nil || s.get("agents", "demo-workloads") != nil {
		t.Errorf("--yes: %v", err)
	}
}

func TestCrewDelete_AGoneCrewIsExplainedOrIgnored(t *testing.T) {
	s := newFakeAPIServer(t)
	stderr, code := s.run(t, "crew", "delete", "demo", "--yes")
	if code != 1 || !strings.Contains(stderr, `no crew "demo"`) {
		t.Errorf("a crew that is gone: exit %d, %q", code, stderr)
	}
	stderr, code = s.run(t, "crew", "delete", "demo", "--yes", "--ignore-not-found")
	if code != 0 || stderr != "" {
		t.Errorf("--ignore-not-found: exit %d, %q", code, stderr)
	}
	if _, code := s.run(t, "crew", "delete"); code != 2 {
		t.Errorf("no name is a usage error, exit %d", code)
	}
}

// The crew's own default namespace is the one its scaffold names, whatever the kubeconfig says; -n wins.
func TestCrewDelete_NamespaceResolution(t *testing.T) {
	s := newFakeAPIServer(t)
	seedCrew(s, "demo") // scaffolded as project demo, while the kubeconfig is in team-a
	if _, _, err := s.kmctl(t, "crew", "delete", "demo", "--yes"); err != nil || s.objs[objKey("crews", "demo", "demo")] != nil {
		t.Errorf("the namespace named for the crew is the default: %v", err)
	}
	seedCrew(s, "elsewhere")
	if _, _, err := s.kmctl(t, "crew", "delete", "demo", "-n", "elsewhere", "--yes"); err != nil || s.objs[objKey("crews", "elsewhere", "demo")] != nil {
		t.Errorf("-n names the namespace: %v", err)
	}
	seedCrew(s, contextNS)
	seedCrew(s, "demo")
	if _, _, err := s.kmctl(t, "crew", "delete", "demo", "--yes"); err != nil || s.get("crews", "demo") != nil || s.objs[objKey("crews", "demo", "demo")] == nil {
		t.Errorf("the current namespace is tried first: %v", err)
	}
}

// The API server's warnings are "warning: ..." lines on stderr, once each, never raw log lines.
func TestWarningsFromTheServerAreRenderedOnStderr(t *testing.T) {
	s := newFakeAPIServer(t)
	s.warning = "crews v1alpha1 will change"
	out, errOut, err := s.kmctl(t, "crew", "list")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(errOut, "warning: crews v1alpha1 will change\n"); n != 1 {
		t.Errorf("want the warning once, got %d in %q", n, errOut)
	}
	if strings.Contains(out, "warning") || strings.Contains(errOut, "W1") {
		t.Errorf("stdout %q, stderr %q: a warning is a line on stderr, not a log record", out, errOut)
	}
}

func TestCrewDelete_NameMustBeADNSLabel(t *testing.T) {
	s := newFakeAPIServer(t)
	s.srv.Close() // a bad name is found before any request
	for _, name := range []string{"", "a,b", "Demo", "x-", "x_y", strings.Repeat("a", 64)} {
		stderr, code := s.run(t, "crew", "delete", name, "--yes")
		if code != 2 || !strings.Contains(stderr, "DNS label") || strings.Contains(stderr, "cannot reach") {
			t.Errorf("name %q: exit %d, %q", name, code, stderr)
		}
	}
}

// With the Crew already gone, -n NAME refuses instead of deleting labeled leftovers; --force deletes them.
func TestCrewDelete_MissingCrewRefusesUnlessForced(t *testing.T) {
	s := newFakeAPIServer(t)
	seedCrew(s, "elsewhere")
	delete(s.objs, objKey("crews", "elsewhere", "demo"))
	stderr, code := s.run(t, "crew", "delete", "demo", "-n", "elsewhere", "--yes")
	if code != 1 || !strings.Contains(stderr, `no crew "demo"`) || s.objs[objKey("agents", "elsewhere", "demo-workloads")] == nil {
		t.Fatalf("refusal: exit %d, %q", code, stderr)
	}
	if _, code := s.run(t, "crew", "delete", "demo", "-n", "elsewhere", "--yes", "--ignore-not-found"); code != 0 {
		t.Errorf("--ignore-not-found: exit %d", code)
	}
	if out, errOut, err := s.kmctl(t, "crew", "delete", "demo", "-n", "elsewhere", "--yes", "--force"); err != nil ||
		s.objs[objKey("agents", "elsewhere", "demo-workloads")] != nil || strings.Contains(out+errOut, "crew/demo deleted") {
		t.Errorf("--force: %v %q %q", err, out, errOut)
	}
}

func seedCrewContext(s *fakeAPIServer, ns string) {
	s.addLabeled("crews", ns, "demo", "demo", map[string]any{
		"status": map[string]any{
			"phase": "Ready", "ready": true, "agentCount": 2,
			"context": map[string]any{"promptChars": int64(4000), "toolChars": int64(8400), "reportingAgents": int64(1)},
			"agents": []any{
				map[string]any{"name": "coordinator", "context": map[string]any{
					"promptChars": int64(4000), "toolChars": int64(8400), "tools": int64(14),
					"models": []any{map[string]any{"name": "qwen", "lastPromptTokens": int64(3100), "avgPromptTokens": int64(2950), "samples": int64(12)}},
				}},
				map[string]any{"name": "worker"},
			},
		},
	})
}

func TestCrewDescribe_ShowsContextCostPerAgent(t *testing.T) {
	s := newFakeAPIServer(t)
	seedCrewContext(s, contextNS)
	out, _, err := s.kmctl(t, "crew", "describe", "demo")
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "describe", out,
		"Context:   12.4k chars in total (1 of 2 agents reported)",
		"coordinator: prompt 4.0k chars, tools 8.4k chars (14 tools)",
		"model qwen: last 3100 tokens, average 2950 tokens, 12 samples",
		"worker: no report")
}

func TestCrewGet_ContextColumnAndStatusAsIs(t *testing.T) {
	s := newFakeAPIServer(t)
	seedCrewContext(s, contextNS)
	out, _, err := s.kmctl(t, "crew", "list")
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "get", out, "CONTEXT", "12.4k chars")
	out, _, err = s.kmctl(t, "crew", "get", "demo", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "json", out, `"promptChars": 4000`, `"lastPromptTokens": 3100`)
}

const (
	crewDemo        = "demo"
	flagYes         = "--yes"
	removedWithCrew = "already removed with its crew"
)

// cascadeOnCrewDelete stands in for the operator: when the Crew is deleted, the objects at keys are
// gone before kmctl reaches them.
func cascadeOnCrewDelete(s *fakeAPIServer, keys ...string) {
	s.refuse = func(r *http.Request) (int, string) {
		if r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/crews/"+crewDemo) {
			s.mu.Lock()
			for _, key := range keys {
				delete(s.objs, key)
			}
			s.mu.Unlock()
		}
		return 0, ""
	}
}

// refuseRequest answers the request for path (a suffix) of method with the HTTP code, once the rest is served.
func refuseRequest(s *fakeAPIServer, method, suffix string, code int) {
	s.refuse = func(r *http.Request) (int, string) {
		if r.Method == method && strings.HasSuffix(r.URL.Path, suffix) {
			return code, http.StatusText(code)
		}
		return 0, ""
	}
}

func agentKey(name string) string { return objKey("agents", contextNS, name) }

// The operator removes a crew's children by owner reference once the Crew is deleted: a child kmctl
// listed that is then NotFound has reached the wanted state, and is reported, not failed.
func TestCrewDelete_AChildTheOperatorAlreadyRemovedCountsAsDeleted(t *testing.T) {
	s := newFakeAPIServer(t)
	seedCrew(s, contextNS)
	cascadeOnCrewDelete(s, agentKey("demo-coordinator"), agentKey("demo-workloads"))
	out, errOut, err := s.kmctl(t, "crew", verbDelete, crewDemo, flagYes)
	if err != nil {
		t.Fatalf("exit with %v, stderr %q", err, errOut)
	}
	for _, want := range []string{"crew/demo deleted", "agent/demo-coordinator " + removedWithCrew, "agent/demo-workloads " + removedWithCrew} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
}

// A child missing when it is read, between the list and the delete, counts the same way.
func TestCrewDelete_AChildMissingAtReadTimeCounts(t *testing.T) {
	s := newFakeAPIServer(t)
	seedCrew(s, contextNS)
	s.refuse = func(r *http.Request) (int, string) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/agents/demo-workloads") {
			s.mu.Lock()
			delete(s.objs, agentKey("demo-workloads"))
			s.mu.Unlock()
		}
		return 0, ""
	}
	out, errOut, err := s.kmctl(t, "crew", verbDelete, crewDemo, flagYes)
	if err != nil || !strings.Contains(out, "agent/demo-workloads "+removedWithCrew) {
		t.Errorf("%v, stdout %q, stderr %q", err, out, errOut)
	}
}

// An object that was never one of the crew's targets is not reported, and -o and --dry-run print no report.
func TestCrewDelete_ReportsOnlyListedChildrenInPlainOutput(t *testing.T) {
	s := newFakeAPIServer(t)
	seedCrew(s, contextNS)
	cascadeOnCrewDelete(s, objKey("promptmodules", contextNS, "other-crews-prompt"))
	out, _, err := s.kmctl(t, "crew", verbDelete, crewDemo, flagYes)
	if err != nil || strings.Contains(out, removedWithCrew) {
		t.Errorf("a never-listed object must not be reported: %v, %q", err, out)
	}

	s = newFakeAPIServer(t)
	seedCrew(s, contextNS)
	cascadeOnCrewDelete(s, agentKey("demo-workloads"))
	out, _, err = s.kmctl(t, "crew", verbDelete, crewDemo, flagYes, "-o", "name")
	if err != nil || strings.Contains(out, removedWithCrew) {
		t.Errorf("-o prints objects only: %v, %q", err, out)
	}

	s = newFakeAPIServer(t)
	seedCrew(s, contextNS)
	delete(s.objs, agentKey("demo-workloads")) // missing at read time is not an operator removal in a dry run
	out, _, err = s.kmctl(t, "crew", verbDelete, crewDemo, "--dry-run")
	if err != nil || strings.Contains(out, removedWithCrew) {
		t.Errorf("a dry run reports nothing as removed: %v, %q", err, out)
	}
}

// Only a child is excused: a missing crew still fails without the flag and passes with it, the Crew
// gone between the read and the delete follows the same rules, and a real error on a child still fails.
func TestCrewDelete_OnlyAnAlreadyRemovedChildIsExcused(t *testing.T) {
	s := newFakeAPIServer(t)
	stderr, code := s.run(t, "crew", verbDelete, crewDemo, flagYes)
	if code != 1 || !strings.Contains(stderr, `no crew "demo"`) {
		t.Errorf("a missing crew without the flag: exit %d, %q", code, stderr)
	}
	if _, code = s.run(t, "crew", verbDelete, crewDemo, flagYes, "--ignore-not-found"); code != 0 {
		t.Errorf("a missing crew with --ignore-not-found: exit %d", code)
	}

	seedCrew(s, contextNS)
	refuseRequest(s, http.MethodDelete, "/crews/"+crewDemo, http.StatusNotFound)
	stderr, code = s.run(t, "crew", verbDelete, crewDemo, flagYes)
	if code != 1 || !strings.Contains(stderr, "crew/demo") {
		t.Errorf("the Crew gone at delete time without the flag: exit %d, %q", code, stderr)
	}
	if _, code = s.run(t, "crew", verbDelete, crewDemo, flagYes, "--ignore-not-found"); code != 0 {
		t.Errorf("the Crew gone at delete time with --ignore-not-found: exit %d", code)
	}

	seedCrew(s, contextNS) // the first run above deleted the children
	refuseRequest(s, http.MethodDelete, "/agents/demo-workloads", http.StatusForbidden)
	stderr, code = s.run(t, "crew", verbDelete, crewDemo, flagYes)
	if code != 1 || !strings.Contains(strings.ToLower(stderr), "forbidden") {
		t.Errorf("a Forbidden child: exit %d, %q", code, stderr)
	}
}
