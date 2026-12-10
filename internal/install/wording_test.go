package install

import (
	"context"
	"strings"
	"testing"

	"github.com/kubemoot/kmctl/internal/clierr"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

func operatorDeployment(image string) runtime.Object {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]any{"name": "kubemoot-operator", "namespace": "kubemoot"},
		"spec": map[string]any{"template": map[string]any{"spec": map[string]any{
			"containers": []any{map[string]any{"name": "manager", "image": image}}}}},
	}}
}

func TestImageTag(t *testing.T) {
	for image, want := range map[string]string{
		"ghcr.io/kubemoot/operator:0.97.0":            "0.97.0",
		"ghcr.io/kubemoot/operator:0.97.0@sha256:abc": "0.97.0",
		"localhost:5000/kubemoot/operator":            "",
		"localhost:5000/kubemoot/operator:1.2.3-rc.4": "1.2.3-rc.4",
		"ghcr.io/kubemoot/operator:latest":            "",
		"ghcr.io/kubemoot/operator@sha256:abc":        "",
		"":                                            "",
	} {
		if got := imageTag(image); got != want {
			t.Errorf("imageTag(%q) = %q, want %q", image, got, want)
		}
	}
}

func TestInstalledVersionIsReadInOrder(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		chart string
		image string
		want  string
	}{
		{"the Helm release wins", "0.97.0", "ghcr.io/kubemoot/operator:0.96.0", "0.97.0"},
		{"the Deployment image tag when Helm says nothing", "", "ghcr.io/kubemoot/operator:0.96.0", "0.96.0"},
		{"unknown when neither says", "", "", ""},
		{"unknown when the image has no tag", "", "ghcr.io/kubemoot/operator", ""},
	} {
		var objs []runtime.Object
		if tc.image != "" {
			objs = append(objs, operatorDeployment(tc.image))
		}
		cluster := newTestCluster(t, clusterOpts{crds: []string{"crews.kubemoot.ai"}, objects: objs})
		d := newTestDeps(t, depsOpts{contexts: []string{"prod"}, cluster: cluster, helmInstalled: tc.chart != "", chartVersion: tc.chart})
		if got := d.installedVersion(ctx, cluster, "prod"); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestInstalledVersionSurvivesBadHelmOutput(t *testing.T) {
	cluster := newTestCluster(t, clusterOpts{objects: []runtime.Object{operatorDeployment("ghcr.io/kubemoot/operator:0.95.0")}})
	d := newTestDeps(t, depsOpts{contexts: []string{"prod"}, cluster: cluster, respond: func(c call) (string, error) {
		if c.Name == "helm" {
			return "not json {", nil
		}
		return "", nil
	}})
	// helm status fails to parse, so the Deployment is read
	d.Run = newFakeRunner(func(c call) (string, error) {
		if c.Name == "helm" {
			return "not json {", nil
		}
		return "", nil
	})
	if got := d.installedVersion(context.Background(), cluster, "prod"); got != "0.95.0" {
		t.Errorf("got %q", got)
	}
	d.Run = newFakeRunner(func(call) (string, error) { return "", errFake })
	if got := d.installedVersion(context.Background(), newTestCluster(t, clusterOpts{}), "prod"); got != "" {
		t.Errorf("a failed read gave %q", got)
	}
}

var errFake = clierr.New("boom", "", nil)

func TestPreflightNamesTheInstalledVersionInTheNote(t *testing.T) {
	ctx := context.Background()
	cluster := newTestCluster(t, clusterOpts{crds: []string{"crews.kubemoot.ai"}})
	d := newTestDeps(t, depsOpts{contexts: []string{"prod"}, cluster: cluster, helmInstalled: true, chartVersion: "0.97.0"})
	_, _, err := d.Preflight(ctx, "prod", nil)
	if got := contextNote(err); got != "already has Kubemoot 0.97.0; kmctl does not install over it" {
		t.Errorf("note = %q", got)
	}
	// the refusal itself is unchanged
	ce, ok := clierr.As(err)
	if !ok || !strings.Contains(ce.Message, "Kubemoot is already installed in context prod") || !strings.Contains(ce.Hint, "kmctl uninstall --context prod") {
		t.Errorf("refusal = %#v", err)
	}
	// no readable version: the plain note
	d = newTestDeps(t, depsOpts{contexts: []string{"prod"}, cluster: newTestCluster(t, clusterOpts{crds: []string{"crews.kubemoot.ai"}})})
	_, _, err = d.Preflight(ctx, "prod", nil)
	if got := contextNote(err); got != "already has Kubemoot" {
		t.Errorf("plain note = %q", got)
	}
}

func TestPreflightReadsOnlyWhenReadingTheVersion(t *testing.T) {
	cluster := newTestCluster(t, clusterOpts{crds: []string{"crews.kubemoot.ai"}})
	d := newTestDeps(t, depsOpts{contexts: []string{"prod"}, cluster: cluster, helmInstalled: true, chartVersion: "0.97.0"})
	_, _, _ = d.Preflight(context.Background(), "prod", nil)
	for _, line := range d.runner.ran() {
		for _, verb := range []string{"install", "upgrade", "uninstall", "delete", "apply", "patch", "create"} {
			if strings.Contains(line, " "+verb+" ") {
				t.Errorf("Preflight ran a changing command: %s", line)
			}
		}
	}
}

func TestUnreachableHints(t *testing.T) {
	for name, want := range map[string]string{
		"docker-desktop":    "Start Docker Desktop and turn on its Kubernetes (Settings, Kubernetes).",
		"kind-kubemoot":     "Start Docker (Docker Desktop, or the Docker engine in WSL).",
		"kind-":             "Start Docker (Docker Desktop, or the Docker engine in WSL).",
		"prod":              "Check it with: kubectl --context prod version",
		"my-docker-desktop": "Check it with: kubectl --context my-docker-desktop version",
		"":                  "Check it with: kubectl --context  version",
	} {
		if got := unreachableHint(name); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
	d := newTestDeps(t, depsOpts{contexts: []string{"docker-desktop"}})
	_, _, err := d.Preflight(context.Background(), "docker-desktop", nil)
	if ce, ok := clierr.As(err); !ok || !strings.Contains(ce.Hint, "turn on its Kubernetes") {
		t.Errorf("err = %#v", err)
	}
}

func TestNewKindRefusesWhenDockerIsNotRunning(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{dockerDown: true})
	err := rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true})
	ce, ok := clierr.As(err)
	if !ok || !strings.Contains(ce.Message, "needs Docker") || !strings.Contains(ce.Message, "Nothing was changed") ||
		!strings.Contains(ce.Hint, "Docker engine in WSL") {
		t.Fatalf("err = %#v", err)
	}
	expect(t, !rig.runner.has("kind", "create"), "kind create ran: %v", rig.runner.ran())
	// an existing context does not need Docker
	rig = newRig(t, "ollama-local", depsOpts{dockerDown: true, contexts: []string{"prod"}})
	rig.kube.clusters = map[string]Cluster{"prod": newTestCluster(t, clusterOpts{})}
	_ = rig.install("", Options{Context: "prod", ModelServer: "cpu", DryRun: true})
	expect(t, !rig.runner.has("docker", "info", "ServerVersion"), "an existing context asked Docker: %v", rig.runner.ran())
}

