package install

import (
	"context"
	"fmt"
	"strings"
)

// ObservabilityDocs says how to add Grafana, Prometheus and Tempo, which the install leaves out.
const ObservabilityDocs = "https://kubemoot.org/docs/introduction/install/#add-observability"

// summarize shows, before anything changes, what will happen in plain words: where Kubemoot goes, the
// accelerator found, the model server, the model and its download, the memory, and what is and is not
// installed.
func (in *Installer) summarize(ctx context.Context, t Target, m ModelChoice, res Resolved, mem MemoryReading) {
	lines := []string{
		row("Where", t.Where()),
		row("Accelerator", acceleratorLine(in)),
		row("Model server", serverLine(m)),
		row("Model", modelLine(m)),
		row("Memory", memoryLine(m, mem)),
		row("Model file", in.D.ModelFilePath()+modelFileNote(in.D.ModelFilePath())),
		row("Installs", in.kubemootText(res)+", NATS (the message bus the agents talk over, always installed) and the starter crew "+crewName+
			" with its Moot (where the crew's agents discuss your question)"),
		row("Left out", "Observability (Grafana, Prometheus, Tempo) is not installed; see "+ObservabilityDocs+" to add it."),
	}
	if t.New {
		lines = append(lines[:1], append([]string{row("Kind node", in.D.KindNodeImage(ctx))}, lines[1:]...)...)
	}
	if words := in.O.optInText(); words != "" {
		lines = append(lines, row("Not verified", words))
	}
	in.UI.Box("What the install will do", lines...)
}

func acceleratorLine(in *Installer) string {
	if in.O.AcceleratorMemorySet {
		if in.acc.FitGiB() == 0 {
			return "none (CPU only, as --accelerator-memory 0 says)"
		}
		return fmt.Sprintf("%d GB, as --accelerator-memory says", in.acc.FitGiB())
	}
	return in.acc.Describe()
}

func serverLine(m ModelChoice) string {
	if m.Host != nil {
		return m.Host.Describe()
	}
	return "a small model on the CPU in the cluster (answers will be slow)"
}

func modelLine(m ModelChoice) string {
	line := m.Pick.PullName() + ", " + m.Pick.DownloadText()
	if p := m.Pick; p.Base != "" {
		line += fmt.Sprintf("; the crew uses a copy named %s with a context window of %d tokens", p.Primary(), p.Context)
	}
	if m.Pick.Unchecked {
		line += "; not in the list of models checked for fit"
	}
	if m.Host == nil {
		line = m.Pick.Primary() + ", downloaded by the model server in the cluster"
	}
	return line
}

func modelFileNote(path string) string {
	models, exists := existingModels(path)
	switch {
	case !exists:
		return " (new)"
	case len(models) == 0:
		return " (already exists and holds no model; it will be replaced)"
	}
	return " (already exists and holds " + strings.Join(models, ", ") + "; it will be replaced)"
}

// kubemootText names the Kubemoot that will run: its version, or the directory its manifests come from.
func (in *Installer) kubemootText(res Resolved) string {
	switch {
	case res.Version != "":
		return "Kubemoot " + res.Version
	case in.O.Manifests != "":
		return "Kubemoot from " + in.O.Manifests
	}
	return "Kubemoot"
}

// memoryLine says what the install needs and which memory limits it: the nodes' allocatable memory for an
// existing context; for a new kind cluster the machine's free memory and what Docker may use.
func memoryLine(m ModelChoice, mem MemoryReading) string {
	need := gib(MemoryNeedMiB(m.Host == nil))
	if mem.Source == "cluster" {
		return fmt.Sprintf("%s needed; the cluster's %s have %s allocatable", need, plural(mem.Nodes, "node"), gib(mem.FreeMiB))
	}
	if mem.DockerMiB == 0 {
		return fmt.Sprintf("%s needed; this machine has %s free (Docker did not say how much it may use)", need, gib(mem.FreeMiB))
	}
	limit := "this machine"
	if mem.DockerLimits() {
		limit = "Docker"
	}
	return fmt.Sprintf("%s needed; this machine has %s free and Docker may use %s, so %s limits the install", need, gib(mem.HostMiB), gib(mem.DockerMiB), limit)
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// row is one "Label:  text" line of the summary, the texts lined up.
func row(label, text string) string { return fmt.Sprintf("%-15s%s", label+":", text) }
