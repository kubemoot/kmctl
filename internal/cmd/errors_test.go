package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/kubemoot/kmctl/internal/client"
	"github.com/kubemoot/kmctl/internal/clierr"
	"github.com/kubemoot/kmctl/internal/conversation"
	"github.com/kubemoot/kmctl/internal/discussion"
	"github.com/kubemoot/kmctl/internal/svcforward"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// runOpts is how a test runs kmoot the way main does: whether stderr counts as a
// terminal, and the environment report reads.
type runOpts struct {
	styled bool
	env    map[string]string
	// open replaces the port-forward to a Service; nil keeps the real one.
	open client.BaseOpener
}

// runKmctl runs a command line through report, as Execute does, and returns what
// it wrote to stderr and the exit code.
func runKmctl(t *testing.T, o runOpts, args ...string) (string, int) {
	t.Helper()
	f := client.NewFactory()
	f.OpenService = o.open
	root := newRootCommand(f)
	var stderr bytes.Buffer
	root.SetOut(io.Discard)
	root.SetErr(&stderr)
	root.SetIn(strings.NewReader(""))
	root.SetArgs(append([]string{"--cache-dir", t.TempDir()}, args...))
	code := report(root, f, &stderr, o.styled, func(k string) string { return o.env[k] })
	return stderr.String(), code
}

// run runs a command line against the fake API server through report.
func (s *fakeAPIServer) run(t *testing.T, args ...string) (string, int) {
	t.Helper()
	return runKmctl(t, runOpts{open: s.openService}, append([]string{"--kubeconfig", s.kubeconfig}, args...)...)
}

// wantStderr checks that a failed command printed exactly want and exited 1.
func wantStderr(t *testing.T, label, got string, code int, want string) {
	t.Helper()
	wantExit := 1
	if strings.Contains(want, "Hint: Usage: ") {
		wantExit = 2 // a mistake in the command line
	}
	if code != wantExit {
		t.Errorf("%s: exit code %d, want %d", label, code, wantExit)
	}
	if got != want {
		t.Errorf("%s:\n got: %q\nwant: %q", label, got, want)
	}
}

// gatewayAnswers serves crew demo's gateway in contextNS with a fixed HTTP status.
func gatewayAnswers(s *fakeAPIServer, code int) {
	s.setProxy("demo-discussion/api/v1/discussions/demo", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "gateway says no", code)
	})
}

func TestErrors_CrewInAnotherNamespace(t *testing.T) {
	s := newFakeAPIServer(t)
	s.add("crews", "crew-homelab-pilot", "homelab-pilot", nil)
	got, code := s.run(t, "conversation", "ask", "homelab-pilot", "List the pods in the system namespace.")
	wantStderr(t, "one other namespace", got, code,
		"Error: no crew \"homelab-pilot\" in namespace \"team-a\"; found in \"crew-homelab-pilot\"\n"+
			"Hint: Pass -n crew-homelab-pilot\n")

	s.add("crews", "crew-b", "homelab-pilot", nil)
	got, code = s.run(t, "conversation", "watch", "homelab-pilot", "c-1")
	wantStderr(t, "two other namespaces, on watch", got, code,
		"Error: no crew \"homelab-pilot\" in namespace \"team-a\"; found in \"crew-b\", \"crew-homelab-pilot\"\n"+
			"Hint: Pass -n with one of those namespaces\n")
}

func TestErrors_CrewNowhere(t *testing.T) {
	s := newFakeAPIServer(t)
	got, code := s.run(t, "conversation", "ask", "ghost", "hi")
	wantStderr(t, "no such crew", got, code,
		"Error: no crew \"ghost\" in namespace \"team-a\"; no namespace has a crew of that name\n"+
			"Hint: Find it in every namespace with: kubectl kmoot crew list -A\n")
}

