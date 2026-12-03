package cmd

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kubemoot/kmctl/internal/clierr"
)

const (
	memoryAPI     = reportsAPIPath + "/namespaces/" + contextNS + "/crews/demo/memory"
	memoryFactAPI = memoryAPI + "/hardware/gpu0"
)

// memorySeen is what the fake operator was asked.
type memorySeen struct {
	method, path string
	query        map[string][]string
	body         map[string]any
	auth         string
	calls        int
}

// serveMemory answers every memory route the way the operator does: a plain-text error for a refusal
// (as http.Error writes it) or the JSON body for success.
func serveMemory(s *fakeAPIServer, code int, body string) *memorySeen {
	seen := &memorySeen{}
	s.reports = func(w http.ResponseWriter, r *http.Request) {
		seen.calls++
		seen.method, seen.path, seen.query, seen.auth = r.Method, r.URL.Path, r.URL.Query(), r.Header.Get("Authorization")
		if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
			_ = json.Unmarshal(raw, &seen.body)
		}
		if code >= 400 {
			http.Error(w, body, code)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}
	return seen
}

func TestMemoryAdd_PutsTheFactWithModeAdd(t *testing.T) {
	s := newFakeAPIServer(t)
	seen := serveMemory(s, 200, `{"status":"accepted","reason":""}`)
	out, _, err := s.kmctl(t, "memory", "add", "demo", "hardware", "gpu0", "RTX 5090, 32 GiB")
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "add", out, "fact hardware/gpu0 of crew demo in namespace "+contextNS+" added")
	if seen.method != http.MethodPut || seen.path != memoryFactAPI {
		t.Errorf("request = %s %s", seen.method, seen.path)
	}
	if seen.query["scope"][0] != "crew" || seen.query["mode"][0] != "add" {
		t.Errorf("query = %v", seen.query)
	}
	if seen.body["text"] != "RTX 5090, 32 GiB" {
		t.Errorf("body = %v", seen.body)
	}
	if seen.auth != "Bearer fake-token" {
		t.Errorf("Authorization = %q, want the kubeconfig credential", seen.auth)
	}
}

func TestMemoryEdit_MootScopeFromStdin(t *testing.T) {
	s := newFakeAPIServer(t)
	seen := serveMemory(s, 200, `{"status":"replaced","reason":""}`)
	out, _, err := s.kmctlWithInput(t, "new text\n", "memory", "edit", "demo", "hardware", "gpu0", "--from-file", "-", "--scope", "moot")
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "edit", out, "fact hardware/gpu0 of the Moot of namespace "+contextNS+" changed")
	if seen.query["scope"][0] != "moot" || seen.query["mode"][0] != "edit" || seen.body["text"] != "new text" {
		t.Errorf("query = %v, body = %v", seen.query, seen.body)
	}
}

func TestMemoryAdd_FromFileAndDryRun(t *testing.T) {
	s := newFakeAPIServer(t)
	seen := serveMemory(s, 200, `{}`)
	out, _, err := s.kmctl(t, "memory", "add", "demo", "hardware", "gpu0", "x", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "dry run", out, "would be added")
	if seen.calls != 0 {
		t.Errorf("a dry run sent %d request(s)", seen.calls)
	}
	if _, _, err := s.kmctl(t, "memory", "add", "demo", "hardware", "gpu0"); err == nil || !strings.Contains(err.Error(), "VALUE argument or with --from-file") {
		t.Errorf("no value: %v", err)
	}
	if _, _, err := s.kmctl(t, "memory", "add", "demo", "hardware", "gpu0", "x", "--from-file", "-"); err == nil {
		t.Error("both a value and a file must be refused")
	}
}

