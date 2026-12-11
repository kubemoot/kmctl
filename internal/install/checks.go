package install

import (
	"fmt"
	"strings"
)

// checksTitle is the section that says what was found on this machine.
const checksTitle = "Checking this machine"

// reportChecks prints what the checks found, before the plan: the clusters, the accelerator and the model server.
func (in *Installer) reportChecks(f *flow) {
	lines := []CheckLine{
		{Text: "Installer files: downloaded and verified"},
		{Text: "Clusters: " + clusterCheck(f.target)},
		{Text: "Accelerator: " + acceleratorCheck(in)},
	}
	lines = append(lines, in.serverChecks(f.model)...)
	in.UI.TrailChecks(checksTitle, in.banner(f.res), "Ready to plan", lines)
}

// clusterCheck says where the install will go.
func clusterCheck(t Target) string {
	if t.New {
		return fmt.Sprintf("a new kind cluster named %s will be made", t.KindName)
	}
	return "using the existing context " + t.Context
}

// acceleratorCheck says what runs the model, plainly when nothing was found.
func acceleratorCheck(in *Installer) string {
	line := acceleratorLine(in)
	if strings.HasPrefix(line, "none") {
		return "none found, the model will run on the CPU"
	}
	return line
}

// serverChecks are the lines about the model server: the one found with its models, servers that serve none,
// or the plain fact that the model runs in the cluster.
func (in *Installer) serverChecks(m ModelChoice) []CheckLine {
	var lines []CheckLine
	for _, d := range in.noModels {
		lines = append(lines, CheckLine{Text: "Model server: " + d + ", but it serves no models, so it is not used"})
	}
	if m.Host == nil {
		return append(lines, CheckLine{Text: "Model server: none used, the model runs on the CPU inside the cluster"})
	}
	lines = append(lines, CheckLine{Text: "Model server: " + m.Host.Name() + " at " + m.Host.URL})
	if len(m.Host.Models) > 0 {
		lines = append(lines, CheckLine{Text: "models: " + strings.Join(m.Host.Models, ", "), Detail: true})
	}
	return lines
}
