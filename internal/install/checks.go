package install

import (
	"context"
	"fmt"
	"strings"
)

// checksTitle is the section that says what was found on this machine.
const checksTitle = "Checking this machine"

// machine is what the first checks found: the contexts and which of them cannot take the install, the accelerator
// (in Installer.acc) and the model servers.
type machine struct {
	names []string
	notes map[string]string // why a context cannot take the install
	hosts []HostServer
}

// preflight looks at this machine before any question: the clusters, the accelerator and the model servers. The
// questions that follow list what it found.
func (in *Installer) preflight(ctx context.Context, res Resolved) {
	m := &machine{notes: map[string]string{}}
	m.names, _, _ = in.D.ContextNames()
	if len(m.names) > 0 && in.O.Context == "" && !in.O.NewKind && !in.O.Yes {
		m.notes = in.checkContexts(ctx, m.names)
	}
	in.acc = in.detectAccelerator(ctx)
	m.hosts = in.detect(ctx)
	in.checked = m
	lines := []CheckLine{
		{Text: in.installerFilesCheck()},
		{Text: "Clusters: " + clusterCheck(m.names)},
	}
	for _, n := range m.names {
		if note := m.notes[n]; note != "" {
			lines = append(lines, CheckLine{Text: n + ": " + note, Detail: true})
		}
	}
	lines = append(lines, CheckLine{Text: "Accelerator: " + acceleratorCheck(in)})
	lines = append(lines, in.serverChecks(m.hosts)...)
	in.UI.TrailChecks(checksTitle, in.banner(res), in.readyWord(), lines)
}

// installerFilesCheck is the first check line: the files come from a release, downloaded and verified, or from the
// directory --manifests names, which nothing checks against a release.
func (in *Installer) installerFilesCheck() string {
	if in.O.Manifests != "" {
		return "Installer files: from " + in.O.Manifests + " (not verified against a release)"
	}
	return "Installer files: downloaded and verified"
}

// clusterCheck says how many contexts the kubeconfig holds.
func clusterCheck(names []string) string {
	switch len(names) {
	case 0:
		return "none in your kubeconfig"
	case 1:
		return "1 in your kubeconfig"
	}
	return fmt.Sprintf("%d in your kubeconfig", len(names))
}

// acceleratorCheck says what runs the model, plainly when nothing was found.
func acceleratorCheck(in *Installer) string {
	line := acceleratorLine(in)
	if strings.HasPrefix(line, "none") {
		return "none found, the model will run on the CPU"
	}
	return line
}

// serverChecks are the lines about the model servers: each one found with its models, servers that serve none, or
// the plain fact that none was found.
func (in *Installer) serverChecks(hosts []HostServer) []CheckLine {
	var lines []CheckLine
	for _, d := range in.noModels {
		lines = append(lines, CheckLine{Text: "Model server: " + d + ", but it serves no models, so it is not used"})
	}
	if in.O.ModelServer == flagCPU {
		return append(lines, CheckLine{Text: "Model server: not looked for, the CPU model was asked for"})
	}
	if len(hosts) == 0 {
		return append(lines, CheckLine{Text: "Model server: none found on this machine, the model runs on the CPU inside the cluster"})
	}
	for _, h := range hosts {
		lines = append(lines, CheckLine{Text: "Model server: " + h.Name() + " at " + h.URL})
		if len(h.Models) > 0 {
			lines = append(lines, CheckLine{Text: "models: " + strings.Join(h.Models, ", "), Detail: true})
		}
	}
	return lines
}

// answerRow prints, in the choices section, the answer a flag or a default gave to a question that was not asked.
func (in *Installer) answerRow(i int, f *flow) {
	var row Row
	switch i {
	case 0:
		row = Row{rowWhere, f.target.Where()}
	case 1:
		row = Row{rowServer, serverLine(f.model)}
	case 2:
		row = Row{rowModel, modelLine(f.model)}
	case 3:
		row = Row{rowMode, f.mode}
	default:
		return
	}
	in.UI.answered(row)
}

// readyWord closes the checks: "Ready" when questions follow, "Ready to plan" when the flags answered them all.
func (in *Installer) readyWord() string {
	o := in.O
	asks := !o.Yes && ((o.Context == "" && !o.NewKind) || o.ModelServer == "" || o.Model == "" || !o.ModeSet)
	if asks {
		return "Ready"
	}
	return "Ready to plan"
}