func TestMemoryWrite_Refusals(t *testing.T) {
	cases := []struct {
		name         string
		args         []string
		code         int
		body         string
		want, notHas string
	}{
		{"add over an existing fact is 409", []string{"memory", "add", "demo", "hardware", "gpu0", "v"}, 409,
			"that fact already exists; use mode=edit to replace it", "the fact already exists: hardware/gpu0", ""},
		{"edit of a missing fact is 404", []string{"memory", "edit", "demo", "hardware", "gpu0", "v"}, 404,
			"no such fact; use mode=add to create it", "no such fact: hardware/gpu0", ""},
		{"the store refusing the fact is 422", []string{"memory", "add", "demo", "hardware", "gpu0", "v"}, 422,
			"the store refused the fact: looks like a credential", "looks like a credential", ""},
		{"no right on the crew is 403", []string{"memory", "add", "demo", "hardware", "gpu0", "v"}, 403, "forbidden",
			"update on the Crew demo in " + contextNS, ""},
		{"no right on the Moot is 403", []string{"memory", "edit", "demo", "hardware", "gpu0", "v", "--scope", "moot"}, 403, "forbidden",
			"update on the Moot (moots.kubemoot.ai/moot) in " + contextNS, ""},
		{"an unrecorded change is 502", []string{"memory", "add", "demo", "hardware", "gpu0", "v"}, 502,
			"the change was made but could not be recorded", "WAS made, but it could not be recorded", ""},
		{"an unreachable store is 502", []string{"memory", "add", "demo", "hardware", "gpu0", "v"}, 502,
			"crew memory is not reachable", "so nothing was changed", "WAS made"},
		{"a missing store is 503", []string{"memory", "add", "demo", "hardware", "gpu0", "v"}, 503,
			"crew memory editing is not available", "crew memory editing is not available", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newFakeAPIServer(t)
			serveMemory(s, c.code, c.body)
			_, stderr, err := s.kmctl(t, c.args...)
			if err == nil {
				t.Fatal("want an error")
			}
			got := err.Error() + stderr
			assertContains(t, "error", got, c.want)
			if c.notHas != "" && strings.Contains(got, c.notHas) {
				t.Errorf("error must not say %q: %s", c.notHas, got)
			}
		})
	}
}

func TestMemoryWrite_RefusesBadNamesBeforeCalling(t *testing.T) {
	s := newFakeAPIServer(t)
	seen := serveMemory(s, 200, `{}`)
	long := strings.Repeat("a", 65)
	for _, args := range [][]string{
		{"memory", "add", "demo", "hardware", "bad key", "v"},
		{"memory", "add", "demo", "hardware", "../x", "v"},
		{"memory", "edit", "demo", "-topic", "key", "v"},
		{"memory", "add", "demo", "hardware", long, "v"},
		{"memory", "delete", "demo", "hardware", "a/b", "--yes"},
		{"memory", "add", "demo", "hardware", "gpu0", "v", "--scope", "person"},
		{"memory", "clear", "demo", "--scope", "everyone", "--yes"},
	} {
		if _, _, err := s.kmctl(t, args...); err == nil {
			t.Errorf("%v: want a refusal", args)
		}
	}
	if seen.calls != 0 {
		t.Errorf("%d request(s) were sent for names the operator refuses", seen.calls)
	}
	_, _, err := s.kmctl(t, "memory", "add", "demo", "hardware", "bad key", "v")
	assertContains(t, "invalid key", err.Error(), `the key "bad key" is not allowed: a topic and a key are 1 to 64 letters, digits, dots, hyphens or underscores`)
}

func TestMemoryDelete_AsksThenDeletes(t *testing.T) {
	s := newFakeAPIServer(t)
	seen := serveMemory(s, 200, `{"deleted":true}`)
	out, stderr, err := s.kmctlWithInput(t, "y\n", "memory", "delete", "demo", "hardware", "gpu0", "--scope", "moot")
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "prompt", stderr, "Delete fact hardware/gpu0 of the Moot of namespace "+contextNS+"? [y/N]")
	assertContains(t, "delete", out, "deleted")
	if seen.method != http.MethodDelete || seen.path != memoryFactAPI || seen.query["scope"][0] != "moot" {
		t.Errorf("request = %s %s %v", seen.method, seen.path, seen.query)
	}
	if _, _, err := s.kmctl(t, "memory", "delete", "demo", "hardware", "gpu0", "--dry-run"); err != nil {
		t.Fatal(err)
	}
	if seen.calls != 1 {
		t.Errorf("calls = %d, a dry run must send nothing", seen.calls)
	}
}

