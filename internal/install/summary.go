package install

import (
	"context"
	"fmt"
	"strings"

	"github.com/kubemoot/kmoot/internal/accel"
)

// ObservabilityDocs says how to add Grafana, Prometheus and Tempo, which the install leaves out.
const ObservabilityDocs = DocsBase + "install-reference/#add-observability"

// DocsBase is the address of the introduction pages on kubemoot.org; the links kmoot prints are built from it.
const DocsBase = "https://kubemoot.org/docs/introduction/"

// NextStepsDocs is the page that says what to do after the install.
const NextStepsDocs = DocsBase + "next-steps/"

// registryText is the Registry row: the host of --source and where its credentials come from (never shown). It is empty without --source.
func (o Options) registryText() string {
	if o.Source == "" {
		return ""
	}
	text := registryHost(o.Source)
	if o.RegistryAuth != "" {
		text += ", credentials from " + o.RegistryAuth + " (never shown)"
	}
	return text
}

// Labels of the plan's rows.
const (
	rowInstalls = "Installs"
	rowWhere    = "Where"
	rowModel    = "Model"
	rowServer   = "Model server"
)

// summarize shows, before anything changes, what will happen in plain words: where Kubemoot goes, the
// accelerator found, the model server, the models and the memory, and what is and is not installed. One idea
// to a row.
func (in *Installer) summarize(ctx context.Context, t Target, m ModelChoice, res Resolved, mem MemoryReading, cluster Cluster) error {
	if _, err := in.embeddingModel(ctx, res); err != nil {
		return err
	}
	rows := []Row{{rowWhere, t.Where()}}
	rows = append(rows, in.kubernetesRow(ctx, t, cluster)...)
	rows = append(rows, Row{"Tools", in.toolsRow(t.New)})
	in.notePathTools(t.New)
	rows = append(rows,
		Row{"Accelerator", acceleratorLine(in)},
		Row{rowServer, serverLine(m)},
		Row{rowModel, modelLine(m)},
		Row{rowMode, modeLine(in.O.mode())})
	if e := in.embeddingRow(m); e != "" {
		rows = append(rows, Row{"Embeddings", e})
	}
	if d := in.downloadsRow(m); d != "" {
		rows = append(rows, Row{"Downloads", d})
	}
	rows = append(rows,
		Row{"Cluster memory", memoryLine(m, mem, in.cpu.MemoryMiB)},
		Row{"Model file", in.D.ModelFilePath() + modelFileNote(in.D.ModelFilePath())},
		Row{rowInstalls, in.kubemootText(res) + ", NATS (the message bus), and the crew " + crewName + " with its Moot"},
		Row{"Left out", "Observability (Grafana, Prometheus, Tempo); see " + ObservabilityDocs})
	rows = append(rows, in.noticeRows()...)
	rows = append(rows, in.UI.noticeRows()...)
	if isDockerDesktop(t.Context, false) {
		if note := in.O.dockerDesktopNote(); note != "" {
			rows = append(rows, Row{"Warning", note})
		}
	}
	in.UI.Section("What the install will do", in.withDecisions(rows)...)
	return nil
}

// kubernetesRow is the Kubernetes row: a new kind cluster's version from kind's node image, an existing
// cluster's from its API server; none when it cannot be read.
func (in *Installer) kubernetesRow(ctx context.Context, t Target, cluster Cluster) []Row {
	if t.New {
		return []Row{{"Kubernetes", in.D.KindKubernetes(ctx)}}
	}
	if k := kubernetesOfCluster(ctx, cluster); k != "" {
		return []Row{{"Kubernetes", k}}
	}
	return nil
}

// noticeRows are the rows that say what is unusual: the registry, the architecture, the tools missing, and what
// is not verified.
func (in *Installer) noticeRows() []Row {
	var rows []Row
	if reg := in.O.registryText(); reg != "" {
		rows = append(rows, Row{"Registry", reg})
	}
	if in.archWarn != "" {
		rows = append(rows, Row{"Architecture", in.archWarn})
	}
	if len(in.missing) > 0 {
		rows = append(rows, Row{"Missing tools", missingRow(in.D.GOOS, in.missing)})
	}
	if words := in.O.optInText(); words != "" {
		rows = append(rows, Row{"Not verified", words})
	}
	return rows
}

// withDecisions adds to a row how its decision was made when nobody was asked ("set by --model").
func (in *Installer) withDecisions(rows []Row) []Row {
	for i, r := range rows {
		label := r.Label
		if label == rowInstalls {
			label = "Kubemoot version"
		}
		if how := in.UI.how(label); how != "" {
			rows[i].Value = withHow(rows[i].Value, how)
		}
	}
	return rows
}

// withHow adds how a decision was made to a row's value, inside the value's own closing bracket when it has one:
// "a model (answers will be slow; set by --model-server)".
func withHow(value, how string) string {
	if v, ok := strings.CutSuffix(value, ")"); ok {
		return v + "; " + how + ")"
	}
	return value + " (" + how + ")"
}

func acceleratorLine(in *Installer) string {
	if in.O.AcceleratorMemorySet {
		if in.acc.FitGiB() == 0 {
			return "none (CPU only, as --accelerator-memory 0 says)"
		}
		return fmt.Sprintf("%d GB, as --accelerator-memory says", in.acc.FitGiB())
	}
	line := in.acc.Field()
	if in.O.ModelServer == flagCPU && in.acc.Kind != accel.None && in.acc.Kind != "" {
		line += " (not used: --model-server cpu runs the model on the CPU)"
	}
	return line
}

func serverLine(m ModelChoice) string {
	if m.Host != nil {
		return m.Host.Where()
	}
	return cpuServerLine
}

func modelLine(m ModelChoice) string {
	p := m.Pick
	if m.Host == nil {
		line := p.Primary()
		if p.Known != nil {
			line += ", about " + sizeWords(p.Known.SizeGB)
		}
		return line + ", downloaded by the model server in the cluster"
	}
	line := p.PullName()
	if p.Base != "" {
		line += ", " + fmt.Sprintf("%dk context", p.Context/1024)
	}
	line += ", " + p.DownloadText()
	if p.Base != "" {
		line += "; the crew uses " + p.Primary()
		if p.CopyExisted && p.CopyCreate {
			line += " (it replaces the existing one, which has another context)"
		}
	}
	if p.Unchecked {
		line += "; not in the list of models checked for fit"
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
	if _, exists := existingModels(path); !exists {
		return " (new)"
	}
	return " (will be replaced)"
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
func memoryLine(m ModelChoice, mem MemoryReading, cpuMiB int64) string {
	needMiB := int64(BaseMemoryMiB)
	if m.Host == nil {
		needMiB += cpuMiB
	}
	need := gib(needMiB)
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
	return v + " (the cluster's API server)"
}
