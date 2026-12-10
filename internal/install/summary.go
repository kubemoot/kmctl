package install

import (
	"fmt"
	"strings"
)

// ObservabilityDocs says how to add Grafana, Prometheus and Tempo, which the install leaves out.
const ObservabilityDocs = "https://kubemoot.org/docs/introduction/install/#add-observability"

// summarize shows, before anything changes, what will happen in plain words: where Kubemoot goes, the
// accelerator found, the model server, the model and its download, the memory, and what is and is not
// installed.
func (in *Installer) summarize(t Target, m ModelChoice, res Resolved, mem MemoryReading) {
	where := "the existing context " + t.Context
	if t.New {
		where = "a new kind cluster named " + t.KindName + " (context " + t.Context + ")"
	}
	lines := []string{
		row("Where", where),
		row("Accelerator", acceleratorLine(in)),
		row("Model server", serverLine(m)),
		row("Model", modelLine(m)),
		row("Memory", fmt.Sprintf("%s needed, %s free", gib(MemoryNeedMiB(m.Host == nil)), gib(mem.FreeMiB))),
		row("Model file", in.D.ModelFilePath()+modelFileNote(in.D.ModelFilePath())),
		row("Installs", kubemootText(res)+", NATS (the moot's message bus, always installed) and the starter crew "+crewName),
		row("Not installed", "Observability (Grafana, Prometheus, Tempo) is not installed; see "+ObservabilityDocs+" to add it."),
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

func kubemootText(res Resolved) string {
	if res.Version == "" {
		return "Kubemoot"
	}
	return "Kubemoot " + res.Version
}

// row is one "Label:  text" line of the summary, the texts lined up.
func row(label, text string) string { return fmt.Sprintf("%-15s%s", label+":", text) }