func TestMemoryDelete_MissingFactAndRefusedConfirmation(t *testing.T) {
	s := newFakeAPIServer(t)
	seen := serveMemory(s, 404, "no such fact")
	_, _, err := s.kmctl(t, "memory", "delete", "demo", "hardware", "gpu0", "--yes")
	if err == nil || !strings.Contains(err.Error(), "no such fact: hardware/gpu0") {
		t.Fatalf("err = %v", err)
	}
	before := seen.calls
	if _, _, err := s.kmctlWithInput(t, "n\n", "memory", "delete", "demo", "hardware", "gpu0"); err == nil || !strings.Contains(err.Error(), "aborted") {
		t.Fatalf("a no must abort: %v", err)
	}
	if seen.calls != before {
		t.Error("a refused confirmation must send nothing")
	}
}

func TestMemoryClear_ConfirmationAndResult(t *testing.T) {
	s := newFakeAPIServer(t)
	seen := serveMemory(s, 200, `{"facts":3}`)
	before := seen.calls
	if _, _, err := s.kmctlWithInput(t, "\n", "memory", "clear", "demo"); err == nil || !strings.Contains(err.Error(), "aborted") {
		t.Fatalf("no answer must abort: %v", err)
	}
	if seen.calls != before {
		t.Fatal("an unconfirmed clear sent a request")
	}
	out, stderr, err := s.kmctlWithInput(t, "yes\n", "memory", "clear", "demo")
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "prompt", stderr, "Delete every fact of crew demo in namespace "+contextNS+"? This cannot be undone. [y/N]")
	assertContains(t, "clear", out, "3 fact(s) of crew demo in namespace "+contextNS+" cleared")
	if seen.method != http.MethodDelete || seen.path != memoryAPI || seen.query["scope"][0] != "crew" {
		t.Errorf("request = %s %s %v", seen.method, seen.path, seen.query)
	}
}

func TestMemoryClear_YesSkipsTheQuestionAndScopeNamesTheMoot(t *testing.T) {
	s := newFakeAPIServer(t)
	seen := serveMemory(s, 200, `{"facts":3}`)
	out, stderr, err := s.kmctl(t, "memory", "clear", "demo", "--yes", "--scope", "moot")
	if err != nil || stderr != "" || !strings.Contains(out, "of the Moot of namespace "+contextNS+" cleared") {
		t.Fatalf("out = %q stderr = %q err = %v", out, stderr, err)
	}
	if seen.query["scope"][0] != "moot" {
		t.Errorf("query = %v", seen.query)
	}
}

func TestMemoryClear_EmptyAndRefusals(t *testing.T) {
	s := newFakeAPIServer(t)
	serveMemory(s, 200, `{"facts":0}`)
	out, _, err := s.kmctl(t, "memory", "clear", "demo", "-y")
	if err != nil || !strings.Contains(out, "holds no facts") {
		t.Fatalf("out = %q err = %v", out, err)
	}
	for code, want := range map[int]string{403: "update on the Crew demo", 502: "WAS made", 404: "does not know crew demo"} {
		body := "forbidden"
		if code == 502 {
			body = "the change was made but could not be recorded"
		}
		serveMemory(s, code, body)
		_, _, err := s.kmctl(t, "memory", "clear", "demo", "--yes")
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%d: err = %v, want %q", code, err, want)
		}
	}
}

func TestMemoryWrite_ThroughTheReportServiceWhenNoAggregatedAPI(t *testing.T) {
	s := newFakeAPIServer(t)
	var seen []string
	s.proxy["kubemoot-operator-report/memory/"+contextNS+"/demo/facts/hardware/gpu0"] = func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RawQuery)
		_, _ = w.Write([]byte(`{"status":"accepted"}`))
	}
	s.proxy["kubemoot-operator-report/memory/"+contextNS+"/demo"] = func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RawQuery)
		_, _ = w.Write([]byte(`{"facts":1}`))
	}
	if _, _, err := s.kmctl(t, "memory", "add", "demo", "hardware", "gpu0", "v"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.kmctl(t, "memory", "clear", "demo", "-y"); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 || seen[0] != "PUT mode=add&scope=crew" || seen[1] != "DELETE scope=crew" {
		t.Errorf("seen = %v", seen)
	}
}

