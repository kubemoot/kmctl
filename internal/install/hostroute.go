package install

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"
)

// Hosts a cluster's own tooling names for the machine it runs on.
const (
	hostMinikube = "host.minikube.internal"
	hostK3d      = "host.k3d.internal"
)

// minikubeLabel is on every node a minikube cluster makes.
const minikubeLabel = "minikube.k8s.io/name"

// HostRoute is the address the cluster reaches the host model server at (empty until a new kind cluster exists), and why.
type HostRoute struct {
	URL string
	Why string
}

// isLoopbackURL says whether the URL names this machine only, which a cluster cannot reach by that name.
func isLoopbackURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && isLoopbackHost(u.Hostname())
}

// isLoopbackHost is "localhost" or any loopback address (127.0.0.0/8, ::1): names a cluster cannot reach.
func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// HostRoute chooses the address by the target: a new kind cluster by its Docker network (read once it exists),
// Docker Desktop, minikube and k3d by the name their tooling gives the host, a cluster whose node is this machine
// by the node's own address, and otherwise the URL as given. A loopback URL for a remote cluster is refused.
// cluster is nil, and created false, for a cluster that does not exist yet (a new kind cluster in a dry run).
func (d *Deps) HostRoute(ctx context.Context, t Target, cluster Cluster, hostURL string, created bool) (HostRoute, error) {
	if !isLoopbackURL(hostURL) {
		return HostRoute{URL: hostURL, Why: "the server's own address, kept as given"}, nil
	}
	if t.New || strings.HasPrefix(t.Context, "kind-") {
		// an existing kind cluster (a rerun, or one the person made) has its Docker network already
		return d.kindRoute(ctx, hostURL, created || !t.New)
	}
	if name, why := nameByContext(t.Context, d.nodeLabels(ctx, cluster)); name != "" {
		return routeVia(hostURL, name, why)
	}
	if ip := d.ownNodeAddress(ctx, cluster); ip != "" {
		return routeVia(hostURL, ip, "the cluster's node is this machine ("+ip+"); Ollama must not be bound to 127.0.0.1 only, which the cluster cannot reach")
	}
	return HostRoute{}, stop(fmt.Sprintf("The model server at %s listens on this machine only, and context %s is a cluster that cannot reach it. Nothing was changed.", hostURL, t.Context),
		"The server must listen on an address the cluster can reach: start it on 0.0.0.0 (for Ollama set OLLAMA_HOST=0.0.0.0) and pass that address with --model-endpoint, or use --model-server cpu.")
}

// Line says the route in one sentence for the plan.
func (h HostRoute) Line() string {
	if h.URL == "" {
		return h.Why
	}
	return h.URL + " (" + h.Why + ")"
}

// routeVia is the host URL with its loopback name replaced by host, and the reason.
func routeVia(hostURL, host, why string) (HostRoute, error) {
	u, err := ClusterURL(hostURL, host)
	return HostRoute{URL: u, Why: why}, err
}

// kindRoute is the route for a new kind cluster: Docker Desktop names the host, a Linux engine's node reaches it at the
// gateway of the kind Docker network, which exists once kind has made the cluster.
func (d *Deps) kindRoute(ctx context.Context, hostURL string, created bool) (HostRoute, error) {
	if created || d.GOOS != goosLinux || d.dockerDesktop(ctx) {
		gw := d.HostGateway(ctx)
		return routeVia(hostURL, gw, "a kind cluster: its nodes reach this machine at "+gw)
	}
	return HostRoute{Why: "a kind cluster: its nodes reach this machine at the gateway of kind's Docker network, read once the cluster exists"}, nil
}

func (d *Deps) dockerDesktop(ctx context.Context) bool {
	out, err := d.Run.Run(ctx, "", toolDocker, "info", "--format", "{{.OperatingSystem}}")
	return err == nil && strings.Contains(out, "Docker Desktop")
}

// nameByContext is the name the cluster's tooling gives the host, from the context name or a node label.
func nameByContext(contextName string, labels []map[string]string) (name, why string) {
	switch {
	case contextName == contextDockerDesktop:
		return DockerDesktopHost, "Docker Desktop's Kubernetes: the node reaches this machine at " + DockerDesktopHost
	case contextName == "minikube" || strings.HasPrefix(contextName, "minikube-") || anyLabel(labels, minikubeLabel):
		return hostMinikube, "minikube: the node reaches this machine at " + hostMinikube
	case strings.HasPrefix(contextName, "k3d-"):
		return hostK3d, "k3d: the nodes reach this machine at " + hostK3d
	}
	return "", ""
}

func anyLabel(nodes []map[string]string, key string) bool {
	for _, l := range nodes {
		if _, ok := l[key]; ok {
			return true
		}
	}
	return false
}

func (d *Deps) nodeLabels(ctx context.Context, c Cluster) []map[string]string {
	if c == nil {
		return nil
	}
	nodes, err := c.Nodes(ctx)
	if err != nil {
		return nil
	}
	out := make([]map[string]string, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, n.Labels)
	}
	return out
}

// ownNodeAddress is the InternalIP of a node of the cluster that is one of this machine's own addresses (k3s on this
// machine), or "".
func (d *Deps) ownNodeAddress(ctx context.Context, c Cluster) string {
	if c == nil {
		return ""
	}
	nodes, err := c.Nodes(ctx)
	if err != nil {
		return ""
	}
	local := d.localAddrs()
	for _, n := range nodes {
		if n.InternalIP != "" && containsString(local, n.InternalIP) {
			return n.InternalIP
		}
	}
	return ""
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// localAddrs are this machine's addresses: LocalAddrs when a test sets it, else the network interfaces'.
func (d *Deps) localAddrs() []string {
	if d.LocalAddrs != nil {
		return d.LocalAddrs()
	}
	addrs, _ := net.InterfaceAddrs()
	var out []string
	for _, a := range addrs {
		if ipn, ok := a.(*net.IPNet); ok {
			out = append(out, ipn.IP.String())
		}
	}
	return out
}

// hostReachHint says what to do when the cluster cannot reach the host server at the address tried.
func hostReachHint(addr, goos string) string {
	how := "on Linux add Environment=\"OLLAMA_HOST=0.0.0.0\" in a systemd override (sudo systemctl edit ollama) and restart it"
	switch goos {
	case goosWindows:
		how = "on Windows set OLLAMA_HOST=0.0.0.0 as a user environment variable and restart Ollama"
	case goosDarwin:
		how = "on macOS run launchctl setenv OLLAMA_HOST 0.0.0.0 and restart Ollama"
	}
	return fmt.Sprintf("The cluster tried %s. Ollama listens only on 127.0.0.1 unless OLLAMA_HOST=0.0.0.0 is set: %s.", addr, how)
}
