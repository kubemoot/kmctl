package install

import (
	"slices"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
)

const testEmbed = "other-embed-text" // not the chart's default: the name is read from the chart, never written twice

func embedRig(t *testing.T, o *ollamaFake) *installRig {
	t.Helper()
	return newRig(t, "ollama-host", depsOpts{http: o, embedModel: testEmbed, accel: map[string]string{"nvidia-smi": smi5070}})
}

func embeddingModelObject(ready, reason string) runtime.Object {
	return &unstructuredPod{Object: map[string]any{
		"apiVersion": "kubemoot.ai/v1alpha1", "kind": "EmbeddingModel",
		"metadata": map[string]any{"name": "nomic-embed", "namespace": operatorNS},
		"status":   map[string]any{"conditions": []any{map[string]any{"type": "Ready", "status": ready, "reason": reason}}},
	}}
}

func TestOperatorChartIsInstalledWithoutHelmWaitAndRolledOutByState(t *testing.T) {
	rig, err := installWith(t, nil, nil, Options{})
	expect(t, err == nil, "install: %v", err)
	var upgrade string
	for _, l := range rig.runner.ran() {
		if strings.Contains(l, "upgrade --install kubemoot-operator") {
			upgrade = l
		}
	}
	expect(t, upgrade != "" && !strings.Contains(upgrade, "--wait") && strings.Contains(upgrade, "--timeout 300s"), "operator install: %s", upgrade)
	i := rig.runner.firstIndex("upgrade --install kubemoot-operator")
	j := rig.runner.firstIndex("rollout status deployment.apps/kubemoot-operator", "--timeout=300s")
	k := rig.runner.firstIndex("apply -f", "model.yaml")
	expect(t, i >= 0 && j > i && k > j, "order: install %d, rollout %d, model file %d: %v", i, j, k, rig.runner.ran())
	for _, l := range rig.runner.ran() {
		if strings.Contains(l, "upgrade --install nats") || strings.Contains(l, "upgrade --install cnpg") {
			expectContains(t, l, "--wait")
		}
	}
}

func TestCustomResourceDetailNamesWhatIsStillNotReady(t *testing.T) {
	r := podRun(t, readyPod("a"), embeddingModelObject("False", "NoServer"))
	expect(t, r.podDetail(t.Context(), operatorNS) == "waiting on EmbeddingModel nomic-embed: NoServer", "got %q", r.podDetail(t.Context(), operatorNS))
	ready := podRun(t, readyPod("a"), embeddingModelObject("True", ""))
	expect(t, ready.podDetail(t.Context(), operatorNS) == "", "everything ready, nothing to say")
	bare := podRun(t, readyPod("a"), embeddingModelObject("False", ""))
	expectContains(t, bare.podDetail(t.Context(), operatorNS), "not ready")
	ok, err := r.embeddingsReady(t.Context())
	expect(t, err == nil && !ok, "an EmbeddingModel that is not Ready is not ready")
	ok, _ = ready.embeddingsReady(t.Context())
	expect(t, ok, "Ready")
	none, _ := podRun(t).embeddingsReady(t.Context())
	expect(t, none, "none to wait for")
}

func TestEmbeddingModelIsPulledToTheHostOllamaWhenMissing(t *testing.T) {
	o := &ollamaFake{tags: []string{"qwen3:8b"}}
	rig := embedRig(t, o)
	err := rig.install("", hostYes)
	expect(t, err == nil, "install: %v\n%s", err, rig.out)
	expect(t, slices.ContainsFunc(o.pulls, func(p string) bool { return strings.Contains(p, `"`+testEmbed+`"`) }), "pulls: %v", o.pulls)
	expectContains(t, rig.out.String(), "embedding model "+testEmbed+" (download about 274 MB)", "Downloading the embedding model "+testEmbed)
	expectAbsent(t, rig.out.String(), "nomic")
	// the chat model is pulled first, the embedding model before the cluster changes
	expect(t, strings.Index(rig.out.String(), "Downloading the model") < strings.Index(rig.out.String(), "Downloading the embedding model"), "order")
	expect(t, rig.runner.firstIndex("kind create") > -1, "kind was made")
}

