package install

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// The addresses the install looks at on this machine when no endpoint is given: Ollama's default
// port, and the default port of vLLM and other OpenAI-compatible servers.
var defaultProbes = []string{"http://localhost:11434", "http://localhost:8000"}

// Engine kinds of a host model server.
const (
	EngineOllama = "ollama"
	EngineOpenAI = "openai"
)

// HostServer is a model server found on this machine.
type HostServer struct {
	Engine string // EngineOllama or EngineOpenAI
	Label  string // what to call it to a person: "Ollama", "vLLM", "an OpenAI-compatible server"
	// Version is the server's own version ("0.9.1"), read from Ollama's /api/version; empty when unread.
	Version string
	URL     string // base URL as this machine reaches it, without /v1
	Models  []string
	// Caps holds what Ollama's /api/show says each model can do; a model it could not read is absent.
	Caps map[string]ModelCaps
}

// ModelCaps is what a model can do, from Ollama's capabilities list.
type ModelCaps struct {
	Completion, Tools bool
}

// Chat is false only for a model Ollama says cannot complete (an embedding model): one that could not be
// read is offered.
func (h HostServer) Chat(model string) bool {
	c, ok := h.Caps[model]
	return !ok || c.Completion
}

// CanCallTools is false only for a model Ollama says lacks tools.
func (h HostServer) CanCallTools(model string) bool {
	c, ok := h.Caps[model]
	return !ok || c.Tools
}

// Local is true for a server on this machine, which the cluster reaches by another name; any other
// server is used at the address it was given.
func (h HostServer) Local() bool { return isLoopbackURL(h.URL) }

// Where names the server and where it runs, with no model count: "Ollama on this machine (http://localhost:11434)",
// or "Ollama at http://gaming-pc:11434" for a server that is not on this machine.
func (h HostServer) Where() string {
	if !h.Local() {
		return fmt.Sprintf("%s at %s", h.Name(), h.URL)
	}
	return fmt.Sprintf("%s on this machine (%s)", h.Name(), h.URL)
}

// Place is where the server runs, as a phrase after its name.
func (h HostServer) Place() string {
	if !h.Local() {
		return "at " + h.URL
	}
	return "on this machine"
}

// Name is the label with the version when it is known: "Ollama 0.9.1".
func (h HostServer) Name() string {
	if h.Version == "" {
		return h.Label
	}
	return h.Label + " " + h.Version
}

// cpuServerLine names the in-cluster CPU model server in the same form as HostServer.Where.
const cpuServerLine = "a small model on the CPU in the cluster (answers will be slow)"

// upperFirst capitalizes a leading article ("a small model", "an OpenAI-compatible server") for a menu
// label, and leaves a name such as vLLM as it is.
func upperFirst(s string) string {
	if strings.HasPrefix(s, "a ") || strings.HasPrefix(s, "an ") {
		return strings.ToUpper(s[:1]) + s[1:]
	}
	return s
}

// Describe is one line a person reads.
func (h HostServer) Describe() string {
	return fmt.Sprintf("%s at %s with %s", h.Name(), h.URL, modelCount(len(h.Models)))
}

// probeAddresses are the addresses to look at, in order: the --model-endpoint alone when it is given (a
// person's explicit address is never replaced by another server); else the one OLLAMA_HOST names, then the
// defaults. An address is listed once, whichever way it is named.
func probeAddresses(override, ollamaHost string) []string {
	if override != "" {
		base, err := ParseServerAddress(override)
		if err != nil {
			base = strings.TrimRight(override, "/") // validated before the install starts; probe it as given
		}
		return []string{base}
	}
	var out []string
	seen := map[string]bool{}
	candidates := defaultProbes
	if env, ok := OllamaHostURL(ollamaHost); ok {
		candidates = append([]string{env}, defaultProbes...)
	}
	for _, c := range candidates {
		if key := addressKey(c); !seen[key] {
			seen[key] = true
			out = append(out, c)
		}
	}
	return out
}

// addressKey names an address so that two spellings of it match: scheme, host (every name of this
// machine as one) and port.
func addressKey(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	host := u.Hostname()
	if isLoopbackHost(host) {
		host = thisMachine
	}
	return u.Scheme + schemeSeparator + net.JoinHostPort(host, u.Port())
}

// DetectHostServers looks for model servers: at override when it is given, else at the address
// ollamaHost (the OLLAMA_HOST value) names and at the default Ollama and OpenAI-compatible addresses
// on this machine. A server that does not answer is not an error.
func (d *Deps) DetectHostServers(ctx context.Context, override, ollamaHost string) []HostServer {
	var found []HostServer
	for _, base := range probeAddresses(override, ollamaHost) {
		if srv, ok := d.probe(ctx, base); ok {
			found = append(found, srv)
		}
	}
	return found
}

// probe asks one address what it is: Ollama answers /api/tags, an OpenAI-compatible server /v1/models.
func (d *Deps) probe(ctx context.Context, base string) (HostServer, bool) {
	if srv, ok := d.probeOllama(ctx, base); ok {
		return srv, true
	}
	return d.probeOpenAI(ctx, base)
}

