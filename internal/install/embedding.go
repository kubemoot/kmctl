package install

import (
	"context"
	"fmt"
	"strings"

	"github.com/kubemoot/kmctl/internal/clierr"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

// embeddingSizeNote is the size said for the embedding model's download, which the plan and the step both show:
// "about 274 MB" when the installer files give it, else "size not known".
func (in *Installer) embeddingSizeNote() string {
	if gb := in.cpu.modelGB(in.embed); gb > 0 {
		return "about " + sizeWords(gb)
	}
	return "size not known"
}

// embeddingSetKey is the chart value that names the embedding model; --set can change it.
const embeddingSetKey = "kubemootConfig.defaultEmbeddingModel.model="

// embeddingModel is the Ollama model the chart's default EmbeddingModel names, read from the chart's values
// (and --set) and never written down here. When the chart cannot be read, a dry run names a best guess from the
// installer files and a real install stops with the failure. The answer is kept.
func (in *Installer) embeddingModel(ctx context.Context, res Resolved) (string, error) {
	if in.embedRead {
		return in.embed, in.embedErr
	}
	in.embedRead = true
	for _, kv := range in.O.Sets {
		if v, ok := strings.CutPrefix(kv, embeddingSetKey); ok {
			in.embed = v
		}
	}
	if in.embed != "" {
		return in.embed, nil
	}
	args := append([]string{verbHelmShow, "values", res.Chart}, in.O.chartArgsFor(res.Version)...)
	out, err := in.D.Run.Run(ctx, "", toolHelm, args...)
	if err != nil {
		if !in.O.DryRun {
			in.embedErr = clierr.New(fmt.Sprintf("Kubemoot could not read the chart's values to find the embedding model: %v. Nothing was changed.", err),
				"Check the chart source and your network, then run kubectl kmoot install again.", err)
			return "", in.embedErr
		}
		// A dry run runs no pinned helm: the installer files name what a CPU install downloads besides the chat model.
		in.embed = in.cpu.embeddingModel()
		in.embedGuess = in.embed != ""
		return in.embed, nil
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
	return in.embed, nil
}

// embeddingModel is the first model the installer files list as a download besides the CPU server's chat model: the
// embedding model the quickstart's Ollama pulls. "" when the files list none.
func (f CPUFacts) embeddingModel() string {
	for _, d := range f.Downloads {
		if d.Model != "" && d.Model != f.Model {
			return d.Model
		}
	}
	return ""
}

// embeddingMissing is true when the host Ollama must download the embedding model: it is an Ollama, and it
// does not have the model. Another host server, and the CPU server in the cluster, are not asked.
func embeddingMissing(m ModelChoice, name string) bool {
	return name != "" && m.Host != nil && m.Host.Engine == EngineOllama && !hasTag(m.Host.Models, name)
}

// embeddingRow is the words of the summary's Embeddings row, or "" when there is none.
func (in *Installer) embeddingRow(m ModelChoice) string {
	row := in.embeddingDetail(m)
	if row != "" && in.embedGuess {
		// The name is a best guess from the installer files; a real run reads the chart with helm.
		return strings.Replace(row, in.embed+" (", in.embed+" ("+embeddingExpected+"; ", 1)
	}
	return row
}

// embeddingExpected labels an embedding model named from the installer files, before the chart is read.
const embeddingExpected = "expected; confirmed at install"

// embeddingDetail is the row's words without the label of a guess.
func (in *Installer) embeddingDetail(m ModelChoice) string {
	name := in.embed
	switch {
	case name == "":
		return ""
	case m.Host == nil:
		return name + " (downloaded by the model server in the cluster, " + in.embeddingSizeNote() + ")"
	case embeddingMissing(m, name):
		return name + " (download " + in.embeddingSizeNote() + ")"
	case m.Host.Engine == EngineOllama:
		return name + " (already in Ollama)"
	}
	return ""
}

// embeddingLabel is the words of the step that downloads the embedding model.
func (r *run) embeddingLabel() string {
	return fmt.Sprintf("Downloading the embedding model %s (%s)", r.in.embed, r.in.embeddingSizeNote())
}

// pullEmbedding downloads the embedding model to the host Ollama, as the chat model is, before the cluster changes.
func (r *run) pullEmbedding(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, r.in.O.download())
	defer cancel()
	name := r.in.embed
	if err := r.in.D.PullModel(ctx, r.model.Host.URL, name, r.in.UI.Report); err != nil {
		return clierr.New(fmt.Sprintf("Ollama could not download the embedding model %s: %v. Nothing was changed in the cluster.", name, err),
			fmt.Sprintf("Check that Ollama is running, or download it yourself (ollama pull %s), then run kubectl kmoot install again.", name), err)
	}
	return nil
}

// pullInCluster downloads a model into the CPU Ollama the install runs in the cluster.
// A stalled pull ends at the download timeout, as the host paths do.
func (r *run) pullInCluster(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(ctx, r.in.O.download())
	defer cancel()
	_, err := r.kubectl.Run(ctx, "", toolKubectl, "exec", "-n", ollamaNS, "deployment/ollama", "--", "ollama", "pull", name)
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
func conditionIsTrue(obj *unstructured.Unstructured) bool { return conditionHolds(obj, condReady) }

// crdEstablished reads the Established condition of a CustomResourceDefinition: the API server serves its kind.
func crdEstablished(obj *unstructured.Unstructured) bool { return conditionHolds(obj, "Established") }

// conditionHolds is true when the object's status has a condition of the type whose status is True. A missing status,
// a missing condition and a condition that is not a map all read as false.
func conditionHolds(obj *unstructured.Unstructured, condType string) bool {
	conds, _, _ := unstructured.NestedSlice(obj.Object, "status", "conditions")
	for _, c := range conds {
		if m, ok := c.(map[string]any); ok && m["type"] == condType {
			return m["status"] == condTrue
		}
	}
	return false
}
