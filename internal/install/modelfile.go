package install

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"sigs.k8s.io/yaml"

	"github.com/kubemoot/kmoot/internal/selfcmd"
)

// The names of the model servers the install registers; the record accepts nothing else.
const (
	serverOllamaHost  = "ollama-host"
	serverVLLMHost    = "vllm-host"
	serverOllamaLocal = "ollama-local"
)

// maxObjectName is the longest name a Model object may have; nameHashLen is the hash that ends a longer one.
const (
	maxObjectName = 63
	nameHashLen   = 8
)

var nonName = regexp.MustCompile(`[^a-z0-9-]+`)

// serverName is the name of the ModelServer the install registers for a choice.
func serverName(m ModelChoice) string {
	switch {
	case m.Host == nil:
		return serverOllamaLocal
	case m.Host.Engine == EngineOllama:
		return serverOllamaHost
	}
	return serverVLLMHost
}

// modelObjectName is the name of a Model: the server's, then the model's, as the chart names it.
func modelObjectName(server, model string) string {
	name := server + "-" + nonName.ReplaceAllString(strings.ToLower(model), "-")
	if len(name) > maxObjectName {
		// a cut name could equal another model's (a base and its copy differ only at the end): end it with a
		// short hash of the whole name, so each model keeps its own
		sum := sha256.Sum256([]byte(server + "/" + model))
		suffix := "-" + hex.EncodeToString(sum[:])[:nameHashLen]
		name = strings.TrimRight(name[:maxObjectName-len(suffix)], "-") + suffix
	}
	return strings.TrimRight(name, "-")
}

// modelObjectNames are the names of the Model objects the file holds for a pick.
func modelObjectNames(m ModelChoice) []string {
	names := make([]string, 0, len(m.Pick.Names))
	for _, n := range m.Pick.Names {
		names = append(names, modelObjectName(serverName(m), n))
	}
	if base := disabledBase(m); base != "" {
		names = append(names, modelObjectName(serverName(m), base))
	}
	return names
}

// disabledBase is the model Ollama reports that the crew must not call, or "" when there is none: with a
// context copy in use, the base model it was made from, which Ollama would serve at its short default window.
func disabledBase(m ModelChoice) string {
	if m.Pick.Base == "" {
		return ""
	}
	return withTag(m.Pick.Base)
}

// modelServerObject is the ModelServer for a choice, from the entry that describes it. url is the address
// the cluster reaches a host server at; memoryMiB is the host memory the fit gate may spend (0 leaves it out).
func modelServerObject(m ModelChoice, url string, memoryMiB int64, cpu CPUFacts) map[string]any {
	entry := cpu.server()
	if h := m.Host; h != nil {
		served := *h
		served.Models = m.Pick.Names
		entry = hostModelServer(served, url, memoryMiB)
	}
	spec := map[string]any{}
	for _, key := range []string{"type", fieldEndpoint, "servers"} {
		if v, ok := entry[key]; ok {
			spec[key] = v
		}
	}
	if memory, ok := entry["memoryMiB"]; ok {
		spec["scheduling"] = map[string]any{"memoryMiB": memory}
	}
	return object("ModelServer", serverName(m), spec)
}

// modelObjects are the Models for a pick: the chosen one first, with its context length. With a context
// copy in use, the last is the disabled Model of its base model: Ollama reports the base too, and the
// catalog would offer it at the short window Ollama serves it at.
func modelObjects(m ModelChoice) []map[string]any {
	objs := make([]map[string]any, 0, len(m.Pick.Names))
	for _, n := range m.Pick.Names {
		spec := map[string]any{fieldModel: n, "serverRef": serverName(m)}
		if cl := m.Pick.contextLength(n); cl > 0 {
			spec["contextLength"] = cl
		}
		objs = append(objs, object("Model", modelObjectName(serverName(m), n), spec))
	}
	if base := disabledBase(m); base != "" {
		spec := map[string]any{fieldModel: base, "serverRef": serverName(m), "disabled": true}
		objs = append(objs, object("Model", modelObjectName(serverName(m), base), spec))
	}
	return objs
}

func object(kind, name string, spec map[string]any) map[string]any {
	return map[string]any{
		"apiVersion": crdGroup + "/v1alpha1", fieldKind: kind,
		"metadata": map[string]any{fieldName: name, "namespace": operatorNS},
		"spec":     spec,
	}
}

// modelFileText is the whole file: a comment that says what to edit and how to apply it, the ModelServer
// and the Models.
func modelFileText(m ModelChoice, contextName, path, url, goos string, memoryMiB int64, cpu CPUFacts) (string, error) {
	var b strings.Builder
	b.WriteString(modelFileHeader(m, contextName, path, goos))
	docs := append([]map[string]any{modelServerObject(m, url, memoryMiB, cpu)}, modelObjects(m)...)
	for _, d := range docs {
		text, err := asYAML(d)
		if err != nil {
			return "", err
		}
		b.WriteString("---\n" + text)
	}
	return b.String(), nil
}

