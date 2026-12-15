package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/kubemoot/kmoot/internal/client"
	"github.com/kubemoot/kmoot/internal/clierr"
	"github.com/kubemoot/kubemoot/operator/pkg/bus"
)

// errorText is what a person sees of err: the message, the hint and the cause.
func errorText(err error) string {
	var e *clierr.Error
	if !errors.As(err, &e) {
		return err.Error()
	}
	var b bytes.Buffer
	_ = clierr.Write(&b, e, clierr.Format{Verbose: true})
	return b.String()
}

const controlBase = "demo-discussion/api/v1/discussions/demo/" + convID

// kmootWithInput runs a command with stdin text, as an answer to a question.
func (s *fakeAPIServer) kmootWithInput(t *testing.T, input string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	return s.kmootStdin(t, strings.NewReader(input), args...)
}

// kmootStdin runs kmoot with the given stdin. A strings.Reader stands for a person at a terminal
// (see TestMain); an *os.File that is not a terminal is a script's stdin.
func (s *fakeAPIServer) kmootStdin(t *testing.T, in io.Reader, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	f := client.NewFactory()
	f.OpenService = s.openService
	root := newRootCommand(f)
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetIn(in)
	root.SetArgs(append([]string{"--kubeconfig", s.kubeconfig, "--cache-dir", t.TempDir()}, args...))
	err = root.Execute()
	return out.String(), errOut.String(), err
}

type controlSeen struct {
	method  string
	query   map[string][]string
	headers http.Header
	calls   int
}

func serveControl(s *fakeAPIServer, key string, code int, body string) *controlSeen {
	seen := &controlSeen{}
	s.setProxy(key, func(w http.ResponseWriter, r *http.Request) {
		seen.method, seen.query, seen.headers = r.Method, r.URL.Query(), r.Header.Clone()
		seen.calls++
		if code >= 400 && !strings.HasPrefix(body, "{") {
			http.Error(w, body, code)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	})
	return seen
}

func TestConversationControls_SendTheVerb(t *testing.T) {
	for verb, past := range map[string]string{"stop": "stopped", "pause": "paused", "resume": "resumed"} {
		t.Run(verb, func(t *testing.T) {
			s := newFakeAPIServer(t)
			seen := serveControl(s, controlBase+"/"+verb, 200, `{"conversationId":"`+convID+`","action":"`+verb+`","threads":["t-1","t-2"]}`)
			out, _, err := s.kmoot(t, "conversation", verb, "demo", convID, "--reason", "ticket 9")
			if err != nil {
				t.Fatal(err)
			}
			assertContains(t, verb, out, past+" conversation "+convID, "2 thread(s) (t-1, t-2)")
			if seen.method != http.MethodPost {
				t.Errorf("method = %s", seen.method)
			}
			if got := seen.headers.Get("Authorization"); got != "Bearer fake-token" {
				t.Errorf("Authorization = %q", got)
			}
			if got := seen.headers.Get("Kubemoot-Access-Reason"); got != "ticket 9" {
				t.Errorf("reason header = %q", got)
			}
		})
	}
}

func TestConversationControls_Errors(t *testing.T) {
	cases := map[string]struct {
		verb string
		code int
		text string
		want []string
	}{
		"401":        {"stop", 401, "unauthorized", []string{"did not accept your Kubernetes token"}},
		"403":        {"stop", 403, "forbidden", []string{"refused your identity"}},
		"404":        {"pause", 404, "conversation not found", []string{"no conversation with that id that you may see on crew", "update on crews/conversations", "can pause it with --reason", "kubemoot-conversation-controller"}},
		"409 stop":   {"stop", 409, "the crew has just taken the question", []string{"no turn to stop yet", "just taken the question", "Stop again in a moment"}},
		"409 pause":  {"pause", 409, "the conversation has no running discussion", []string{"nothing to pause"}},
		"409 resume": {"resume", 409, "the conversation has no running discussion", []string{"nothing to resume"}},
		"400 reason": {"stop", 400, "acting on another caller's conversations needs a reason of 1 to 200 characters in the Kubemoot-Access-Reason header", []string{"wants a reason to stop", "--reason"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s := newFakeAPIServer(t)
			serveControl(s, controlBase+"/"+c.verb, c.code, c.text)
			_, _, err := s.kmoot(t, "conversation", c.verb, "demo", convID)
			if err == nil {
				t.Fatal("want an error")
			}
			assertContains(t, name, errorText(err), c.want...)
		})
	}
}

const erasureBody = `{"conversationId":"` + convID + `","threads":["t-1"],"deleted":{"history":1,"owner":1,"discussionMessages":14,` +
	`"coordinatorEvents":6,"workspaceObjects":2,"scheduled":0,"memoryFacts":3},` +
	`"kept":["logs and backups: erasing from NATS does not erase them"]}`

func TestConversationDelete_PrintsTheErasureReport(t *testing.T) {
	s := newFakeAPIServer(t)
	seen := serveControl(s, controlBase, 200, erasureBody)
	out, errOut, err := s.kmootWithInput(t, "y\n", "conversation", "delete", "demo", convID, "--reason", "erasure 88")
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "question", errOut, "Erase conversation "+convID+" of crew demo", "[y/N]")
	assertContains(t, "report", out, "erased conversation "+convID+" (1 thread(s))", fmt.Sprintf("  %-22s %d", "discussion messages", 14), fmt.Sprintf("  %-22s %d", "memory facts", 3),
		"not removed: logs and backups")
	if seen.method != http.MethodDelete || seen.calls != 1 {
		t.Errorf("method %s, calls %d", seen.method, seen.calls)
	}
	if _, has := seen.query["force"]; has {
		t.Error("force was sent without --force")
	}
	if seen.headers.Get("Kubemoot-Access-Reason") != "erasure 88" || seen.headers.Get("Authorization") != "Bearer fake-token" {
		t.Errorf("headers = %v", seen.headers)
	}
}

