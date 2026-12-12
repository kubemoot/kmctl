package install

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestDetectHostServers(t *testing.T) {
	ctx := context.Background()
	find := func(routes map[string]string) []HostServer {
		return newTestDeps(t, depsOpts{http: hostRoutes(routes)}).DetectHostServers(ctx, "", "")
	}
	oll := find(map[string]string{"/api/tags": ollamaTags})
	expect(t, len(oll) == 1 && oll[0].Engine == EngineOllama && oll[0].Label == "Ollama" && oll[0].URL == "http://localhost:11434" &&
		strings.Join(oll[0].Models, ",") == "qwen2.5:7b,llama3.2:3b", "ollama: %+v", oll)
	vl := find(map[string]string{"/v1/models": vllmModels})
	expect(t, len(vl) == 1 && vl[0].Engine == EngineOpenAI && vl[0].Label == "vLLM" && vl[0].URL == "http://localhost:8000", "vllm: %+v", vl)
	expect(t, len(find(map[string]string{})) == 0, "neither: found something")
	expect(t, len(find(map[string]string{"/api/tags": "<html>", "/v1/models": "nope"})) == 0, "not json: found something")
}

// hostRoutes serves the table at localhost:11434 for /api/tags and localhost:8000 for /v1/models, the
// addresses the install looks at.
func hostRoutes(routes map[string]string) http.RoundTripper {
	h := &hostFake{routes: routes}
	return h
}

// hostFake serves the routes, and lists from /api/tags the models a create or pull made.
type hostFake struct {
	routes map[string]string
	made   []string
}

func (h *hostFake) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host == "localhost:11434" && r.Method == http.MethodPost && (r.URL.Path == "/api/create" || r.URL.Path == "/api/pull") {
		body, _ := io.ReadAll(r.Body)
		h.made = append(h.made, nameIn(body))
	}
	return serveFunc(h.serve).RoundTrip(r)
}

func (h *hostFake) serve(host, path string) (string, bool) {
	switch {
	case host == "localhost:11434" && path == "/api/create":
		return `{"status":"success"}` + "\n", true
	case host == "localhost:11434" && path == "/api/tags":
		return h.tags()
	case (host == "localhost:11434" && path == "/api/version") || (host == "localhost:8000" && path == "/v1/models"):
		body, ok := h.routes[path]
		return body, ok
	}
	return "", false
}

// tags is the table's /api/tags with the models made since added.
func (h *hostFake) tags() (string, bool) {
	body, ok := h.routes["/api/tags"]
	var tags struct {
		Models []map[string]any `json:"models"`
	}
	if json.Unmarshal([]byte(body), &tags) != nil || len(h.made) == 0 {
		return body, ok
	}
	for _, m := range h.made {
		tags.Models = append(tags.Models, map[string]any{"name": m})
	}
	out, _ := json.Marshal(tags)
	return string(out), ok
}

func TestDetectHostServersOverrideAndBoth(t *testing.T) {
	ctx := context.Background()
	d := newTestDeps(t, depsOpts{http: serveFunc(func(host, path string) (string, bool) {
		if host == "gpu-box:9000" && path == "/api/tags" {
			return ollamaTags, true
		}
		return "", false
	})})
	got := d.DetectHostServers(ctx, "http://gpu-box:9000/", "")
	if len(got) != 1 || got[0].URL != "http://gpu-box:9000" {
		t.Errorf("override: %+v", got)
	}
	d = newTestDeps(t, depsOpts{http: hostRoutes(map[string]string{"/api/tags": ollamaTags, "/v1/models": vllmModels})})
	if got := d.DetectHostServers(ctx, "", ""); len(got) != 2 || got[0].Engine != EngineOllama || got[1].Engine != EngineOpenAI {
		t.Errorf("both: %+v", got)
	}
}

func TestHostGateway(t *testing.T) {
	ctx := context.Background()
	desktop := func(c call) (string, error) {
		if c.Name == "docker" && c.Args[0] == "info" {
			return "Docker Desktop", nil
		}
		return "", errors.New("unexpected")
	}
	for _, tc := range []struct {
		name string
		o    depsOpts
		want string
	}{
		{"macOS Docker Desktop", depsOpts{goos: "darwin"}, DockerDesktopHost},
		{"WSL with Docker Desktop integration", depsOpts{respond: desktop}, DockerDesktopHost},
		{"Linux engine: the kind network's gateway", depsOpts{}, "172.18.0.1"},
		{"Linux with no answer from docker", depsOpts{respond: func(call) (string, error) { return "", errors.New("x") }}, DockerDesktopHost},
	} {
		d := newTestDeps(t, tc.o)
		if tc.name == "Linux with no answer from docker" {
			d.runner.respond = func(call) (string, error) { return "", errors.New("x") }
		}
		if got := d.HostGateway(ctx); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestClusterURL(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"http://localhost:11434", "http://172.18.0.1:11434"},
		{"http://127.0.0.1:8000", "http://172.18.0.1:8000"},
		{"http://localhost", "http://172.18.0.1"},
		{"http://gpu-box:11434/", "http://gpu-box:11434"},
	} {
		got, err := ClusterURL(tc.in, "172.18.0.1")
		if err != nil || got != tc.want {
			t.Errorf("ClusterURL(%s) = %s, %v; want %s", tc.in, got, err, tc.want)
		}
	}
	if _, err := ClusterURL("::nonsense", "g"); err == nil {
		t.Error("a bad URL was accepted")
	}
}

func TestHostModelServerValues(t *testing.T) {
	oll := hostModelServer(HostServer{Engine: EngineOllama, Models: []string{"a:1", "b:2"}}, "http://g:11434", 8192)
	expect(t, oll["type"] == "ollama" && oll["endpoint"] == "http://g:11434" && oll["memoryMiB"] == int64(8192) && len(oll["models"].([]map[string]any)) == 2, "ollama entry: %v", oll)
	_, has := oll["servers"]
	expect(t, !has, "an ollama server must not carry spec.servers (the CRD refuses it)")
	vl := hostModelServer(HostServer{Engine: EngineOpenAI, Models: []string{"m"}}, "http://g:8000", 0)
	srv := vl["servers"].([]map[string]any)
	expect(t, vl["type"] == "vllm" && len(srv) == 1 && srv[0]["endpoint"] == "http://g:8000" && srv[0]["model"] == "m", "vllm entry: %v", vl)
	_, has = vl["endpoint"]
	expect(t, !has, "a vllm server must not carry spec.endpoint (the CRD refuses it)")
	_, has = vl["memoryMiB"]
	expect(t, !has, "an unknown memory budget must be left out")
}
