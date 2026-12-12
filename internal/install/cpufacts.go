package install

import (
	"strings"

	"sigs.k8s.io/yaml"
)

// engineOllamaType is the type of an Ollama model server in operator-values.yaml.
const engineOllamaType = "ollama"

// The CPU server's facts when the installer files predate the quickstart's modelServers entry in
// operator-values.yaml, which now names its model, endpoint and memory. A release that names them never reaches these.
const (
	fallbackCPUModel    = "qwen2.5:1.5b"
	fallbackCPUEndpoint = "http://ollama.ollama:11434"
	fallbackCPUMemory   = CPUModelMemoryMiB
)

// CPUFacts is what the installer files say about the CPU model server: its chat model, endpoint and memory, its image
// and what each download weighs. Nothing here is a constant of kmctl for a release that says it; a size the files do
// not give is 0, said as "size not known".
type CPUFacts struct {
	Model     string         // the chat model the quickstart's Ollama downloads (operator-values.yaml)
	Endpoint  string         // where the cluster reaches it (operator-values.yaml)
	MemoryMiB int64          // the host memory the fit gate may spend on models there (operator-values.yaml)
	Image     string         // the Ollama image as ollama.yaml pins it: repository:tag@sha256:digest, deployed unchanged
	Downloads []downloadSize // the optional downloads list of models.yaml: what an image or a model weighs
}

// downloadSize is one entry of the optional downloads list of models.yaml: an image (by repository) or a model.
type downloadSize struct {
	Image  string  `json:"image,omitempty"`
	Model  string  `json:"model,omitempty"`
	SizeGB float64 `json:"sizeGB"`
}

// loadCPUFacts reads the facts from the installer files; downloads is the list the one strict read of models.yaml
// returned.
func loadCPUFacts(files map[string]string, downloads []downloadSize) CPUFacts {
	f := cpuServerOf(files["operator-values.yaml"])
	f.Image = ollamaImageOf(files["ollama.yaml"])
	f.Downloads = downloads
	return f
}

// cpuServerOf is the first Ollama server operator-values.yaml declares, with the fallbacks for what it does not say.
func cpuServerOf(values string) CPUFacts {
	f := CPUFacts{Model: fallbackCPUModel, Endpoint: fallbackCPUEndpoint, MemoryMiB: fallbackCPUMemory}
	var doc struct {
		ModelServers []struct {
			Type      string `json:"type"`
			Endpoint  string `json:"endpoint"`
			MemoryMiB int64  `json:"memoryMiB"`
			Models    []struct {
				Model string `json:"model"`
			} `json:"models"`
		} `json:"modelServers"`
	}
	if yaml.Unmarshal([]byte(values), &doc) != nil {
		return f
	}
	for _, s := range doc.ModelServers {
		if s.Type != engineOllamaType || len(s.Models) == 0 || s.Models[0].Model == "" {
			continue
		}
		f.Model = s.Models[0].Model
		if s.Endpoint != "" {
			f.Endpoint = s.Endpoint
		}
		if s.MemoryMiB > 0 {
			f.MemoryMiB = s.MemoryMiB
		}
		break
	}
	return f
}

// ollamaImageOf is the image of the container named ollama in the Deployments of ollama.yaml, whole (tag and digest),
// or "". It reads the YAML, so an init container or a sidecar never answers for it.
func ollamaImageOf(manifest string) string {
	for _, doc := range strings.Split(manifest, "\n---") {
		var d struct {
			Kind string `json:"kind"`
			Spec struct {
				Template struct {
					Spec struct {
						Containers []struct {
							Name  string `json:"name"`
							Image string `json:"image"`
						} `json:"containers"`
					} `json:"spec"`
				} `json:"template"`
			} `json:"spec"`
		}
		if yaml.Unmarshal([]byte(doc), &d) != nil || d.Kind != "Deployment" {
			continue
		}
		for _, c := range d.Spec.Template.Spec.Containers {
			if c.Name == ollamaContainerName && c.Image != "" {
				return c.Image
			}
		}
	}
	return ""
}

// imageGB is the download of the CPU server's image, 0 when the list does not give it.
func (f CPUFacts) imageGB() float64 {
	for _, d := range f.Downloads {
		if d.Image != "" && sameRepo(d.Image, f.Image) {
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

// sameRepo says an image is of a repository, whatever registry its reference names: docker.io/ollama/ollama and a
// Harbor project path both match "ollama/ollama" by the repository's own path.
func sameRepo(listed, image string) bool {
	have, want := imageRepo(image), imageRepo(listed)
	return have == want || strings.HasSuffix(have, "/"+want)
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

// cpuCapable says the in-cluster Ollama can run the model: it is the CPU default, or its estimate at the window used
// with no accelerator fits the memory the release declares for that server.
func (f CPUFacts) cpuCapable(m KnownModel) bool {
	return m.CPU || m.Estimate(contextNoAccelerator) <= float64(f.MemoryMiB)/1024*gbPerGiB
}

// server is the ModelServer entry for the CPU Ollama the install runs in the cluster.
func (f CPUFacts) server() map[string]any {
	return map[string]any{
		fieldName: serverOllamaLocal, "type": "ollama", fieldEndpoint: f.Endpoint,
		// A CPU Ollama has no VRAM to discover: declare the host RAM the fit gate may spend on models.
		"memoryMiB": f.MemoryMiB,
	}
}

// sizeOrUnknown says a size, or "size not known" for 0.
func sizeOrUnknown(gb float64) string {
	if gb <= 0 {
		return "size not known"
	}
	return sizeWords(gb)
}
