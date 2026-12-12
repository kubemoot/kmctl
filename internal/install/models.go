package install

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"sigs.k8s.io/yaml"
)

// KnownModel is one entry of the list of models known to fit an accelerator size. The list is a
// suggestion, never a limit.
type KnownModel struct {
	Ollama        string  `json:"ollama"`
	HuggingFace   string  `json:"huggingFace,omitempty"`
	ContextLength int     `json:"contextLength"`
	SizeGB        float64 `json:"sizeGB"`
	// ContextGBPer16k is the KV cache of 16384 tokens at f16, in GB: it scales with the context window.
	ContextGBPer16k float64 `json:"contextGBPer16k"`
	// OverheadGB is the runtime's own memory, from the top of the list; it is the same for every model.
	OverheadGB float64 `json:"-"`
	// Tested is true once a Kubemoot crew has been tested on the model.
	Tested bool `json:"tested"`
	// CPU is true for the entry of the CPU server's chat model (set from operator-values.yaml, not read from the list).
	CPU bool `json:"-"`
}

// CPUOnly is true for the small model the CPU server in the cluster runs: it needs no accelerator.
func (m KnownModel) CPUOnly() bool { return m.CPU }

// Estimate is the memory the model uses at a context window of numCtx tokens, in GB: the weights, the
// KV cache scaled from its size at 16k, and the runtime's overhead.
func (m KnownModel) Estimate(numCtx int) float64 {
	return m.SizeGB + m.ContextGBPer16k*float64(numCtx)/16384 + m.OverheadGB
}

// gbPerGiB converts the accelerator's binary memory to the decimal GB the model sizes and estimates use.
const gbPerGiB = 1.073741824

// capWindow is a window held to the model's own context length.
func (m KnownModel) capWindow(window int) int {
	if m.ContextLength > 0 && window > m.ContextLength {
		return m.ContextLength
	}
	return window
}

// ContextFor is the context window the install gives the model on an accelerator of fitGiB: 32768 when its
// estimate there fits the accelerator, else 16384 when that fits, else 0 (it does not fit), never above the
// model's contextLength. With no accelerator it is 8192 for the CPU model and 0 for any other. The CPU model
// fits any machine, at 8192 when no larger window fits.
func (m KnownModel) ContextFor(fitGiB int) int {
	w := contextWindow(fitGiB, func(window int) bool { return m.Estimate(window) <= float64(fitGiB)*gbPerGiB })
	if m.CPUOnly() && w == 0 {
		w = contextNoAccelerator
	}
	if fitGiB <= 0 && !m.CPUOnly() {
		return 0
	}
	return m.capWindow(w)
}

// Fits says whether an accelerator of fitGiB runs the model at a 16k context or more.
func (m KnownModel) Fits(fitGiB int) bool { return m.ContextFor(fitGiB) > 0 }

// NeedNote is what the menu says of a model that does not fit: the accelerator is named once above the menu.
func (m KnownModel) NeedNote() string {
	return fmt.Sprintf("needs about %s GB at a 16k context", trimFloat(m.Estimate(contextHalf)))
}

// FitNote says why the model does not fit an accelerator of fitGiB, in the words the menu and the question
// after the pick share: "needs about 12.5 GB at a 16k context, your accelerator has 8 GB".
func (m KnownModel) FitNote(fitGiB int) string {
	need := trimFloat(m.Estimate(contextHalf))
	if fitGiB <= 0 {
		return fmt.Sprintf("needs about %s GB at a 16k context, you have no accelerator", need)
	}
	return fmt.Sprintf("needs about %s GB at a 16k context, your accelerator has %d GB", need, fitGiB)
}

// modelsFile is the list of suggested models in the manifests directory: it comes with the Kubemoot release.
const modelsFile = "models.yaml"

// parseKnownModels reads the list strictly: an unknown key, a wrong type or an incomplete entry is an error
// that names the file.
func parseKnownModels(data []byte) ([]KnownModel, error) {
	models, _, _, err := parseKnownList(data)
	return models, err
}

