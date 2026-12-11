package install

import (
	"context"
	"fmt"
	"strings"

	"github.com/kubemoot/kmctl/internal/clierr"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

// embeddingSizeNote is the size said for the embedding model's download, which the plan and the step both show.
const embeddingSizeNote = "about 274 MB"

// embeddingSetKey is the chart value that names the embedding model; --set can change it.
const embeddingSetKey = "kubemootConfig.defaultEmbeddingModel.model="

// embeddingModel is the Ollama model the chart's default EmbeddingModel names, read from the chart's values
// (and --set) and never written down here. It is "" when the chart cannot be read. The answer is kept.
func (in *Installer) embeddingModel(ctx context.Context, res Resolved) string {
	if in.embedRead {
		return in.embed
	}
	in.embedRead = true
	for _, kv := range in.O.Sets {
		if v, ok := strings.CutPrefix(kv, embeddingSetKey); ok {
			in.embed = v
		}
	}
	if in.embed != "" {
		return in.embed
	}
	args := append([]string{verbHelmShow, "values", res.Chart}, in.O.chartArgsFor(res.Version)...)
	out, err := in.D.Run.Run(ctx, "", toolHelm, args...)
	if err != nil {
		return ""
	}
	var values struct {
		KubemootConfig struct {
			DefaultEmbeddingModel struct {
				Model string `json:"model"`
			} `json:"defaultEmbeddingModel"`
		} `json:"kubemootConfig"`
	}
	if yaml.Unmarshal([]byte(out), &values) == nil {
		in.embed = values.KubemootConfig.DefaultEmbeddingModel.Model
	}
	return in.embed
}

// embeddingMissing is true when the host Ollama must download the embedding model: it is an Ollama, and it
// does not have the model. Another host server, and the CPU server in the cluster, are not asked.
func embeddingMissing(m ModelChoice, name string) bool {
	return name != "" && m.Host != nil && m.Host.Engine == EngineOllama && !hasTag(m.Host.Models, name)
}

// embeddingRow is the words of the summary's Model row for the embedding model, or "" when there is none.
func (in *Installer) embeddingRow(m ModelChoice) string {
	name := in.embed
	switch {
	case name == "":
		return ""
	case m.Host == nil:
		return "embedding model " + name + " (downloaded by the model server in the cluster, " + embeddingSizeNote + ")"
	case embeddingMissing(m, name):
		return "embedding model " + name + " (download " + embeddingSizeNote + ")"
	case m.Host.Engine == EngineOllama:
		return "embedding model " + name + " (already in Ollama)"
	}
	return ""
}

// embeddingLabel is the words of the step that downloads the embedding model.
func (r *run) embeddingLabel() string {
	return fmt.Sprintf("Downloading the embedding model %s to Ollama on this machine (%s)", r.in.embed, embeddingSizeNote)
}

// pullEmbedding downloads the embedding model to the host Ollama, as the chat model is, before the cluster changes.
func (r *run) pullEmbedding(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, r.in.O.download())
	defer cancel()
	name := r.in.embed
	if err := r.in.D.PullModel(ctx, r.model.Host.URL, name, r.in.UI.Report); err != nil {
		return clierr.New(fmt.Sprintf("Ollama could not download the embedding model %s: %v. Nothing was changed in the cluster.", name, err),
			fmt.Sprintf("Check that Ollama is running, or download it yourself (ollama pull %s), then run kmctl install again.", name), err)
	}
	return nil
}

// pullEmbeddingInCluster downloads the embedding model into the CPU Ollama the install runs in the cluster.
func (r *run) pullEmbeddingInCluster(ctx context.Context) error {
	if r.in.embed == "" {
		return nil
	}
	_, err := r.kubectl.Run(ctx, "", toolKubectl, "exec", "-n", ollamaNS, "deployment/ollama", "--", "ollama", "pull", r.in.embed)
	return err
}

// embeddingsReady is true when every EmbeddingModel of the release has its Ready condition True (none is also
// ready: a chart that makes no default one has nothing to wait for).
func (r *run) embeddingsReady(ctx context.Context) (bool, error) {
	objs, err := r.cluster.List(ctx, gvrEmbeddingModel, operatorNS)
	if err != nil {
		return false, err
	}
	for i := range objs {
		if !conditionIsTrue(&objs[i]) {
			return false, nil
		}
	}
	return true, nil
}

// conditionIsTrue reads the Ready condition of an object.
func conditionIsTrue(obj *unstructured.Unstructured) bool {
	conds, _, _ := unstructured.NestedSlice(obj.Object, "status", "conditions")
	for _, c := range conds {
		if m, ok := c.(map[string]any); ok && m["type"] == condReady {
			return m["status"] == condTrue
		}
	}
	return false
}
