package install

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/kubemoot/kmctl/internal/version"
)

// ObservabilityDocs says how to add Grafana, Prometheus and Tempo, which the install leaves out.
const ObservabilityDocs = DocsBase + "install/#add-observability"

// DocsBase is the address of the introduction pages on kubemoot.org; the links kmctl prints are built from it.
const DocsBase = "https://kubemoot.org/docs/introduction/"

// NextStepsDocs is the page that says what to do after the install.
const NextStepsDocs = DocsBase + "next-steps/"

// registryText is the Registry row: the host of --source, where its credentials come from (never shown), and how
// the nodes get to pull from it. It is empty without --source.
func (o Options) registryText(t Target) string {
	if o.Source == "" {
		return ""
	}
	text := registryHost(o.Source)
	if o.RegistryAuth != "" {
		text += "; credentials from " + o.RegistryAuth + " (never shown)"
	}
	switch {
	case !o.needsNodeRegistry():
	case t.New:
		text += "; the new kind cluster's nodes are set up to pull from it"
	default:
		text += "; " + o.existingRegistryNote(t)
	}
	return text
}

// summarize shows, before anything changes, what will happen in plain words: where Kubemoot goes, the
// accelerator found, the model server, the model and its download, the memory, and what is and is not
// installed.
func (in *Installer) summarize(ctx context.Context, t Target, m ModelChoice, res Resolved, mem MemoryReading, cluster Cluster) {
	in.embeddingModel(ctx, res)
	lines := []string{
		row("kmctl", version.Version),
		row("Where", t.Where()),
		row("Accelerator", acceleratorLine(in)),
		row("Model server", serverLine(m)),
		row("Model", in.modelRow(m)),
		row("Cluster memory", memoryLine(m, mem)),
		row("Model file", in.D.ModelFilePath()+modelFileNote(in.D.ModelFilePath())+". "+moreServersNote),
		row("Installs", in.kubemootText(res)+", NATS (the message bus the agents talk over, always installed) and the starter crew "+crewName+
			" with its Moot (where the crew's agents discuss your question)"),
		row("Left out", "Observability (Grafana, Prometheus, Tempo) is not installed; see "+ObservabilityDocs+" to add it."),
	}
	if t.New {
		node := in.D.KindNodeImage(ctx)
		lines = append(lines[:2], append([]string{row("Kind node", node), row("Kubernetes", kubernetesOfImage(node))}, lines[2:]...)...)
	} else if k := kubernetesOfCluster(ctx, cluster); k != "" {
		lines = append(lines[:2], append([]string{row("Kubernetes", k)}, lines[2:]...)...)
	}
	if reg := in.O.registryText(t); reg != "" {
		lines = append(lines, row("Registry", reg))
	}
	if in.archWarn != "" {
		lines = append(lines, row("Architecture", in.archWarn))
	}
	if len(in.missing) > 0 {
		lines = append(lines, row("Missing tools", missingRow(in.D.GOOS, in.missing)))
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
	return in.acc.Field()
}

func serverLine(m ModelChoice) string {
	if m.Host != nil {
		return m.Host.Where()
	}
	return cpuServerLine
}

func modelLine(m ModelChoice) string {
	p := m.Pick
	line := p.PullName()
	if p.Known != nil && p.Base != "" {
		line += ", " + p.Known.UseNote(p.Context)
	}
	line += ", " + p.DownloadText()
	if p.Base != "" {
		line += fmt.Sprintf("; the crew uses %s, %s configured with %s", p.Primary(), p.Base, windowWords(p.Context))
		if p.Known == nil {
			line += fmt.Sprintf(" with a context window of %d tokens", p.Context)
		}
		if p.CopyExisted && p.CopyCreate {
			line += " (it replaces the existing configured model, which has another window)"
		}
	}
	if m.Pick.Unchecked {
		line += "; not in the list of models checked for fit"
	}
	if m.Host == nil {
		line = m.Pick.Primary() + ", downloaded by the model server in the cluster"
	}
	return line
}

// windowWords says a context window the way a person reads it: "an 8k context window".
func windowWords(tokens int) string {
	article := "a"
	if k := tokens / 1024; k == 8 || k == 11 || k == 18 {
		article = "an"
	}
	return fmt.Sprintf("%s %dk context window", article, tokens/1024)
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
	return productName
}

// memoryLine says what the install needs and which memory limits it: the nodes' allocatable memory for an
// existing context; for a new kind cluster the machine's free memory and what Docker may use.
func memoryLine(m ModelChoice, mem MemoryReading) string {
	need := gib(MemoryNeedMiB(m.Host == nil))
	if mem.Source == memorySourceCluster {
		return fmt.Sprintf("needs %s; the cluster's %s have %s allocatable", need, plural(mem.Nodes, "node"), gib(mem.FreeMiB))
	}
	switch {
	case mem.DockerMiB == 0:
		return fmt.Sprintf("needs %s; %s free (Docker did not say how much it may use)", need, gib(mem.FreeMiB))
	case mem.DockerLimits():
		return fmt.Sprintf("needs %s; Docker may use %s", need, gib(mem.DockerMiB))
	}
	return fmt.Sprintf("needs %s; %s free", need, gib(mem.HostMiB))
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// row is one "Label:  text" line of the summary, the texts lined up.
func row(label, text string) string { return fmt.Sprintf("%-17s%s", label+":", text) }

// modelRow is the Model row: the chat model, then the embedding model the chart names.
func (in *Installer) modelRow(m ModelChoice) string {
	line := modelLine(m)
	if e := in.embeddingRow(m); e != "" {
		line += "; " + e
	}
	return line
}

var k8sVersionRe = regexp.MustCompile(`v\d+\.\d+\.\d+`)

// kubernetesOfImage is the Kubernetes version of a kind node image ("kindest/node:v1.35.0"); when kmctl does not
// know the image of the installed kind, it says whose default it is.
func kubernetesOfImage(image string) string {
	if v := k8sVersionRe.FindString(image); v != "" {
		return v + " (the kind node image)"
	}
	if _, kindVersion, ok := strings.Cut(image, " for kind "); ok {
		return "kind's default for kind " + kindVersion
	}
	return "kind's default node image"
}

// kubernetesOfCluster is the full version of an existing cluster's API server (v1.35.0), or "" when it cannot
// be read.
func kubernetesOfCluster(ctx context.Context, c Cluster) string {
	if c == nil {
		return ""
	}
	v, err := c.ServerGitVersion(ctx)
	if err != nil || v == "" {
		return ""
	}
	return v + " (the cluster's server)"
}
