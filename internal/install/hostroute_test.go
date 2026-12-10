package install

import (
	"context"
	"strings"
	"testing"

	"github.com/kubemoot/kmctl/internal/clierr"
)

// nodesCluster is a Cluster whose only answer is its nodes.
type nodesCluster struct {
	Cluster
	nodes []NodeInfo
}

func (n nodesCluster) Nodes(context.Context) ([]NodeInfo, error) { return n.nodes, nil }

func routeDeps(goos, dockerOS string) *Deps {
	run := newFakeRunner(func(c call) (string, error) {
		if c.Name == "docker" && len(c.Args) > 0 && c.Args[0] == "info" {
			return dockerOS, nil
		}
		if c.Name == "docker" && len(c.Args) > 1 && c.Args[1] == "inspect" {
			return "172.18.0.1 ", nil
		}
		return "", nil
	})
	return &Deps{GOOS: goos, Run: run, LocalAddrs: func() []string { return []string{"10.0.0.5", "192.168.1.9"} }}
}

func TestHostRouteByTarget(t *testing.T) {
	const loop = "http://localhost:11434"
	minikube := nodesCluster{nodes: []NodeInfo{{Name: "m", Labels: map[string]string{minikubeLabel: "dev"}}}}
	k3s := nodesCluster{nodes: []NodeInfo{{Name: "n", InternalIP: "192.168.1.9"}}}
	remote := nodesCluster{nodes: []NodeInfo{{Name: "n", InternalIP: "10.9.9.9"}}}
	rows := []struct {
		name    string
		d       *Deps
		t       Target
		c       Cluster
		url     string
		created bool
		wantURL string
		wantWhy string
		wantErr string
	}{
		{"new kind on linux, before it exists", routeDeps("linux", "Ubuntu"), Target{New: true}, nil, loop, false, "", "gateway of kind's Docker network", ""},
		{"new kind on linux, once it exists", routeDeps("linux", "Ubuntu"), Target{New: true}, nil, loop, true, "http://172.18.0.1:11434", "172.18.0.1", ""},
		{"new kind on macOS", routeDeps("darwin", ""), Target{New: true}, nil, loop, false, "http://host.docker.internal:11434", "host.docker.internal", ""},
		{"docker-desktop", routeDeps("linux", ""), Target{Context: "docker-desktop"}, nil, loop, false, "http://host.docker.internal:11434", "Docker Desktop", ""},
		{"minikube by name", routeDeps("linux", ""), Target{Context: "minikube"}, nil, loop, false, "http://host.minikube.internal:11434", "minikube", ""},
		{"minikube by node label", routeDeps("linux", ""), Target{Context: "dev"}, minikube, loop, false, "http://host.minikube.internal:11434", "minikube", ""},
		{"k3d", routeDeps("linux", ""), Target{Context: "k3d-lab"}, nil, loop, false, "http://host.k3d.internal:11434", "k3d", ""},
		{"k3s on this machine", routeDeps("linux", ""), Target{Context: "default"}, k3s, loop, false, "http://192.168.1.9:11434", "node is this machine", ""},
		{"remote cluster, loopback server", routeDeps("linux", ""), Target{Context: "prod"}, remote, loop, false, "", "", "cannot reach it"},
		{"remote cluster, unreadable nodes", routeDeps("linux", ""), Target{Context: "prod"}, nil, loop, false, "", "", "OLLAMA_HOST=0.0.0.0"},
		{"existing kind cluster", routeDeps("linux", "Ubuntu"), Target{Context: "kind-lab"}, nil, loop, false, "http://172.18.0.1:11434", "172.18.0.1", ""},
		{"127.0.0.2 is loopback too", routeDeps("linux", ""), Target{Context: "docker-desktop"}, nil, "http://127.0.0.2:11434", false, "http://host.docker.internal:11434", "Docker Desktop", ""},
		{"server on the LAN is kept", routeDeps("linux", ""), Target{Context: "prod"}, remote, "http://10.1.1.7:11434", false, "http://10.1.1.7:11434", "kept as given", ""},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			got, err := r.d.HostRoute(context.Background(), r.t, r.c, r.url, r.created)
			if r.wantErr != "" {
				expect(t, err != nil && strings.Contains(err.Error()+" "+clierrHint(err), r.wantErr), "want refusal %q, got %v", r.wantErr, err)
				return
			}
			expect(t, err == nil, "route: %v", err)
			expect(t, got.URL == r.wantURL, "url %q, want %q", got.URL, r.wantURL)
			expectContains(t, got.Line(), r.wantWhy)
		})
	}
}

func TestHostReachHintNamesTheAddressAndThePlatform(t *testing.T) {
	for goos, want := range map[string]string{"linux": "systemd override", "windows": "user environment variable", "darwin": "launchctl setenv"} {
		h := hostReachHint("http://172.18.0.1:11434", goos)
		expectContains(t, h, "http://172.18.0.1:11434", "OLLAMA_HOST=0.0.0.0", want)
	}
}

func TestLoopbackURL(t *testing.T) {
	for url, want := range map[string]bool{"http://localhost:1": true, "http://127.0.0.1:1": true, "http://[::1]:1": true, "http://10.0.0.1:1": false, "::bad": false, "": false} {
		expect(t, isLoopbackURL(url) == want, "%q", url)
	}
}

func clierrHint(err error) string {
	if e, ok := clierr.As(err); ok {
		return e.Hint
	}
	return ""
}

func TestLoopbackHostCoversTheWholeRange(t *testing.T) {
	for host, want := range map[string]bool{"localhost": true, "127.0.0.1": true, "127.0.0.2": true, "::1": true, "10.0.0.1": false, "example.com": false, "": false} {
		expect(t, isLoopbackHost(host) == want, "%q", host)
	}
	got, err := ClusterURL("http://127.0.0.2:8000/v1", "172.18.0.1")
	expect(t, err == nil && got == "http://172.18.0.1:8000/v1", "ClusterURL %q %v", got, err)
}