func TestErrors_CrewLookupForbiddenAcrossCluster(t *testing.T) {
	s := newFakeAPIServer(t)
	s.refuse = func(r *http.Request) (int, string) {
		if r.URL.Path == kubemootAPIPath+"/crews" {
			return http.StatusForbidden, `crews.kubemoot.ai is forbidden: User "dev" cannot list resource "crews" in API group "kubemoot.ai" at the cluster scope`
		}
		return 0, ""
	}
	got, code := s.run(t, "conversation", "ask", "homelab-pilot", "hi")
	wantStderr(t, "no cluster-wide list", got, code,
		"Error: no crew \"homelab-pilot\" in namespace \"team-a\"\n"+
			"Hint: Pass its namespace with -n. Find it in every namespace with: kubectl kmoot crew list -A\n")
}

func TestErrors_GatewayNotFound(t *testing.T) {
	s := newFakeAPIServer(t)
	s.add("crews", contextNS, "demo", nil)
	gatewayAnswers(s, http.StatusNotFound)
	got, code := s.run(t, "conversation", "ask", "demo", "hi")
	wantStderr(t, "gateway 404", got, code,
		"Error: the Moot door of namespace \"team-a\" was not found\n"+
			"Hint: Check the crew with: kubectl kmoot crew get demo -n team-a\n")
}

func TestErrors_GatewayNotReady(t *testing.T) {
	s := newFakeAPIServer(t)
	s.add("crews", contextNS, "demo", nil)
	got, code := s.run(t, "conversation", "ask", "demo", "hi") // the fake answers 503 for a gateway with no endpoints
	wantStderr(t, "gateway 503", got, code,
		"Error: the Moot door of namespace \"team-a\" is not ready\n"+
			"Hint: Its pods may still be starting. Check the crew with: kubectl kmoot crew get demo -n team-a\n")
}

func TestErrors_GatewayHTTPError(t *testing.T) {
	s := newFakeAPIServer(t)
	gatewayAnswers(s, http.StatusInternalServerError)
	got, code := s.run(t, "conversation", "ask", "demo", "hi")
	wantStderr(t, "gateway 500", got, code,
		"Error: the Moot door of namespace \"team-a\" answered HTTP 500\n"+
			"Hint: See its logs with: kubectl logs -n team-a svc/moot-door\n")
}

func TestErrors_StreamCut(t *testing.T) {
	defer discussion.SetResumeBounds(2, time.Millisecond)()
	s := newFakeAPIServer(t)
	s.setProxy("demo-discussion/api/v1/discussions/demo", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"conversationId": "c-1"})
	})
	s.setProxy("demo-discussion/api/v1/discussions/demo/c-1/stream", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"connected\"}\n\n")
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler) // drop the connection mid-stream
	})
	got, code := s.run(t, "conversation", "ask", "demo", "hi", "-o", "plain")
	wantStderr(t, "stream cut", got, code,
		"Error: the discussion stream closed before the crew answered; the discussion may still finish\n"+
			"Hint: Reattach: kubectl kmoot --kubeconfig "+s.kubeconfig+" conversation watch demo c-1 -n team-a\n")
}

func TestErrors_UnknownOutputMode(t *testing.T) {
	s := newFakeAPIServer(t)
	got, code := s.run(t, "conversation", "ask", "demo", "hi", "-o", "yaml")
	wantStderr(t, "conversation -o yaml", got, code, "Error: unknown output \"yaml\": want one of full, plain, json, quiet\n")

	s.srv.Close() // the format is checked before the cluster is called
	got, code = s.run(t, "crew", "list", "-o", "table")
	wantStderr(t, "crew list -o table", got, code, "Error: unsupported output format \"table\" (want one of \"yaml\", \"json\", \"kyaml\", \"name\")\nHint: Usage: kubectl kmoot crew list [flags] (see kubectl kmoot crew list --help)\n")
}

