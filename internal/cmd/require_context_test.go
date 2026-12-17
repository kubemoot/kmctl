package cmd

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/kubemoot/kmoot/internal/client"
	"github.com/spf13/cobra"
)

// stateCommands lists every command that changes Kubemoot state, with arguments
// that pass its own argument checks, so the context check is what stops it.
var stateCommands = map[string][]string{
	"kubectl kmoot apply":               {"apply", "-f", "-"},
	"kubectl kmoot delete":              {"delete", "crew", "demo", "--yes"},
	"kubectl kmoot conversation ask":    {"conversation", "ask", "demo", "hi"},
	"kubectl kmoot conversation replay": {"conversation", "replay", "demo", "abc"},
	"kubectl kmoot conversation stop":   {"conversation", "stop", "demo", "abc"},
	"kubectl kmoot conversation pause":  {"conversation", "pause", "demo", "abc"},
	"kubectl kmoot conversation resume": {"conversation", "resume", "demo", "abc"},
	"kubectl kmoot conversation delete": {"conversation", "delete", "demo", "abc", "--yes"},
	"kubectl kmoot fitness run":         {"fitness", "run", "suite"},
	"kubectl kmoot fitness pause":       {"fitness", "pause", "suite"},
	"kubectl kmoot fitness resume":      {"fitness", "resume", "suite"},
	"kubectl kmoot memory add":          {"memory", "add", "demo", "t", "k", "v"},
	"kubectl kmoot memory edit":         {"memory", "edit", "demo", "t", "k", "v"},
	"kubectl kmoot memory delete":       {"memory", "delete", "demo", "t", "k", "--yes"},
	"kubectl kmoot memory clear":        {"memory", "clear", "demo", "--yes"},
	"kubectl kmoot memory import":       {"memory", "import", "demo", "-f", "memory.zip"},
	"kubectl kmoot fitness stop":        {"fitness", "stop", "suite", "--yes"},
	"kubectl kmoot mcp report pin":      {"mcp", "report", "pin", "r", "--verdict", "use"},
	"kubectl kmoot mcp report unpin":    {"mcp", "report", "unpin", "r"},
	"kubectl kmoot model add":           {"model", "add", "m", "--model-server", "s"},
	"kubectl kmoot moot create":         {"moot", "create", "pilot"},
	"kubectl kmoot crew delete":         {"crew", "delete", "demo", "--yes"},
	"kubectl kmoot moot delete":         {"moot", "delete", "pilot", "--yes"},
}

// readOrLocalCommands lists every command that does not change Kubemoot state: it
// reads the cluster, or works on this machine only.
var readOrLocalCommands = []string{
	"kubectl kmoot agent get", "kubectl kmoot agent list", "kubectl kmoot archetype list", "kubectl kmoot conversation artifact", "kubectl kmoot conversation export",
	"kubectl kmoot conversation list", "kubectl kmoot conversation get", "kubectl kmoot conversation placements",
	"kubectl kmoot conversation watch", "kubectl kmoot conversation workspace", "kubectl kmoot create", "kubectl kmoot crew describe", "kubectl kmoot crew get", "kubectl kmoot crew init", "kubectl kmoot agent add", "kubectl kmoot moot describe", "kubectl kmoot moot get", "kubectl kmoot options",
	"kubectl kmoot crew list", "kubectl kmoot crew wait", "kubectl kmoot dashboard token", "kubectl kmoot fitness download", "kubectl kmoot fitness get", "kubectl kmoot fitness list",
	"kubectl kmoot fitness scenarios", "kubectl kmoot info", "kubectl kmoot install", "kubectl kmoot uninstall", "kubectl kmoot login", "kubectl kmoot logout", "kubectl kmoot mcp report get", "kubectl kmoot mcp report list",
	"kubectl kmoot memory export", "kubectl kmoot model footprint", "kubectl kmoot model list", "kubectl kmoot model server get",
	"kubectl kmoot model server list", "kubectl kmoot moot list", "kubectl kmoot prompt get", "kubectl kmoot prompt list", "kubectl kmoot prompt show", "kubectl kmoot status", "kubectl kmoot version",
}

func runnableCommands(c *cobra.Command) []*cobra.Command {
	var all []*cobra.Command
	if c.Runnable() && !isGroup(c) {
		all = append(all, c)
	}
	for _, s := range c.Commands() {
		all = append(all, runnableCommands(s)...)
	}
	return all
}

// classificationProblem says what is wrong with how c is classified, or "".
func classificationProblem(c *cobra.Command) string {
	path := c.CommandPath()
	_, isState := stateCommands[path]
	isRead := slices.Contains(readOrLocalCommands, path)
	switch {
	case isState && isRead:
		return path + " is listed as both state-changing and read-only"
	case !isState && !isRead:
		return path + " is not classified: add changesState() to its Annotations, or list it in readOrLocalCommands"
	case isState && !changesClusterState(c):
		return path + " changes state but is not declared with changesState()"
	case isRead && changesClusterState(c):
		return path + " is declared state-changing but listed as read or local"
	}
	return ""
}

// Every command is classified: a new command is either declared state-changing
// (and then gets the context check) or listed as read or local, or this fails.
func TestEveryCommandIsClassified(t *testing.T) {
	root := newRootCommand(client.NewFactory())
	for _, c := range runnableCommands(root) {
		if msg := classificationProblem(c); msg != "" {
			t.Error(msg)
		}
	}
	for path := range stateCommands {
		if c, _, err := root.Find(strings.Fields(path)[2:]); err != nil || c.CommandPath() != path {
			t.Errorf("stateCommands lists %q, which is not a command", path)
		}
	}
}

// recorder counts the requests a fake API server receives and can refuse them.
type recorder struct {
	mu       sync.Mutex
	requests []string
}

