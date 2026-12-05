package client

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// kubeconfigFor writes a kubeconfig whose one context has the given user stanza, for server.
func kubeconfigFor(t *testing.T, server, user string) *Factory {
	t.Helper()
	path := filepath.Join(t.TempDir(), "kubeconfig")
	cfg := fmt.Sprintf(`apiVersion: v1
kind: Config
current-context: c
clusters: [{name: k, cluster: {server: %q, insecure-skip-tls-verify: true}}]
users: [{name: u, user: %s}]
contexts: [{name: c, context: {cluster: k, user: u}}]
`, server, user)
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	f := NewFactory()
	f.ConfigFlags.KubeConfig = &path
	return f
}

func versionServer(code int) *httptest.Server {
	return httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = fmt.Fprintf(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","code":%d,"message":"x"}`, code)
	}))
}

func TestRequireContext(t *testing.T) {
	ok := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"major":"1","minor":"30"}`))
	}))
	defer ok.Close()
	denied, forbidden, broken := versionServer(401), versionServer(403), versionServer(500)
	defer denied.Close()
	defer forbidden.Close()
	defer broken.Close()
	dead := httptest.NewTLSServer(nil)
	deadURL := dead.URL
	dead.Close()

	for _, tc := range []struct {
		name, server, user, want string
	}{
		{"works", ok.URL, "{token: t}", ""},
		{"basic auth counts", ok.URL, "{username: a, password: b}", ""},
		{"no credentials", ok.URL, "{}", "no credentials"},
		{"refused credentials", denied.URL, "{token: t}", "did not accept the credentials"},
		{"forbidden is accepted", forbidden.URL, "{token: t}", ""},
		{"any answer means reachable", broken.URL, "{token: t}", ""},
		{"unreachable", deadURL, "{token: t}", "cannot reach the Kubernetes API server"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := kubeconfigFor(t, tc.server, tc.user).RequireContext(context.Background())
			switch {
			case tc.want == "" && err != nil:
				t.Errorf("want nil, got %v", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Errorf("want %q, got %v", tc.want, err)
			}
		})
	}
}

func TestRequireContext_KubeconfigProblems(t *testing.T) {
	f := kubeconfigFor(t, "http://127.0.0.1:1", "{token: t}")
	missing := "nope"
	f.ConfigFlags.Context = &missing
	if err := f.RequireContext(context.Background()); err == nil || !strings.Contains(err.Error(), `context "nope" is not in the kubeconfig`) {
		t.Errorf("a context not in the kubeconfig: %v", err)
	}
	bad := filepath.Join(t.TempDir(), "bad")
	_ = os.WriteFile(bad, []byte("{{{"), 0o600)
	g := NewFactory()
	g.ConfigFlags.KubeConfig = &bad
	if err := g.RequireContext(context.Background()); err == nil || !strings.Contains(err.Error(), "kubeconfig cannot be read") {
		t.Errorf("an unreadable kubeconfig: %v", err)
	}
	if err := noContextFactory(t).RequireContext(context.Background()); err == nil || !strings.Contains(err.Error(), "no Kubernetes context is selected") {
		t.Errorf("no current context: %v", err)
	}
}

func TestFactory_ClientsBuildFromAKubeconfig(t *testing.T) {
	srv := versionServer(500)
	defer srv.Close()
	f := kubeconfigFor(t, srv.URL, "{token: t}")
	if _, err := f.Dynamic(); err != nil {
		t.Error(err)
	}
	if _, err := f.Discovery(); err != nil {
		t.Error(err)
	}
	if _, err := f.RESTMapper(); err != nil {
		t.Error(err)
	}
	if got := f.CurrentContext(); got != "c" {
		t.Errorf("CurrentContext = %q", got)
	}
	ns := "team"
	f.ConfigFlags.Namespace = &ns
	if f.Namespace() != "team" {
		t.Error("Namespace flag")
	}
}

func TestCallerError(t *testing.T) {
	e := &CallerError{Err: fmt.Errorf("bad flag")}
	if e.Error() != "bad flag" || e.Unwrap() == nil {
		t.Errorf("CallerError = %v", e)
	}
}

func TestMootsAndReportsClient(t *testing.T) {
	reports := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/moots"):
			_, _ = w.Write([]byte(`{"items":[{"metadata":{"name":"team-a"}}]}`))
		case strings.HasSuffix(r.URL.Path, "/v1alpha1"):
			_, _ = w.Write([]byte(`{"groupVersion":"reports.kubemoot.ai/v1alpha1"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer reports.Close()
	f := kubeconfigFor(t, reports.URL, "{token: t}")
	moots, err := f.Moots(context.Background())
	if err != nil || len(moots) != 1 || moots[0].GetName() != "team-a" {
		t.Fatalf("Moots through the reports API = %v, %v", moots, err)
	}

}

func TestMoots_FallsBackToTheClusterList(t *testing.T) {
	plain := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/moots") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"apiVersion":"kubemoot.ai/v1alpha1","kind":"MootList","items":[{"apiVersion":"kubemoot.ai/v1alpha1","kind":"Moot","metadata":{"name":"b"}}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer plain.Close()
	moots, err := kubeconfigFor(t, plain.URL, "{token: t}").Moots(context.Background())
	if err != nil || len(moots) != 1 || moots[0].GetName() != "b" {
		t.Fatalf("Moots from the cluster list = %v, %v", moots, err)
	}

}

func TestMoots_AnInvalidCallerFailsBeforeARequest(t *testing.T) {
	g := kubeconfigFor(t, "https://127.0.0.1:1", "{token: t}")
	g.Caller.ServiceAccount = "not-valid"
	if _, _, err := g.ReportsClient(context.Background()); err == nil {
		t.Error("an invalid caller is an error")
	}
	if _, err := g.Moots(context.Background()); err == nil {
		t.Error("Moots with an invalid caller is an error")
	}
}