func modelFileHeader(m ModelChoice, contextName, path, goos string) string {
	lines := []string{
		"# The model server and the model the crew uses, written by kubectl kmoot install.",
		"#",
		"# To change the model, edit spec.model of the Model below (and spec.contextLength), then apply the file:",
		"#",
		"#   kubectl --context " + selfcmd.Arg(contextName, goos) + " apply -f " + selfcmd.Arg(path, goos),
		"#",
	}
	if m.Host != nil && m.Host.Engine == EngineOllama {
		lines = append(lines, "# When the Ollama tag changes, pull the new tag first, on the machine that runs Ollama:",
			"#", "#   ollama pull NEW_TAG", "#")
		lines = append(lines, contextHeader(m)...)
	} else {
		lines = append(lines, "# The model server in the cluster downloads the model when the Model changes.", "#")
	}
	lines = append(lines, "# kubectl kmoot uninstall removes these objects from the cluster and keeps this file.", "")
	return strings.Join(lines, "\n") + "\n"
}

// existingModels reads the models an earlier file holds. exists is false when there is no file; a file
// that cannot be read still exists, with no models listed.
func existingModels(path string) (models []string, exists bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, !os.IsNotExist(err)
	}
	for _, doc := range strings.Split(string(data), "\n---") {
		var obj struct {
			Kind string `json:"kind"`
			Spec struct {
				Model string `json:"model"`
			} `json:"spec"`
		}
		if yaml.Unmarshal([]byte(doc), &obj) == nil && obj.Kind == "Model" && obj.Spec.Model != "" {
			models = append(models, obj.Spec.Model)
		}
	}
	return models, true
}

// writeModelFile writes the file and returns its text.
func (r *run) writeModelFile(ctx context.Context) (string, error) {
	url, memoryMiB, err := r.hostAddress(ctx)
	if err != nil {
		return "", err
	}
	path := r.in.D.ModelFilePath()
	text, err := modelFileText(r.model, r.target.Context, path, url, r.in.D.GOOS, memoryMiB, r.in.cpu)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	return path, os.WriteFile(path, []byte(text), 0o600)
}

// hostAddress is the address the cluster reaches the host server at, and the host memory the fit gate may
// spend; both are empty for the CPU server in the cluster.
func (r *run) hostAddress(ctx context.Context) (string, int64, error) {
	h := r.model.Host
	if h == nil {
		return "", 0, nil
	}
	route, err := r.in.D.HostRoute(ctx, r.target, r.cluster, h.URL, true)
	if err != nil {
		return "", 0, err
	}
	url := route.URL
	r.hostURL = url
	var memory int64
	// the memory reading is this machine's: a server elsewhere has its own, which the install cannot read
	if reading, err := r.in.D.HostMemory(ctx); err == nil && h.Local() {
		memory = reading.FreeMiB
	}
	return url, memory, nil
}

// registerModel writes the model file and applies it: the ModelServer and the Models of the choice.
func (r *run) registerModel(ctx context.Context) error {
	path, err := r.writeModelFile(ctx)
	if err != nil {
		return err
	}
	r.msName = serverName(r.model)
	_, err = r.kubectl.Run(ctx, "", toolKubectl, "apply", "-f", path)
	return err
}

// contextHeader explains the configured model: why it exists and how to change its window.
func contextHeader(m ModelChoice) []string {
	p := m.Pick
	if p.Base == "" {
		return nil
	}
	return []string{
		fmt.Sprintf("# The last Model below, %s, is disabled on purpose: Ollama reports it too and would serve it at its short default", p.Base),
		"# window, so Kubemoot's catalog leaves it out and the crew can only use the configured model. A Model of",
		"# another name that points at the base model would still run at Ollama's 4096 window.",
		"#",
		fmt.Sprintf("# The crew uses %s, the Ollama model %s configured with its context window set to %d tokens.", p.Primary(), p.Base, p.Context),
		"# Kubemoot reaches Ollama through its OpenAI-compatible API, which cannot set the window, so Ollama",
		"# would serve its short default. To change the window, configure the model again with another num_ctx,",
		"# then set contextLength below to the same number and apply the file:",
		"#",
		fmt.Sprintf("#   curl %s/api/create -d '{\"model\":\"%s\",\"from\":\"%s\",\"parameters\":{\"num_ctx\":NEW}}'", m.Host.URL, p.Primary(), p.Base),
		"#",
	}
}