func TestConversationDelete_AsksFirst(t *testing.T) {
	for name, input := range map[string]string{"no": "n\n", "nothing": "", "other": "maybe\n"} {
		t.Run(name, func(t *testing.T) {
			s := newFakeAPIServer(t)
			seen := serveControl(s, controlBase, 200, erasureBody)
			_, _, err := s.kmootWithInput(t, input, "conversation", "delete", "demo", convID)
			if err == nil || !errors.Is(err, errCancelled) {
				t.Fatalf("err = %v", err)
			}
			if seen.calls != 0 {
				t.Error("the gateway was asked to delete without a yes")
			}
		})
	}
}

func TestConversationDelete_YesAndForce(t *testing.T) {
	s := newFakeAPIServer(t)
	seen := serveControl(s, controlBase, 200, erasureBody)
	_, errOut, err := s.kmoot(t, "conversation", "delete", "demo", convID, "--yes", "--force")
	if err != nil {
		t.Fatal(err)
	}
	if errOut != "" {
		t.Errorf("--yes still asked: %q", errOut)
	}
	if got := seen.query["force"]; len(got) != 1 || got[0] != "true" {
		t.Errorf("force = %v", got)
	}
}

func TestConversationDelete_NoDryRun(t *testing.T) {
	s := newFakeAPIServer(t)
	seen := serveControl(s, controlBase, 200, erasureBody)
	_, _, err := s.kmoot(t, "conversation", "delete", "demo", convID, "--dry-run", "--yes")
	if err == nil || !strings.Contains(errorText(err), "offers no dry run") {
		t.Fatalf("err = %v", err)
	}
	if seen.calls != 0 {
		t.Error("--dry-run reached the gateway")
	}
	help, _, _ := s.kmoot(t, "conversation", "delete", "--help")
	assertContains(t, "help", help, "offers no dry run")
	if strings.Contains(help, "--dry-run") && !strings.Contains(help, "no --dry-run") {
		t.Errorf("help advertises --dry-run:\n%s", help)
	}
}

func TestConversationDelete_Errors(t *testing.T) {
	cases := map[string]struct {
		code int
		text string
		want []string
	}{
		"401": {401, "unauthorized", []string{"did not accept your Kubernetes token"}},
		"403": {403, "forbidden", []string{"refused your identity"}},
		"404": {404, "conversation not found", []string{"no conversation with that id that you may see on crew", "delete on crews/conversations", "can delete it with --reason", "kubemoot-conversation-controller"}},
		"409": {409, "the conversation has a running discussion; stop it first, or pass force=true", []string{"has a running discussion", "--force", "kubectl kmoot conversation stop demo"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s := newFakeAPIServer(t)
			serveControl(s, controlBase, c.code, c.text)
			_, _, err := s.kmoot(t, "conversation", "delete", "demo", convID, "--yes")
			if err == nil {
				t.Fatal("want an error")
			}
			assertContains(t, name, errorText(err), c.want...)
		})
	}
}

func TestConversationDelete_PartialFailurePrintsWhatWasRemoved(t *testing.T) {
	s := newFakeAPIServer(t)
	body := strings.Replace(erasureBody, `"kept"`, `"failed":["workspace kubemoot_workspace"],"kept"`, 1)
	serveControl(s, controlBase, 500, body)
	out, _, err := s.kmoot(t, "conversation", "delete", "demo", convID, "--yes")
	if err == nil {
		t.Fatal("want an error")
	}
	assertContains(t, "report", out, "erased conversation "+convID, "failed: workspace kubemoot_workspace")
	assertContains(t, "error", errorText(err), "could not clear every store: workspace kubemoot_workspace", "Repeat the delete")
}

