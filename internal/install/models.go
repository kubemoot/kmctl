package install

import (
	"fmt"
	"slices"
	"strings"

	"sigs.k8s.io/yaml"
)

// KnownModel is one entry of the list of models known to fit an accelerator size. The list is a
// suggestion, never a limit.
type KnownModel struct {
	MinGiB        int     `json:"minGiB"`
	Ollama        string  `json:"ollama"`
	HuggingFace   string  `json:"huggingFace,omitempty"`
	ContextLength int     `json:"contextLength"`
	SizeGB        float64 `json:"sizeGB"`
	// Tested is true once a Kubemoot crew has been tested on the model.
	Tested bool `json:"tested"`
}

// CPUOnly is true for the entry that needs no accelerator.
func (m KnownModel) CPUOnly() bool { return m.MinGiB == 0 }

// Fits says whether an accelerator of fitGiB runs the model.
func (m KnownModel) Fits(fitGiB int) bool { return fitGiB >= m.MinGiB }

// FitNote says why the model does not fit an accelerator of fitGiB, in the words the menu and the question
// after the pick share: "needs 24 GB, your accelerator has 8 GB".
func (m KnownModel) FitNote(fitGiB int) string {
	if fitGiB <= 0 {
		return fmt.Sprintf("needs %d GB, you have no accelerator", m.MinGiB)
	}
	return fmt.Sprintf("needs %d GB, your accelerator has %d GB", m.MinGiB, fitGiB)
}

// modelsFile is the list of suggested models in the manifests directory: it comes with the Kubemoot release.
const modelsFile = "models.yaml"

// parseKnownModels reads the list strictly: an unknown key, a wrong type or an incomplete entry is an error
// that names the file.
func parseKnownModels(data []byte) ([]KnownModel, error) {
	var doc struct {
		Models []KnownModel `json:"models"`
	}
	if err := yaml.UnmarshalStrict(data, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", modelsFile, err)
	}
	if len(doc.Models) == 0 {
		return nil, fmt.Errorf("%s: the list holds no models", modelsFile)
	}
	for _, m := range doc.Models {
		if m.Ollama == "" || m.MinGiB < 0 || m.ContextLength <= 0 || m.SizeGB <= 0 {
			return nil, fmt.Errorf("%s: entry %+v is incomplete", modelsFile, m)
		}
	}
	slices.SortStableFunc(doc.Models, func(a, b KnownModel) int { return b.MinGiB - a.MinGiB })
	return doc.Models, nil
}

// loadKnownModels reads the list from the verified manifests, or refuses naming the file.
func loadKnownModels(files map[string]string) ([]KnownModel, error) {
	models, err := parseKnownModels([]byte(files[modelsFile]))
	if err != nil {
		return nil, stop("The model list in the Kubemoot manifests is not valid ("+err.Error()+"). Nothing was changed.",
			"Use another --version, or fix the --manifests directory.")
	}
	return models, nil
}

// findKnown is the entry for an Ollama tag or a Hugging Face repository.
func findKnown(models []KnownModel, name string) (KnownModel, bool) {
	for _, m := range models {
		if m.Ollama == name || (m.HuggingFace != "" && m.HuggingFace == name) {
			return m, true
		}
	}
	return KnownModel{}, false
}

// MenuEntry is one line of the model question.
type MenuEntry struct {
	Model       KnownModel
	Fits        bool
	FitGiB      int // the accelerator memory the entry was matched to
	Recommended bool
	OnServer    bool // the host server already has it: no download
}

// Label is what the person reads for the entry: the tag, then what to know about it, comma separated.
func (e MenuEntry) Label(recommended bool) string {
	if !e.Fits {
		return e.Model.Ollama + "  " + e.Model.FitNote(e.FitGiB)
	}
	var notes []string
	if recommended {
		notes = append(notes, "recommended")
	}
	if e.Model.CPUOnly() {
		notes = append(notes, "small")
	}
	notes = append(notes, e.download())
	if e.Model.Tested {
		notes = append(notes, "tested with Kubemoot")
	} else {
		notes = append(notes, "not yet tested with Kubemoot")
	}
	return e.Model.Ollama + "  " + strings.Join(notes, ", ")
}

func (e MenuEntry) download() string {
	if e.OnServer {
		return "already on your server"
	}
	return fmt.Sprintf("about %s GB download", trimFloat(e.Model.SizeGB))
}

func trimFloat(f float64) string {
	return strings.TrimSuffix(fmt.Sprintf("%.1f", f), ".0")
}

// Menu orders the known models for an accelerator of fitGiB: the largest that fits first and marked
// recommended, then the others that fit, then the ones too large, the smallest of those first. onServer holds the tags the host server
// already has.
func Menu(models []KnownModel, fitGiB int, onServer []string) []MenuEntry {
	var fit, tooBig []MenuEntry
	for _, m := range models {
		e := MenuEntry{Model: m, Fits: m.Fits(fitGiB), FitGiB: fitGiB, OnServer: hasTag(onServer, m.Ollama)}
		if e.Fits {
			fit = append(fit, e)
		} else {
			tooBig = append(tooBig, e)
		}
	}
	if len(fit) > 0 {
		fit[0].Recommended = true
	}
	// the ones that will not fit come last, the smallest first: the nearest to fitting leads
	slices.SortStableFunc(tooBig, func(a, b MenuEntry) int { return a.Model.MinGiB - b.Model.MinGiB })
	return append(fit, tooBig...)
}

// hasTag compares Ollama tags the way Ollama does: a name with no tag is :latest.
func hasTag(tags []string, want string) bool {
	return slices.ContainsFunc(tags, func(t string) bool { return withTag(t) == withTag(want) })
}

func withTag(name string) string {
	if strings.Contains(name, ":") {
		return name
	}
	return name + ":latest"
}