func TestErrors_BadFlagsAndArgs(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"crew", "list", "--bogus"},
			"Error: unknown flag: --bogus\nHint: Usage: kubectl kmoot crew list [flags] (see kubectl kmoot crew list --help)\n"},
		{[]string{"conversation", "ask", "demo"},
			"Error: accepts 2 arg(s), received 1\nHint: Usage: kubectl kmoot conversation ask CREW MESSAGE [flags] (see kubectl kmoot conversation ask --help)\n"},
		{[]string{"conversation", "ask", "demo", "hi", "--timeout", "soon"},
			"Error: invalid argument \"soon\" for \"--timeout\" flag: must be a duration like \"30s\" or \"5m\"\n" +
				"Hint: Usage: kubectl kmoot conversation ask CREW MESSAGE [flags] (see kubectl kmoot conversation ask --help)\n"},
		{[]string{"frobnicate"},
			"Error: unknown command \"frobnicate\" for \"kubectl kmoot\"\nHint: Usage: kubectl kmoot [flags] (see kubectl kmoot --help)\n"},
	}
	for _, c := range cases {
		got, code := runKmctl(t, runOpts{}, c.args...)
		wantStderr(t, strings.Join(c.args, " "), got, code, c.want)
	}
}

func TestErrors_ClusterUnreachable(t *testing.T) {
	s := newFakeAPIServer(t)
	s.srv.Close()
	s.gw.Close()
	for _, args := range [][]string{{"crew", "list"}, {"status"}, {"conversation", "ask", "demo", "hi"}} {
		got, code := s.run(t, args...)
		wantStderr(t, strings.Join(args, " "), got, code,
			"Error: cannot reach the Kubernetes API server (context \"fake\")\n"+
				"Hint: Check that the cluster is running and the context points at it: kubectl kmoot status\n")
	}
}

func TestErrors_NoKubeconfig(t *testing.T) {
	// An empty kubeconfig has no context; kmoot fails before any network call and
	// never falls back to client-go's localhost:8080, whatever listens there.
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	t.Setenv("KUBECONFIG", empty)
	const want = "Error: no Kubernetes cluster is configured (the kubeconfig has no current context)\n" +
		"Hint: Set KUBECONFIG or pass --kubeconfig, and pick a context with --context\n"
	got, code := runKmctl(t, runOpts{}, "crew", "list")
	wantStderr(t, "KUBECONFIG without a context", got, code, want)
	got, code = runKmctl(t, runOpts{}, "crew", "list", "--kubeconfig", empty)
	wantStderr(t, "--kubeconfig without a context", got, code, want)

	missing := filepath.Join(t.TempDir(), "kubeconfig")
	got, code = runKmctl(t, runOpts{}, "crew", "list", "--kubeconfig", missing)
	wantStderr(t, "missing --kubeconfig file", got, code,
		fmt.Sprintf("Error: kubeconfig file %q does not exist\nHint: Check the path passed with --kubeconfig\n", missing))
}

func TestErrors_UnknownContext(t *testing.T) {
	s := newFakeAPIServer(t)
	got, code := s.run(t, "crew", "list", "--context", "nope")
	wantStderr(t, "unknown context", got, code,
		"Error: context \"nope\" is not in the kubeconfig\nHint: List the contexts with: kubectl config get-contexts\n")
}

func TestErrors_Credentials(t *testing.T) {
	s := newFakeAPIServer(t)
	s.refuse = func(*http.Request) (int, string) { return http.StatusUnauthorized, "Unauthorized" }
	got, code := s.run(t, "crew", "list")
	wantStderr(t, "401", got, code,
		"Error: the Kubernetes API server did not accept your credentials (context \"fake\")\n"+
			"Hint: Log in again or refresh the credentials in your kubeconfig\n")
}

func TestErrors_Forbidden(t *testing.T) {
	s := newFakeAPIServer(t)
	s.refuse = func(*http.Request) (int, string) {
		return http.StatusForbidden, `crews.kubemoot.ai is forbidden: User "dev" cannot list resource "crews" in API group "kubemoot.ai" in the namespace "team-a"`
	}
	got, code := s.run(t, "crew", "list")
	wantStderr(t, "403 in a namespace", got, code,
		"Error: you are not allowed to list crews in namespace \"team-a\"\n"+
			"Hint: Ask a cluster admin for access, or check yours with: kubectl auth can-i --list -n team-a\n")

	s.refuse = nil
	s.openErr = apierrors.NewForbidden(schema.GroupResource{Resource: "pods/portforward"}, "demo-discussion-0",
		errors.New(`User "dev" cannot create resource "pods/portforward" in the namespace "team-a"`))
	got, code = s.run(t, "conversation", "ask", "demo", "hi")
	wantStderr(t, "403 on the port-forward", got, code,
		"Error: you are not allowed to reach the Moot door of namespace \"team-a\"\n"+
			"Hint: kmoot port-forwards to it, which takes get on services, list on pods, and create on pods/portforward; check yours with: kubectl auth can-i create pods/portforward -n team-a\n")
}