func (r *recorder) saw() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.requests)
}

func (r *recorder) hook(unauthorized bool) func(*http.Request) (int, string) {
	return func(req *http.Request) (int, string) {
		r.mu.Lock()
		r.requests = append(r.requests, req.Method+" "+req.URL.Path)
		r.mu.Unlock()
		if unauthorized {
			return http.StatusUnauthorized, "Unauthorized"
		}
		return 0, ""
	}
}

func writeKubeconfig(t *testing.T, server, current string) string {
	t.Helper()
	kc := `apiVersion: v1
kind: Config
clusters:
- name: fake
  cluster:
    server: ` + server + `
    insecure-skip-tls-verify: true
users:
- name: fake
  user:
    token: fake-token
contexts:
- name: fake
  context:
    cluster: fake
    user: fake
current-context: ` + current + "\n"
	p := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(p, []byte(kc), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// runState runs a command line and returns its stderr and exit code.
func runState(t *testing.T, s *fakeAPIServer, args ...string) (string, int) {
	t.Helper()
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	f := client.NewFactory()
	f.OpenService = s.openService
	root := newRootCommand(f)
	var stderr bytes.Buffer
	root.SetOut(io.Discard)
	root.SetErr(&stderr)
	root.SetIn(strings.NewReader(""))
	root.SetArgs(append([]string{"--cache-dir", t.TempDir()}, args...))
	code := report(root, f, &stderr, false, func(string) string { return "" })
	return stderr.String(), code
}

func TestStateChangingCommandsNeedAUsableContext(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, s *fakeAPIServer) []string // kubeconfig flags
		want  string
		reqs  []string // the only requests the server may see
	}{
		{"no kubeconfig", func(t *testing.T, _ *fakeAPIServer) []string {
			return []string{"--kubeconfig", filepath.Join(t.TempDir(), "absent")}
		}, "kubeconfig cannot be read", nil},
		{"empty current-context", func(t *testing.T, s *fakeAPIServer) []string {
			return []string{"--kubeconfig", writeKubeconfig(t, s.srv.URL, `""`)}
		}, "no Kubernetes context is selected", nil},
		{"missing --context", func(t *testing.T, s *fakeAPIServer) []string {
			return []string{"--kubeconfig", writeKubeconfig(t, s.srv.URL, "fake"), "--context", "nope"}
		}, `context "nope" is not in the kubeconfig`, nil},
		{"credentials refused", func(t *testing.T, s *fakeAPIServer) []string {
			return []string{"--kubeconfig", writeKubeconfig(t, s.srv.URL, "fake")}
		}, `did not accept the credentials of context "fake"`, []string{"GET /version"}},
	}
	for _, tc := range cases {
		for path, args := range stateCommands {
			t.Run(tc.name+"/"+path, func(t *testing.T) {
				s := newFakeAPIServer(t)
				rec := &recorder{}
				s.refuse = rec.hook(tc.name == "credentials refused")
				stderr, code := runState(t, s, append(tc.setup(t, s), args...)...)
				if code != 1 || !strings.Contains(stderr, tc.want) || !strings.Contains(stderr, "Hint:") {
					t.Errorf("exit %d, stderr %q; want exit 1 naming %q with a hint", code, stderr, tc.want)
				}
				if got := rec.saw(); !slices.Equal(got, tc.reqs) {
					t.Errorf("requests = %v, want %v", got, tc.reqs)
				}
			})
		}
	}
}

func TestStateChangingCommandWithAUsableContextProceeds(t *testing.T) {
	s := newFakeAPIServer(t)
	s.add("crews", contextNS, "demo", nil)
	if _, stderr, err := s.kmoot(t, "delete", "crew", "demo", "--yes"); err != nil {
		t.Fatalf("delete with a good context: %v (%s)", err, stderr)
	}
}

func TestLocalCommandsWorkWithoutAKubeconfig(t *testing.T) {
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	absent := filepath.Join(t.TempDir(), "absent")
	dir := t.TempDir()
	for _, args := range [][]string{
		{"version", "--client"},
		{"completion", "bash"},
		{"create", "demo", "--no-input", "--dir", dir},
		{"crew", "init", "demo2", "--no-input", "--dir", dir},
	} {
		f := client.NewFactory()
		root := newRootCommand(f)
		root.SetOut(io.Discard)
		root.SetErr(io.Discard)
		root.SetArgs(append([]string{"--kubeconfig", absent}, args...))
		if err := root.Execute(); err != nil {
			t.Errorf("%v: %v", args, err)
		}
	}
}

// A mistake in the command line is reported as that, before any request is made, so it does not
// depend on the cluster answering.
func TestUsageMistakesAreReportedBeforeConnecting(t *testing.T) {
	s := newFakeAPIServer(t)
	s.srv.Close()
	for _, args := range [][]string{
		{"moot", "create", "Bad_Name"},
		{"moot", "create", "ok", "--namespace-pattern", "no-star"},
		{"apply"},
		{"apply", "-f", "x.yaml", "-o", "table"},
		{"delete"},
		{"delete", "crew"},
		{"delete", "-f", "x.yaml", "crew", "a"},
		{"delete", "crew", "a", "-o", "bogus"},
		{"crew", "delete", "demo", "-o", "bogus"},
	} {
		stderr, code := s.run(t, args...)
		if code != 2 || strings.Contains(stderr, "cannot reach") {
			t.Errorf("%v: exit %d, stderr %q; want a usage error and no connection", args, code, stderr)
		}
	}
	// A valid command line does connect, and says so.
	stderr, code := s.run(t, "moot", "create", "ok")
	if code != 1 || !strings.Contains(stderr, "cannot reach") {
		t.Errorf("a valid command against a dead cluster: exit %d, stderr %q", code, stderr)
	}
}