func TestMenuWording(t *testing.T) {
	opts := targetOptions("kubemoot", []string{"prod", "staging"}, "prod", map[string]string{"staging": "not reachable"})
	var labels []string
	for _, o := range opts {
		labels = append(labels, o.Key)
	}
	want := []string{
		"A new kind cluster named kubemoot (the default)",
		"Install into the existing context prod (your current kubectl context)",
		"Install into the existing context staging - not reachable",
	}
	if strings.Join(labels, "|") != strings.Join(want, "|") {
		t.Errorf("labels = %q", labels)
	}
	for _, label := range labels {
		if strings.Contains(label, "deleted again") || strings.Contains(label, "(current)") {
			t.Errorf("old wording in %q", label)
		}
	}
	note := targetNote("")
	expectContains(t, note, "Your current kubectl context: (none)", "kmctl uninstall --context NAME", "deletes the cluster")
}

func TestModelServerLabels(t *testing.T) {
	found := []HostServer{
		{Engine: EngineOllama, Label: "Ollama", URL: "http://localhost:11434", Models: []string{"a", "b"}},
		{Engine: EngineOpenAI, Label: "vLLM", URL: "http://localhost:8000", Models: []string{"m"}},
		{Engine: EngineOpenAI, Label: "an OpenAI-compatible server", URL: "http://localhost:1234"},
	}
	var labels []string
	for _, o := range modelOptions(found, true) {
		labels = append(labels, o.Key)
	}
	want := []string{
		"Ollama on this machine (http://localhost:11434)",
		"vLLM on this machine (http://localhost:8000)",
		"An OpenAI-compatible server on this machine (http://localhost:1234)",
		"A small model on the CPU in the cluster (answers will be slow)",
	}
	if strings.Join(labels, "|") != strings.Join(want, "|") {
		t.Errorf("labels = %q", labels)
	}
	for _, l := range labels {
		if strings.Contains(l, "model(s)") {
			t.Errorf("model count in %q", l)
		}
	}
	if got := len(modelOptions(found[:1], false)); got != 1 {
		t.Errorf("without room for the CPU model: %d options", got)
	}
	if upperFirst("") != "" || upperFirst("a b") != "A b" || upperFirst("vLLM x") != "vLLM x" {
		t.Error("upperFirst")
	}
	expect(t, serverLine(ModelChoice{Host: &found[0]}) == "Ollama on this machine (http://localhost:11434)", "decision line")
	expect(t, serverLine(ModelChoice{}) == "a small model on the CPU in the cluster (answers will be slow)", "cpu decision line")
	expect(t, modelServerNote == "Next you choose the model it runs.", "note")
}

func TestPlainPromptsPrintTheirNotesAndModelFileNote(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	_ = rig.install("1\ny\n", Options{ModelServer: "cpu"})
	expectContains(t, rig.out.String(), "Your current kubectl context:", "Every install can be removed with kmctl uninstall --context NAME",
		"More model servers can be added there, and Kubemoot picks one per call.", "Change the model, or add more model servers (Kubemoot picks one per call)")
	if strings.Contains(flatten(rig.out.String()), "deleted again by kmctl uninstall") {
		t.Error("old kind wording")
	}
}
