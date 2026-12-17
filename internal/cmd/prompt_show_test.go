package cmd

import (
	"bytes"
	"context"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/kubemoot/kmoot/internal/client"
)

const (
	showNS      = "pilot"
	showAgent   = "writer"
	showSystem  = "base words\n\ncrew words"
	showRatify  = "[RATIFY] check the draft"
	showLayers  = `{"persona.md":{"layer":"crew","module":"writer-system","use":"system"},"ratify.md":{"layer":"base","module":"kubemoot-base-ratify-md","use":"turn"}}`
	showBinding = `{"model":"m"}`
)

func policyData() map[string]string {
	return map[string]string{
		"system.txt": showSystem, "ratify.md": showRatify + "\n", "layers.json": showLayers, "model-binding.json": showBinding,
	}
}

func run(t *testing.T, data map[string]string, opts promptShowOptions) (string, error) {
	t.Helper()
	cs := fake.NewClientset(&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: showAgent + "-policy", Namespace: showNS}, Data: data})
	var out bytes.Buffer
	err := showPrompt(context.Background(), cs, showNS, showAgent, opts, &out)
	return out.String(), err
}

func TestPromptShowPrintsEveryFileUnderItsLayerMarker(t *testing.T) {
	out, err := run(t, policyData(), promptShowOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# --- system.txt [merged system files] ---\n" + showSystem, "# --- ratify.md [base: kubemoot-base-ratify-md] ---\n" + showRatify} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "model-binding") || strings.Contains(out, "layers.json") {
		t.Errorf("the model binding and layers.json are not prompts:\n%s", out)
	}
}

func TestPromptShowFilePrintsThatFileAlone(t *testing.T) {
	out, err := run(t, policyData(), promptShowOptions{file: "ratify.md"})
	if err != nil || out != showRatify+"\n" {
		t.Fatalf("out = %q, err = %v", out, err)
	}
}

func TestPromptShowLayersTable(t *testing.T) {
	out, err := run(t, policyData(), promptShowOptions{layers: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"FILE", "ratify.md", "turn", "base", "kubemoot-base-ratify-md", "system.txt", "merged"} {
		if !strings.Contains(out, want) {
			t.Errorf("table lacks %q:\n%s", want, out)
		}
	}
	one, err := run(t, policyData(), promptShowOptions{layers: true, file: "ratify.md"})
	if err != nil || strings.Contains(one, "system.txt") || !strings.Contains(one, "ratify.md") {
		t.Fatalf("one file's row: %q %v", one, err)
	}
}

// --layers with --file lists the one file's row: its layer, module and use, and no other file.
func TestPromptShowLayersWithFileListsOnlyThatRow(t *testing.T) {
	out, err := run(t, policyData(), promptShowOptions{layers: true, file: "ratify.md"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "FILE") || !strings.Contains(out, "ratify.md") || strings.Contains(out, "system.txt") {
		t.Errorf("one row expected:\n%s", out)
	}
	if _, err := run(t, policyData(), promptShowOptions{layers: true, file: "nope.md"}); err == nil {
		t.Error("an unknown file with --layers must fail")
	}
}

func TestPromptShowErrors(t *testing.T) {
	if _, err := run(t, policyData(), promptShowOptions{file: "nope.md"}); err == nil || !strings.Contains(err.Error(), "ratify.md") {
		t.Errorf("an unknown file must list the files the agent has: %v", err)
	}
	for _, reserved := range []string{"layers.json", "model-binding.json"} {
		if _, err := run(t, policyData(), promptShowOptions{file: reserved}); err == nil {
			t.Errorf("%s is not a prompt file", reserved)
		}
	}
	bad := policyData()
	bad["layers.json"] = "{not json"
	if _, err := run(t, bad, promptShowOptions{}); err == nil || !strings.Contains(err.Error(), "layers.json") {
		t.Errorf("a broken layers.json must be named: %v", err)
	}
	cs := fake.NewClientset()
	err := showPrompt(context.Background(), cs, showNS, "ghost", promptShowOptions{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "ghost-policy") {
		t.Errorf("a missing ConfigMap must be named: %v", err)
	}
}

// A policy written before layers existed holds system.txt and no layers.json: it still prints.
func TestPromptShowPolicyWithoutLayers(t *testing.T) {
	out, err := run(t, map[string]string{"system.txt": "old prompt"}, promptShowOptions{})
	if err != nil || !strings.Contains(out, "# --- system.txt [merged system files] ---\nold prompt") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
}

func TestPromptShowCommandShape(t *testing.T) {
	cmd := newPromptCommand(client.NewFactory())
	assertSubcommands(t, cmd, "list", "get", "show")
	for _, c := range cmd.Commands() {
		if c.Name() == "show" {
			for _, flag := range []string{"file", "layers"} {
				if c.Flags().Lookup(flag) == nil {
					t.Errorf("show has no --%s", flag)
				}
			}
		}
	}
}
