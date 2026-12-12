package install

import (
	"fmt"
	"strings"
	"testing"
)

const ollamaDeploymentYAML = `# the model server
apiVersion: v1
kind: Namespace
metadata:
  name: ollama
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: ollama
spec:
  template:
    spec:
      containers:
        - name: sidecar
          image: busybox
        - name: ollama
          image: ollama/ollama:0.34.4
          env:
            - name: OLLAMA_KEEP_ALIVE
              value: 1h
`

func TestOllamaWithContextSetsTheWindowOnTheOllamaContainerOnly(t *testing.T) {
	out := ollamaWithContext(ollamaDeploymentYAML)
	expectContains(t, out, "name: OLLAMA_CONTEXT_LENGTH", fmt.Sprintf("value: \"%d\"", contextNoAccelerator), "name: OLLAMA_KEEP_ALIVE", "kind: Namespace", "image: busybox")
	expect(t, strings.Count(out, envContextLength) == 1, "set once: %s", out)
	expect(t, ollamaImageOf(out) == "ollama/ollama:0.34.4", "the image is unchanged: %q", ollamaImageOf(out))
}

func TestOllamaWithContextKeepsWhatTheReleaseSets(t *testing.T) {
	set := strings.Replace(ollamaDeploymentYAML, "- name: OLLAMA_KEEP_ALIVE", "- name: OLLAMA_CONTEXT_LENGTH\n              value: \"32768\"\n            - name: OLLAMA_KEEP_ALIVE", 1)
	expect(t, ollamaWithContext(set) == set, "the release's own window stays")
}

func TestOllamaWithContextLeavesWhatItCannotReadAsItWas(t *testing.T) {
	for name, manifest := range map[string]string{
		"empty":        "",
		"not yaml":     "kind: [unclosed",
		"no container": "kind: Deployment\nmetadata:\n  name: ollama\n",
		"not ollama":   "kind: Deployment\nspec:\n  template:\n    spec:\n      containers:\n        - name: web\n          image: x\n",
		"no workload":  "kind: Service\nmetadata:\n  name: ollama\n",
	} {
		expect(t, ollamaWithContext(manifest) == manifest, "%s changed", name)
	}
}

// The CPU model's pick declares the window the in-cluster Ollama is made with.
func TestCPUPickDeclaresTheWindowOllamaServes(t *testing.T) {
	in := &Installer{cpu: testCPUFacts(t, "testdata/manifests"), models: nil}
	pick, err := in.cpuPick()
	expect(t, err == nil && pick.Context == contextNoAccelerator && pick.contextLength(pick.Primary()) == 8192, "pick %+v, err %v", pick, err)
}

func TestOllamaWithContextReadsALeadingSeparatorAndKeepsTheOtherDocuments(t *testing.T) {
	out := ollamaWithContext("---\n" + ollamaDeploymentYAML + "---\napiVersion: v1\nkind: Service\nmetadata:\n  name: ollama\n")
	expectContains(t, out, "name: OLLAMA_CONTEXT_LENGTH", "kind: Namespace", "kind: Service")
	expect(t, strings.Count(out, "kind: Service") == 1 && strings.Count(out, "kind: Namespace") == 1, "documents kept once: %s", out)
}

func TestOllamaWithContextKeepsAnEnvEntryThatReadsAValue(t *testing.T) {
	manifest := strings.Replace(ollamaDeploymentYAML, "              value: 1h\n", "              valueFrom:\n                configMapKeyRef:\n                  name: ollama\n                  key: keep\n", 1)
	out := ollamaWithContext(manifest)
	expectContains(t, out, "configMapKeyRef", "key: keep", "name: OLLAMA_CONTEXT_LENGTH", fmt.Sprintf("value: \"%d\"", contextNoAccelerator))
}

func TestOllamaWithContextWithNoOllamaContainerChangesNothing(t *testing.T) {
	manifest := "---\n" + strings.Replace(ollamaDeploymentYAML, "- name: ollama", "- name: server", 1)
	expect(t, ollamaWithContext(manifest) == manifest, "a manifest without the container is returned as it was")
}
