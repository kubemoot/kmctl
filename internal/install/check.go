package install

import (
	"context"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var gvrAgent = schema.GroupVersionResource{Group: crdGroup, Version: crdVersion, Resource: "agents"}

// checkLabel is the words of the readiness check, the last step unless --ask puts a question after it.
func (r *run) checkLabel() string { return "Checking that the crew is ready" }

// check is the install's last step: it ends on state alone. The crew reports Ready, every one of its agents
// is up and counted, and the model server answers and lists the models the crew uses. It sends the model no
// call: a model is never warmed. It is bounded by --readiness-timeout.
func (r *run) check(ctx context.Context) error {
	return r.waitFor(ctx, wait{what: "The crew", look: "kubectl describe crew " + crewName + " -n " + crewNamespace,
		pods: []string{crewNamespace},
		ready: func(ctx context.Context) (bool, error) {
			if ok, err := r.crewAgentsReady(ctx); !ok || err != nil {
				return false, err
			}
			return r.modelsServed(ctx)
		}})
}

// crewAgentsReady is true when the crew's status is Ready and every Agent of it is ready, as many as the crew
// counts (the operator states an agent ready when its pod runs and it has joined the bus).
func (r *run) crewAgentsReady(ctx context.Context) (bool, error) {
	crew, err := r.cluster.Get(ctx, gvrCrew, crewNamespace, crewName)
	if err != nil {
		return false, err
	}
	if ready, _, _ := unstructured.NestedBool(crew.Object, "status", "ready"); !ready {
		return false, nil
	}
	agents, err := r.cluster.List(ctx, gvrAgent, crewNamespace)
	if err != nil {
		return false, err
	}
	want, _, _ := unstructured.NestedInt64(crew.Object, "status", "agentCount")
	if len(agents) == 0 || int64(len(agents)) < want {
		return false, nil
	}
	for i := range agents {
		if ready, _, _ := unstructured.NestedBool(agents[i].Object, "status", "ready"); !ready {
			return false, nil
		}
	}
	return true, nil
}

// modelsServed is true when the model server answers and has the chat model and the embedding model. A model
// server on this machine is asked for its list; the one in the cluster is read from the Model and
// EmbeddingModel objects the operator keeps.
func (r *run) modelsServed(ctx context.Context) (bool, error) {
	if h := r.model.Host; h != nil {
		srv, ok := r.in.D.probe(ctx, h.URL)
		if !ok {
			return false, fmt.Errorf("the model server at %s does not answer", h.URL)
		}
		return hasModel(srv.Models, r.model.Pick.Primary()) && (r.in.embed == "" || hasModel(srv.Models, r.in.embed)), nil
	}
	if ok, err := r.anyModelReady(ctx); !ok || err != nil {
		return false, err
	}
	return r.embeddingsReady(ctx)
}

// hasModel is true when the server lists the model: Ollama lists a name without a tag as name:latest.
func hasModel(models []string, name string) bool {
	for _, m := range models {
		if m == name || m == name+":latest" || strings.TrimSuffix(m, ":latest") == name {
			return true
		}
	}
	return false
}

// modelsText is the models the crew uses, for the summary: "chat qwen3:8b-kubemoot, embeddings nomic-embed-text".
func (r *run) modelsText() string {
	text := "chat " + r.model.Pick.Primary()
	if r.in.embed != "" {
		text += ", embeddings " + r.in.embed
	}
	return text
}

// modelCount says a count of models in the right number: "1 model", "3 models".
func modelCount(n int) string {
	if n == 1 {
		return "1 model"
	}
	return fmt.Sprintf("%d models", n)
}
