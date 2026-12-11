package install

import (
	"regexp"
	"strings"

	"sigs.k8s.io/yaml"
)

// fallbackCPUModel is the CPU chat model only for installer files that predate the quickstart's modelServers entry
// in operator-values.yaml, which now names it. A release that names its own never reaches it.
const fallbackCPUModel = "qwen2.5:1.5b"

// CPUFacts is what the installer files say about the CPU model server: its chat model, its image and what each
// download weighs. Nothing here is a constant of kmctl; a size the files do not give is 0, said as "size not known".
type CPUFacts struct {
	Model     string         // the chat model the quickstart's Ollama downloads (operator-values.yaml)
	Image     string         // the Ollama image as ollama.yaml pins it: repository:tag@sha256:digest, deployed unchanged
	Downloads []downloadSize // the optional downloads list of models.yaml: what an image or a model weighs
}

var imageLineRe = regexp.MustCompile(`(?m)^\s*image:\s*["']?([^\s"']+)`)

// downloadSize is one entry of the optional downloads list of models.yaml: an image (by repository) or a model.
type downloadSize struct {
	Image  string  `json:"image,omitempty"`
	Model  string  `json:"model,omitempty"`
	SizeGB float64 `json:"sizeGB"`
}

// loadCPUFacts reads the facts from the installer files.
func loadCPUFacts(files map[string]string) CPUFacts {
	f := CPUFacts{Model: cpuModelOf(files["operator-values.yaml"]), Image: ollamaImageOf(files["ollama.yaml"])}
	var doc struct {
		Downloads []downloadSize `json:"downloads"`
	}
	_ = yaml.Unmarshal([]byte(files[modelsFile]), &doc) // an unreadable list is the strict parse's error, not this one's
	f.Downloads = doc.Downloads
	return f
}

// imageGB is the download of the CPU server's image, 0 when the list does not give it.
func (f CPUFacts) imageGB() float64 {
	for _, d := range f.Downloads {
		if d.Image != "" && d.Image == imageRepo(f.Image) {
			return d.SizeGB
		}
	}
	return 0
}

// modelGB is the download of a model the list names, 0 when it does not.
func (f CPUFacts) modelGB(name string) float64 {
	for _, d := range f.Downloads {
		if d.Model != "" && name != "" && withTag(d.Model) == withTag(name) {
			return d.SizeGB
		}
	}
	return 0
}

// cpuModelOf is the first model of the first Ollama server operator-values.yaml declares.
func cpuModelOf(values string) string {
	var doc struct {
		ModelServers []struct {
			Type   string `json:"type"`
			Models []struct {
				Model string `json:"model"`
			} `json:"models"`
		} `json:"modelServers"`
	}
	if yaml.Unmarshal([]byte(values), &doc) == nil {
		for _, s := range doc.ModelServers {
			if s.Type == "ollama" && len(s.Models) > 0 && s.Models[0].Model != "" {
				return s.Models[0].Model
			}
		}
	}
	return fallbackCPUModel
}

// ollamaImageOf is the image ollama.yaml runs, whole (tag and digest), or "".
func ollamaImageOf(manifest string) string {
	if m := imageLineRe.FindStringSubmatch(manifest); m != nil {
		return m[1]
	}
	return ""
}

// imageRepo is an image without its tag and digest: "ollama/ollama".
func imageRepo(image string) string {
	image, _, _ = strings.Cut(image, "@")
	if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
		image = image[:i]
	}
	return image
}

// markCPU marks the entry of the CPU model: it needs no accelerator.
func markCPU(models []KnownModel, name string) {
	for i := range models {
		models[i].CPU = withTag(models[i].Ollama) == withTag(name)
	}
}

// cpuCapable says the in-cluster Ollama can run the model: it is the CPU default, or its estimate at the window
// used with no accelerator fits the memory the CPU server declares.
func cpuCapable(m KnownModel) bool {
	return m.CPU || m.Estimate(contextNoAccelerator) <= float64(CPUModelMemoryMiB)/1024*gbPerGiB
}

// sizeOrUnknown says a size, or "size not known" for 0.
func sizeOrUnknown(gb float64) string {
	if gb <= 0 {
		return "size not known"
	}
	return sizeWords(gb)
}