// parseKnownList is the one read of models.yaml: the models, and the optional downloads list. The fields it knows
// are validated entry by entry; a field it does not know is ignored, so a release that adds one never breaks this
// kmctl, and is named in ignored for a debug line.
func parseKnownList(data []byte) (models []KnownModel, downloads []downloadSize, ignored string, err error) {
	var doc struct {
		OverheadGB *float64       `json:"overheadGB"`
		Models     []KnownModel   `json:"models"`
		Downloads  []downloadSize `json:"downloads"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, nil, "", fmt.Errorf("%s: %w", modelsFile, err)
	}
	if strict := yaml.UnmarshalStrict(data, &doc); strict != nil {
		ignored = strict.Error()
	}
	if len(doc.Models) == 0 {
		return nil, nil, "", fmt.Errorf("%s: the list holds no models", modelsFile)
	}
	if doc.OverheadGB == nil || *doc.OverheadGB < 0 {
		return nil, nil, "", fmt.Errorf("%s: overheadGB is missing or negative", modelsFile)
	}
	if err := checkEntries(doc.Models, *doc.OverheadGB, doc.Downloads); err != nil {
		return nil, nil, "", err
	}
	// the largest download first, so the largest model that fits is the first that fits
	slices.SortStableFunc(doc.Models, func(a, b KnownModel) int { return int(math.Round((b.SizeGB - a.SizeGB) * 100)) })
	return doc.Models, doc.Downloads, ignored, nil
}

// checkEntries refuses an incomplete model or downloads entry, and gives each model the list's overhead.
func checkEntries(models []KnownModel, overhead float64, downloads []downloadSize) error {
	for i, m := range models {
		if m.Ollama == "" || m.ContextLength <= 0 || m.SizeGB <= 0 || m.ContextGBPer16k <= 0 {
			return fmt.Errorf("%s: entry %+v is incomplete", modelsFile, m)
		}
		models[i].OverheadGB = overhead
	}
	for _, d := range downloads {
		if (d.Image == "") == (d.Model == "") || d.SizeGB <= 0 {
			return fmt.Errorf("%s: downloads entry %+v needs an image or a model, and a size", modelsFile, d)
		}
	}
	return nil
}

// loadKnownList reads the list from the verified manifests, or refuses naming the file.
func loadKnownList(files map[string]string, debugf func(string, ...any)) ([]KnownModel, []downloadSize, error) {
	models, downloads, ignored, err := parseKnownList([]byte(files[modelsFile]))
	if ignored != "" && debugf != nil {
		debugf("ignoring what this kmctl does not know in %s: %s", modelsFile, ignored)
	}
	if err != nil {
		return nil, nil, stop("The model list in the Kubemoot manifests is not valid ("+err.Error()+"). Nothing was changed.",
			"Use another --version, or fix the --manifests directory.")
	}
	return models, downloads, nil
}

// loadKnownModels is loadKnownList without the downloads.
func loadKnownModels(files map[string]string) ([]KnownModel, error) {
	models, _, err := loadKnownList(files, nil)
	return models, err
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
	FitGiB      int     // the accelerator memory the entry was matched to
	FreeGiB     float64 // the accelerator memory free now; 0 when it is not known
	Recommended bool
	OnServer    bool // the host server already has it: no download
}

// Label is what the person reads for the entry: the tag, then what to know about it, comma separated.
func (e MenuEntry) Label(recommended bool) string {
	if !e.Fits {
		return e.Model.Ollama + "  " + e.Model.NeedNote()
	}
	numCtx := e.Model.ContextFor(e.FitGiB)
	var notes []string
	if recommended {
		notes = append(notes, "recommended")
	}
	if e.Model.CPUOnly() {
		notes = append(notes, "small")
	}
	use := e.Model.Estimate(numCtx)
	notes = append(notes, e.Model.UseNote(numCtx))
	if e.FreeGiB > 0 && !e.Model.CPUOnly() && use > e.FreeGiB*gbPerGiB {
		notes = append(notes, "more than is free now")
	}
	notes = append(notes, e.download())
	if e.Model.Tested {
		notes = append(notes, "tested with Kubemoot")
	} else {
		notes = append(notes, "not yet tested with Kubemoot")
	}
	return e.Model.Ollama + "  " + strings.Join(notes, ", ")
}

// UseNote is the memory the model uses at a window, as the menu and the plan both say it.
func (m KnownModel) UseNote(numCtx int) string {
	return fmt.Sprintf("uses about %s GB with a %dk context", trimFloat(m.Estimate(numCtx)), numCtx/1024)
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

// Budget is the accelerator memory a menu is matched to: the total in whole GiB (0 for none) and what is
// free now (0 when it is not known).
type Budget struct {
	TotalGiB int
	FreeGiB  float64
}

// Menu orders the known models for an accelerator of fitGiB with no reading of its free memory.
func Menu(models []KnownModel, fitGiB int, onServer []string) []MenuEntry {
	return MenuFor(models, Budget{TotalGiB: fitGiB}, onServer)
}

// MenuFor orders the known models for a budget: the largest whose estimate fits the total first and marked
// recommended, then the others that fit, then the ones too large, the smallest first. onServer holds the tags the host server
// already has.
func MenuFor(models []KnownModel, b Budget, onServer []string) []MenuEntry {
	var fit, tooBig []MenuEntry
	for _, m := range models {
		e := MenuEntry{Model: m, Fits: m.Fits(b.TotalGiB), FitGiB: b.TotalGiB, FreeGiB: b.FreeGiB, OnServer: hasTag(onServer, m.Ollama)}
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
	slices.SortStableFunc(tooBig, func(a, b MenuEntry) int { return int(math.Round((a.Model.SizeGB - b.Model.SizeGB) * 100)) })
	return append(fit, tooBig...)
}

// hasTag compares Ollama tags the way Ollama does: a name with no tag is :latest.
func hasTag(tags []string, want string) bool {
	return slices.ContainsFunc(tags, func(t string) bool { return withTag(t) == withTag(want) })
}

// withTag is the name with its tag, :latest when it has none. A colon before the last "/" is a registry port
// (host:5000/lib/m), not a tag.
func withTag(name string) string {
	if strings.Contains(name[strings.LastIndex(name, "/")+1:], ":") {
		return name
	}
	return name + ":latest"
}