// probeOpenAI is the server at base when it answers the OpenAI-compatible /v1/models; vLLM says so in owned_by.
func (d *Deps) probeOpenAI(ctx context.Context, base string) (HostServer, bool) {
	body, ok := d.fetch(ctx, base+"/v1/models")
	if !ok {
		return HostServer{}, false
	}
	var list struct {
		Data []struct {
			ID      string `json:"id"`
			OwnedBy string `json:"owned_by"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &list) != nil || list.Data == nil {
		return HostServer{}, false
	}
	srv := HostServer{Engine: EngineOpenAI, Label: "an OpenAI-compatible server", URL: base}
	for _, m := range list.Data {
		srv.Models = append(srv.Models, m.ID)
		if strings.EqualFold(m.OwnedBy, "vllm") {
			srv.Label = "vLLM"
		}
	}
	return srv, true
}

// probeOllama is the server at base when it answers Ollama's /api/tags.
func (d *Deps) probeOllama(ctx context.Context, base string) (HostServer, bool) {
	body, ok := d.fetch(ctx, base+"/api/tags")
	if !ok {
		return HostServer{}, false
	}
	var tags struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if json.Unmarshal(body, &tags) != nil || tags.Models == nil {
		return HostServer{}, false
	}
	srv := HostServer{Engine: EngineOllama, Label: "Ollama", URL: base, Version: d.ollamaVersion(ctx, base), Caps: map[string]ModelCaps{}}
	for _, m := range tags.Models {
		srv.Models = append(srv.Models, m.Name)
		if c, ok := d.showCaps(ctx, base, m.Name); ok {
			srv.Caps[m.Name] = c
		}
	}
	return srv, true
}

// versionRe is what a server version may look like; anything else is not taken as one.
var versionRe = regexp.MustCompile(`^[0-9][0-9A-Za-z.+-]{0,31}$`)

// ollamaVersion is the version Ollama reports at /api/version ({"version":"0.9.1"}), or "" when it does not say
// or says something that is not a version. It uses the same client and context as the rest of the detection.
func (d *Deps) ollamaVersion(ctx context.Context, base string) string {
	body, ok := d.fetch(ctx, base+"/api/version")
	if !ok {
		return ""
	}
	var v struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(body, &v) != nil || !versionRe.MatchString(v.Version) {
		return ""
	}
	return v.Version
}

// showCaps asks Ollama what a model can do (POST /api/show, "capabilities"). ok is false when it does not say.
func (d *Deps) showCaps(ctx context.Context, base, model string) (ModelCaps, bool) {
	body, _ := json.Marshal(map[string]string{fieldModel: model})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/show", bytes.NewReader(body))
	if err != nil {
		return ModelCaps{}, false
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := d.HTTP.Do(req)
	if err != nil {
		return ModelCaps{}, false
	}
	defer func() { _ = resp.Body.Close() }()
	var show struct {
		Capabilities []string `json:"capabilities"`
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || resp.StatusCode != http.StatusOK || json.Unmarshal(data, &show) != nil || len(show.Capabilities) == 0 {
		return ModelCaps{}, false
	}
	return ModelCaps{Completion: slices.Contains(show.Capabilities, "completion"), Tools: slices.Contains(show.Capabilities, "tools")}, true
}

// fetch GETs a URL and returns its body when the answer is 200.
func (d *Deps) fetch(ctx context.Context, target string) ([]byte, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, false
	}
	resp, err := d.HTTP.Do(req)
	if err != nil {
		return nil, false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return body, err == nil
}

// DockerDesktopHost is the name Docker Desktop (and OrbStack, Colima) give a container for the
// machine it runs on.
const DockerDesktopHost = "host.docker.internal"

// HostGateway is the address a kind node uses to reach this machine. Docker Desktop (macOS, Windows
// with WSL integration) names it host.docker.internal. A Linux engine has no such name: the node
// reaches the host at the gateway of the docker network kind uses, which exists once kind has
// made its cluster, so this runs after the cluster is up.
func (d *Deps) HostGateway(ctx context.Context) string {
	if d.GOOS != goosLinux {
		return DockerDesktopHost
	}
	if d.dockerDesktop(ctx) {
		return DockerDesktopHost
	}
	out, err := d.Run.Run(ctx, "", "docker", "network", "inspect", kindNetwork, "--format", "{{range .IPAM.Config}}{{.Gateway}} {{end}}")
	if err != nil {
		return DockerDesktopHost
	}
	for _, f := range strings.Fields(out) {
		if ip := net.ParseIP(f); ip != nil && ip.To4() != nil {
			return f
		}
	}
	return DockerDesktopHost
}

// ClusterURL is the address the cluster reaches a host server at: a loopback name becomes the host
// gateway, any other host (a server on the LAN) is kept.
func ClusterURL(hostURL, gateway string) (string, error) {
	u, err := url.Parse(hostURL)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("%q is not a URL", hostURL)
	}
	if isLoopbackHost(u.Hostname()) {
		if port := u.Port(); port != "" {
			u.Host = net.JoinHostPort(gateway, port)
		} else {
			u.Host = gateway
		}
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// hostModelServer is the chart's modelServers entry that registers a host server: its engine type, its
// address as the cluster reaches it, and one catalog model per model it serves. memoryMiB is the host
// RAM the fit gate may spend, since a host server's budget cannot be discovered from inside the cluster.
func hostModelServer(srv HostServer, clusterURL string, memoryMiB int64) map[string]any {
	entry := map[string]any{}
	if memoryMiB > 0 {
		entry["memoryMiB"] = memoryMiB
	}
	models := make([]map[string]any, 0, len(srv.Models))
	for _, m := range srv.Models {
		models = append(models, map[string]any{fieldModel: m})
	}
	entry["models"] = models
	if srv.Engine == EngineOllama {
		entry[fieldName] = "ollama-host"
		entry["type"] = EngineOllama
		entry[fieldEndpoint] = clusterURL
		return entry
	}
	servers := make([]map[string]any, 0, len(srv.Models))
	for _, m := range srv.Models {
		servers = append(servers, map[string]any{fieldModel: m, fieldEndpoint: clusterURL})
	}
	entry[fieldName] = "vllm-host"
	entry["type"] = "vllm"
	entry["servers"] = servers
	return entry
}
