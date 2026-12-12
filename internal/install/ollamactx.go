package install

import (
	"bufio"
	"errors"
	"io"
	"strconv"
	"strings"

	yamlutil "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"
)

// ollamaContainerName is the container of the model server in ollama.yaml.
const ollamaContainerName = "ollama"

// envContextLength is the setting with which Ollama serves every model at one context window. Without it Ollama
// serves its short default (4096 tokens on a small machine), though the Model declares more.
const envContextLength = "OLLAMA_CONTEXT_LENGTH"

// ollamaWithContext is the installer's ollama.yaml with the window without an accelerator (contextNoAccelerator) set
// on the ollama container of its Deployment, unless the release sets it already. The documents are read with the
// YAML stream reader, so a leading "---" or a "---" inside a block is not mistaken for a separator, and every other
// document is kept as it was. A manifest that cannot be read, or has no such container, is returned as it was: the
// release's own manifest decides.
func ollamaWithContext(manifest string) string {
	reader := yamlutil.NewYAMLReader(bufio.NewReader(strings.NewReader(manifest)))
	var docs []string
	changed := false
	for {
		raw, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return manifest
		}
		doc := string(raw)
		if out, ok := deploymentWithContext(doc); ok {
			doc, changed = out, true
		}
		docs = append(docs, strings.TrimRight(doc, "\n")+"\n")
	}
	if !changed {
		return manifest
	}
	return strings.Join(docs, "---\n")
}

// deploymentWithContext is one YAML document with OLLAMA_CONTEXT_LENGTH added to the container named ollama of a
// Deployment, and whether it was changed.
func deploymentWithContext(doc string) (string, bool) {
	var obj map[string]any
	if yaml.Unmarshal([]byte(doc), &obj) != nil || obj["kind"] != "Deployment" {
		return doc, false
	}
	c := ollamaContainer(obj)
	if c == nil {
		return doc, false
	}
	env, _ := c["env"].([]any)
	for _, e := range env {
		if m, ok := e.(map[string]any); ok && m["name"] == envContextLength {
			return doc, false
		}
	}
	c["env"] = append(env, map[string]any{"name": envContextLength, "value": strconv.Itoa(contextNoAccelerator)})
	out, err := yaml.Marshal(obj)
	if err != nil {
		return doc, false
	}
	return string(out), true
}

// ollamaContainer is the container named ollama of a Deployment, nil when there is none.
func ollamaContainer(deployment map[string]any) map[string]any {
	spec, _ := deployment["spec"].(map[string]any)
	template, _ := spec["template"].(map[string]any)
	podSpec, _ := template["spec"].(map[string]any)
	containers, _ := podSpec["containers"].([]any)
	for _, c := range containers {
		if m, ok := c.(map[string]any); ok && m["name"] == ollamaContainerName {
			return m
		}
	}
	return nil
}