func TestConversationDelete_ServerErrorWithoutReport(t *testing.T) {
	s := newFakeAPIServer(t)
	serveControl(s, controlBase, 500, "boom")
	out, _, err := s.kmoot(t, "conversation", "delete", "demo", convID, "--yes")
	if err == nil || out != "" {
		t.Fatalf("err %v, out %q", err, out)
	}
	assertContains(t, "error", errorText(err), "answered HTTP 500")
}

func TestConversationControls_NoTokenInErrorsOrOutput(t *testing.T) {
	for _, args := range [][]string{
		{"conversation", "stop", "demo", convID},
		{"conversation", "delete", "demo", convID, "--yes"},
		{"conversation", "export", "demo", convID},
	} {
		s := newFakeAPIServer(t)
		serveControl(s, controlBase+"/stop", 401, "unauthorized")
		serveControl(s, controlBase, 401, "unauthorized")
		refuseExport(s, 401, "unauthorized")
		t.Chdir(t.TempDir())
		out, errOut, err := s.kmoot(t, args...)
		if err == nil {
			t.Fatalf("%v: want an error", args)
		}
		for _, text := range []string{out, errOut, errorText(err)} {
			if strings.Contains(text, "fake-token") {
				t.Errorf("%v: the token appears in %q", args, text)
			}
		}
	}
}

func TestConversationDelete_ConflictWithForce(t *testing.T) {
	s := newFakeAPIServer(t)
	serveControl(s, controlBase, 409, "the conversation has a running discussion; stop it first, or pass force=true")
	_, _, err := s.kmoot(t, "conversation", "delete", "demo", convID, "--yes", "--force")
	if err == nil {
		t.Fatal("want an error")
	}
	text := errorText(err)
	assertContains(t, "force conflict", text, "even with --force")
	if strings.Contains(text, "or delete it anyway with --force") {
		t.Errorf("the hint recommends the flag already given:\n%s", text)
	}
}

func TestConversationControls_UnexpectedAnswers(t *testing.T) {
	cases := map[string]struct {
		args []string
		key  string
		body string
	}{
		"stop with no result":   {[]string{"conversation", "stop", "demo", convID}, controlBase + "/stop", `{"hello":1}`},
		"stop with not JSON":    {[]string{"conversation", "stop", "demo", convID}, controlBase + "/stop", `ok`},
		"delete with no report": {[]string{"conversation", "delete", "demo", convID, "--yes"}, controlBase, `{"deleted":{}}`},
		"delete with not JSON":  {[]string{"conversation", "delete", "demo", convID, "--yes"}, controlBase, `ok`},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s := newFakeAPIServer(t)
			serveControl(s, c.key, 200, c.body)
			out, _, err := s.kmoot(t, c.args...)
			if err == nil || out != "" {
				t.Fatalf("err %v, out %q", err, out)
			}
			assertContains(t, name, errorText(err), "not a")
		})
	}
}

func TestConversationControls_ServerErrorWithUnparseableReport(t *testing.T) {
	s := newFakeAPIServer(t)
	serveControl(s, controlBase, 500, `{"conversationId":`)
	out, _, err := s.kmoot(t, "conversation", "delete", "demo", convID, "--yes")
	if err == nil || out != "" {
		t.Fatalf("err %v, out %q", err, out)
	}
}

func TestConversationControls_InvalidCrewNameAsksNothing(t *testing.T) {
	for _, verb := range []string{"stop", "pause", "resume", "delete"} {
		s := newFakeAPIServer(t)
		seen := serveControl(s, "Bad Crew-discussion/x", 200, "{}")
		_, _, err := s.kmoot(t, "conversation", verb, "Bad Crew", convID, "--yes")
		if err == nil || seen.calls != 0 {
			t.Errorf("%s: err %v, calls %d", verb, err, seen.calls)
		}
	}
}

func TestClean_StripsControlCharacters(t *testing.T) {
	if got := clean("a\x1b[31mb\nc d\te"); got != "a[31mbcde" {
		t.Errorf("clean = %q", got)
	}
	var b bytes.Buffer
	if err := writeErasure(&b, bus.ConversationErasure{ConversationID: "id\x1b[2J", Kept: []string{"k\rx"}}); err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(b.String(), "\x1b\r") {
		t.Errorf("control characters printed: %q", b.String())
	}
}