func TestErrors_GatewayHasNoReadyPod(t *testing.T) {
	s := newFakeAPIServer(t)
	s.openErr = fmt.Errorf("the service team-a/moot-door has %w", svcforward.ErrNoReadyPod)
	got, code := s.run(t, "conversation", "ask", "demo", "hi")
	wantStderr(t, "no ready pod", got, code,
		"Error: the Moot door of namespace \"team-a\" is not ready: the service team-a/moot-door has no ready pod\n"+
			"Hint: Its pods may still be starting. Check the crew with: kubectl kmoot crew get demo -n team-a\n")
}

func TestErrors_GatewayServiceSelectsNoPods(t *testing.T) {
	s := newFakeAPIServer(t)
	s.openErr = fmt.Errorf("the service team-a/moot-door %w", svcforward.ErrNoPodsSelected)
	got, code := s.run(t, "conversation", "ask", "demo", "hi")
	wantStderr(t, "no selector", got, code,
		"Error: the Service moot-door of the Moot door of namespace \"team-a\" selects no pods\n"+
			"Hint: A Service without a selector has nothing to forward to; the operator defines the Moot's door moot-door\n")
}

func TestErrors_GatewayPortForwardFails(t *testing.T) {
	s := newFakeAPIServer(t)
	s.openErr = errors.New("open the port-forward: connection refused")
	got, code := s.run(t, "conversation", "ask", "demo", "hi")
	wantStderr(t, "forward failed", got, code,
		"Error: could not reach the Moot door of namespace \"team-a\"\n"+
			"Hint: kmoot port-forwards to it, as kubectl port-forward does; check that you can with: kubectl port-forward -n team-a svc/moot-door 8080:80\n")
}

func TestErrors_ObjectNotFound(t *testing.T) {
	s := newFakeAPIServer(t)
	cases := map[string]string{
		"crew":    "Error: no crew \"ghost\" in namespace \"team-a\"\nHint: Find it in every namespace with: kubectl kmoot crew list -A\n",
		"prompt":  "Error: no prompt module \"ghost\" in namespace \"team-a\"\nHint: Find it in every namespace with: kubectl kmoot prompt list -A\n",
		"fitness": "Error: no fitness suite \"ghost\" in namespace \"team-a\"\nHint: Find it in every namespace with: kubectl kmoot fitness list -A\n",
	}
	for noun, want := range cases {
		got, code := s.run(t, noun, "get", "ghost")
		wantStderr(t, noun+" get", got, code, want)
	}
}

func TestErrors_KubemootNotInstalled(t *testing.T) {
	s := newFakeAPIServer(t)
	s.noKubemoot = true
	got, code := s.run(t, "crew", "list")
	wantStderr(t, "no kubemoot.ai", got, code,
		"Error: the cluster does not serve the Kubemoot API (kubemoot.ai)\n"+
			"Hint: Check that Kubemoot is installed and the context is the right one: kubectl kmoot status\n")
}

func TestErrors_UnknownKind(t *testing.T) {
	s := newFakeAPIServer(t)
	got, code := s.run(t, "apply", "-f", writeManifest(t, "apiVersion: kubemoot.ai/v1alpha1\nkind: Crw\nmetadata:\n  name: demo\n"))
	wantStderr(t, "apply kind Crw", got, code,
		"Error: the cluster has no such Kubemoot kind: no matches for kind \"Crw\" in version \"kubemoot.ai/v1alpha1\"\n"+
			"Hint: Check the kind's spelling; kubectl kmoot status shows whether Kubemoot is installed\n")
}