func TestEmbeddingModelAlreadyInOllamaIsNotPulled(t *testing.T) {
	o := &ollamaFake{tags: []string{"qwen3:8b", testEmbed + ":latest"}}
	rig := embedRig(t, o)
	err := rig.install("", hostYes)
	expect(t, err == nil, "install: %v", err)
	expect(t, !slices.ContainsFunc(o.pulls, func(p string) bool { return strings.Contains(p, testEmbed) }), "pulled again: %v", o.pulls)
	expectContains(t, rig.out.String(), "embedding model "+testEmbed+" (already in Ollama)")
	expectAbsent(t, rig.out.String(), "Downloading the embedding model")
}

func TestEmbeddingModelNameFollowsSetAndIsPulledInTheClusterForCPU(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{embedModel: testEmbed})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, NoAsk: true, Sets: []string{embeddingSetKey + "set-embed"}})
	expect(t, err == nil, "install: %v", err)
	expect(t, rig.runner.has("kubectl exec -n ollama deployment/ollama -- ollama pull set-embed"), "ran %v", rig.runner.ran())
	expectContains(t, rig.out.String(), "embedding model set-embed (downloaded by the model server in the cluster")
	plain := newRig(t, "ollama-local", depsOpts{embedModel: testEmbed})
	expect(t, plain.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, NoAsk: true}) == nil, "install")
	expect(t, plain.runner.has("ollama pull "+testEmbed), "the name comes from the chart: %v", plain.runner.ran())
}

func TestNoEmbeddingModelInTheChartMeansNoStep(t *testing.T) {
	o := &ollamaFake{tags: []string{"qwen3:8b"}}
	rig := newRig(t, "ollama-host", depsOpts{http: o, accel: map[string]string{"nvidia-smi": smi5070}})
	expect(t, rig.install("", hostYes) == nil, "install")
	expectAbsent(t, rig.out.String(), "embedding model")
	expect(t, embeddingMissing(ModelChoice{}, "x") == false && embeddingMissing(ModelChoice{Host: &HostServer{Engine: EngineOpenAI}}, "x") == false, "only an Ollama is asked")
}

func TestTheEmbeddingWaitComesAfterTheModelServerAndTimesOutWithItsReason(t *testing.T) {
	objs := append(readyObjects("ollama-local"), embeddingModelObject("False", "NoServer"))
	cluster := newTestCluster(t, clusterOpts{objects: objs})
	rig := newRig(t, "ollama-local", depsOpts{cluster: cluster})
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	rig.Now = func() time.Time { return now }
	rig.Sleep = func(time.Duration) { now = now.Add(time.Minute) }
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, NoAsk: true})
	expectContains(t, err.Error(), "The embedding model did not become ready", "--readiness-timeout")
	expect(t, rig.runner.firstIndex("apply -f", "model.yaml") > -1, "the model server was added first")
}

func TestSummaryNamesKmctlAndKubernetes(t *testing.T) {
	rig, err := installWith(t, nil, nil, Options{DryRun: true})
	expect(t, err == nil, "dry run: %v", err)
	expectContains(t, flatten(rig.out.String()), "kmctl: dev", "Kubernetes: v1.35 (the cluster's server)")
	kind := newRig(t, "ollama-local", depsOpts{})
	expect(t, kind.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true, DryRun: true}) == nil, "kind dry run")
	expectContains(t, flatten(kind.out.String()), "Kind node:", "Kubernetes:")
	expect(t, kubernetesOfImage("kindest/node:v1.35.0") == "v1.35.0 (the kind node image)", "image version")
	expectContains(t, kubernetesOfImage("kind's default node image (kindest/node)"), "default")
	expect(t, kubernetesOfCluster(t.Context(), nil) == "", "no cluster")
}