func TestMemoryWrite_NeedsAContext(t *testing.T) {
	s := newFakeAPIServer(t)
	serveMemory(s, 200, `{}`)
	_, _, err := s.kmctl(t, "memory", "clear", "demo", "-y", "--context", "nope")
	if err == nil {
		t.Fatal("a state-changing command must check the context first")
	}
}

func TestMemoryWrite_ForbiddenNamesTheReportAPIRightWithTheVerb(t *testing.T) {
	s := newFakeAPIServer(t)
	serveMemory(s, 403, "forbidden")
	_, _, err := s.kmctl(t, "memory", "add", "demo", "hardware", "gpu0", "v")
	assertContains(t, "add", hintOf(err), "kubectl auth can-i update crews.reports.kubemoot.ai/demo/memory")
	_, _, err = s.kmctl(t, "memory", "clear", "demo", "-y")
	assertContains(t, "clear", hintOf(err), "kubectl auth can-i delete crews.reports.kubemoot.ai/demo/memory")
}

func TestMemoryAdd_FromAFileAndTheValueLimits(t *testing.T) {
	s := newFakeAPIServer(t)
	seen := serveMemory(s, 200, `{}`)
	file := filepath.Join(t.TempDir(), "v.txt")
	if err := os.WriteFile(file, []byte("from a file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.kmctl(t, "memory", "add", "demo", "notes", "rack", "--from-file", file); err != nil || seen.body["text"] != "from a file" {
		t.Fatalf("err = %v, body = %v", err, seen.body)
	}
	if _, _, err := s.kmctl(t, "memory", "add", "demo", "notes", "rack", "--from-file", file+".missing"); err == nil {
		t.Error("a missing file must fail")
	}
	if _, _, err := s.kmctl(t, "memory", "add", "demo", "notes", "rack", "  "); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Errorf("empty value: %v", err)
	}
}

func TestMemoryAdd_ARefusedSizeSendsNothing(t *testing.T) {
	s := newFakeAPIServer(t)
	seen := serveMemory(s, 200, `{}`)
	before := seen.calls
	big := strings.Repeat("x", maxFactBody+1)
	for _, extra := range [][]string{{}, {"--dry-run"}} {
		_, _, err := s.kmctlWithInput(t, big, append([]string{"memory", "add", "demo", "notes", "rack", "--from-file", "-"}, extra...)...)
		if err == nil || !strings.Contains(err.Error(), "too large") {
			t.Errorf("%v: err = %v", extra, err)
		}
	}
	if seen.calls != before {
		t.Error("a value over the limit was sent")
	}
}

func TestMemoryWrite_UnauthorizedAndServerStatuses(t *testing.T) {
	for code, want := range map[int]string{401: "did not accept your credentials", 400: "bad body", 503: "cannot change memory"} {
		s := newFakeAPIServer(t)
		serveMemory(s, code, "bad body")
		_, _, err := s.kmctl(t, "memory", "delete", "demo", "hardware", "gpu0", "--yes")
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%d: err = %v, want %q", code, err, want)
		}
	}
}

func TestMemoryClear_UnreadableAnswerAndDryRuns(t *testing.T) {
	s := newFakeAPIServer(t)
	seen := serveMemory(s, 200, `not json`)
	_, _, err := s.kmctl(t, "memory", "clear", "demo", "-y", "--scope", "moot")
	if err == nil || !strings.Contains(err.Error(), "not readable") {
		t.Fatalf("err = %v", err)
	}
	before := seen.calls
	for _, args := range [][]string{{"edit", "demo", "a", "b", "v"}, {"clear", "demo"}} {
		out, _, err := s.kmctl(t, append([]string{"memory"}, append(args, "--dry-run")...)...)
		if err != nil || !strings.Contains(out, "would be") {
			t.Errorf("%v: %q %v", args, out, err)
		}
	}
	if seen.calls != before {
		t.Error("a dry run sent a request")
	}
}

// hintOf is the hint of a clierr error, which Error() does not carry.
func hintOf(err error) string {
	var ce *clierr.Error
	if errors.As(err, &ce) {
		return ce.Hint
	}
	return ""
}