func TestErrors_MissingManifest(t *testing.T) {
	s := newFakeAPIServer(t)
	got, code := s.run(t, "apply", "-f", "no-such-file.yaml")
	wantStderr(t, "apply -f missing", got, code, "Error: file \"no-such-file.yaml\" does not exist\nHint: Check the path\n")
}

func TestErrors_VerboseShowsTheCause(t *testing.T) {
	s := newFakeAPIServer(t)
	s.srv.Close()
	s.gw.Close()
	const head = "Error: cannot reach the Kubernetes API server (context \"fake\")\n" +
		"Hint: Check that the cluster is running and the context points at it: kubectl kmoot status\n"
	for _, c := range []struct {
		label string
		o     runOpts
		flag  []string
	}{
		{"--verbose", runOpts{}, []string{"--verbose"}},
		{"-v", runOpts{}, []string{"-v"}},
		{"KMOOT_DEBUG=1", runOpts{env: map[string]string{"KMOOT_DEBUG": "1"}}, nil},
	} {
		args := append([]string{"--kubeconfig", s.kubeconfig, "crew", "list"}, c.flag...)
		got, code := runKmctl(t, c.o, args...)
		if code != 1 || !strings.HasPrefix(got, head+"Cause: ") || !strings.Contains(got, "connection refused") {
			t.Errorf("%s adds the underlying error on a third line, got %d:\n%s", c.label, code, got)
		}
	}
	got, _ := runKmctl(t, runOpts{env: map[string]string{"KMOOT_DEBUG": "0"}}, "--kubeconfig", s.kubeconfig, "crew", "list")
	if got != head {
		t.Errorf("KMOOT_DEBUG=0 is not verbose, got:\n%s", got)
	}
}

func TestErrors_StyledOnlyOnATerminal(t *testing.T) {
	plain, _ := runKmctl(t, runOpts{}, "frobnicate")
	if strings.Contains(plain, "\x1b[") {
		t.Errorf("non-terminal stderr has no escape codes: %q", plain)
	}
	styled, code := runKmctl(t, runOpts{styled: true}, "frobnicate")
	if code != 2 || !strings.Contains(styled, "\x1b[") || !strings.Contains(styled, "unknown command \"frobnicate\" for \"kubectl kmoot\"") {
		t.Errorf("terminal stderr colors the labels and keeps the message, got %q", styled)
	}
}

func TestErrors_ExplainedErrorPassesThrough(t *testing.T) {
	e := clierr.New("message", "hint", errors.New("cause"))
	if got := explain(fmt.Errorf("wrapped: %w", e), NewRootCommand(), client.NewFactory()); got != e {
		t.Errorf("an explanation a command gave is kept, got %+v", got)
	}
	plain := errors.New("something kmoot does not know")
	if got := explain(plain, NewRootCommand(), client.NewFactory()); got.Message != plain.Error() || got.Hint != "" {
		t.Errorf("an unknown error keeps its text with no hint, got %+v", got)
	}
}

func TestErrors_StreamCutKeepsBrokenPipe(t *testing.T) {
	pipe := fmt.Errorf("write: %w", syscall.EPIPE)
	if got := streamCut(pipe, conversation.Options{}); got != pipe {
		t.Errorf("a closed stdout is returned unchanged, got %v", got)
	}
}

func TestCrewNotFound_Messages(t *testing.T) {
	cases := []struct {
		found   []string
		listErr error
		want    string
	}{
		{nil, errors.New("forbidden"), `no crew "c" in namespace "ns"`},
		{nil, nil, `no crew "c" in namespace "ns"; no namespace has a crew of that name`},
		{[]string{"a"}, nil, `no crew "c" in namespace "ns"; found in "a"`},
		{[]string{"a", "b"}, nil, `no crew "c" in namespace "ns"; found in "a", "b"`},
	}
	for _, c := range cases {
		if got := crewNotFound("c", "ns", c.found, c.listErr).Message; got != c.want {
			t.Errorf("found %v, err %v: got %q, want %q", c.found, c.listErr, got, c.want)
		}
	}
}

func TestExitCode(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"a failure", errors.New("boom"), 1},
		{"a usage mistake", usageError{errors.New("bad flag")}, 2},
		{"an unknown command", errors.New(`unknown command "x" for "kubectl kmoot"`), 2},
		{"every agent failed", fmt.Errorf("wrapped: %w", conversation.ErrAllFailed), 3},
		{"an explicit code", exitError{code: 7, err: errors.New("x")}, 7},
		{"a usage mistake that is also explained", usageError{clierr.New("m", "h", nil)}, 2},
	} {
		if got := exitCode(tc.err); got != tc.want {
			t.Errorf("%s: exit %d, want %d", tc.name, got, tc.want)
		}
	}
}

// A declined confirmation prints "Cancelled." on its own line, exits 0 and changes nothing.
func TestReport_CancelledIsNotAFailure(t *testing.T) {
	s := newFakeAPIServer(t)
	s.add("crews", contextNS, "demo", nil)
	stderr, code := s.run(t, "delete", "crew", "demo")
	if code != 0 || !strings.HasSuffix(stderr, "\nCancelled.\n") {
		t.Errorf("exit %d, stderr %q; want 0 and Cancelled. on its own line", code, stderr)
	}
	if s.get("crews", "demo") == nil {
		t.Error("a declined delete removed the crew")
	}
}

// Without -v, a gateway that is not ready says why in its own words.
func TestErrors_GatewayNotReadyShowsItsOwnReason(t *testing.T) {
	s := newFakeAPIServer(t)
	s.add("crews", contextNS, "demo", nil)
	s.setProxy("demo-discussion/api/v1/discussions/demo", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "the bus is not connected yet", http.StatusServiceUnavailable)
	})
	got, code := s.run(t, "conversation", "ask", "demo", "hi")
	wantStderr(t, "503 with a reason", got, code,
		"Error: the Moot door of namespace \"team-a\" is not ready: the bus is not connected yet\n"+
			"Hint: Its pods may still be starting. Check the crew with: kubectl kmoot crew get demo -n team-a\n")
}

func TestNotReadyMessage(t *testing.T) {
	d := doorRef{namespace: "ns"}
	for in, want := range map[string]string{
		"":        `the Moot door of namespace "ns" is not ready`,
		"unknown": `the Moot door of namespace "ns" is not ready`,
		"boom":    `the Moot door of namespace "ns" is not ready: boom`,
	} {
		var err error
		if in != "" {
			err = errors.New(in)
		}
		if got := notReadyMessage(d, err); got != want {
			t.Errorf("notReadyMessage(%q) = %q, want %q", in, got, want)
		}
	}
}

// A missing required flag is a usage error, exit 2, for every command that marks one.
func TestRequiredFlagMissing_IsAUsageError(t *testing.T) {
	// The host's kubeconfig must not matter: a usage error is found before any cluster is read.
	empty := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", empty)
	for _, args := range [][]string{
		{"memory", "import", "demo"},
		{"model", "add", "tiny"},
		{"agent", "add", "x", "--role", "tooler", "--purpose", "p", "--no-input"},
	} {
		root := newRootCommand(client.NewFactory())
		root.SetOut(io.Discard)
		root.SetErr(io.Discard)
		root.SetArgs(args)
		err := root.Execute()
		if err == nil || exitCode(err) != 2 {
			t.Errorf("%v: %v (exit %d)", args, err, exitCode(err))
		}
	}
}

// Every command that marks a flag required is covered by the table above.
func TestRequiredFlagMissing_TableCoversEveryCommand(t *testing.T) {
	var found []string
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		c.Flags().VisitAll(func(f *pflag.Flag) {
			if _, ok := f.Annotations[cobra.BashCompOneRequiredFlag]; ok {
				found = append(found, c.CommandPath()+" --"+f.Name)
			}
		})
		for _, s := range c.Commands() {
			walk(s)
		}
	}
	walk(newRootCommand(client.NewFactory()))
	want := []string{"kubectl kmoot memory import --file", "kubectl kmoot model add --model-server"}
	sort.Strings(found)
	if !reflect.DeepEqual(found, want) {
		t.Errorf("commands with a required flag = %v, want %v: add the new one to the table above", found, want)
	}
}
