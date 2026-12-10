package install

import (
	"strings"
)

// MissingTool is a tool the chosen path needs and the machine does not have, with the line that installs it.
type MissingTool struct {
	Name    string
	Install string
}

// Line is the tool and how to get it, as one line.
func (m MissingTool) Line() string { return m.Name + ": " + m.Install }

const helmLinuxScript = "curl -fsSL https://raw.githubusercontent.com/helm/helm/main/scripts/get-helm-3 | bash"

// kindLinuxLine is kind's own download line (amd64; kind-linux-arm64 on ARM).
const kindLinuxLine = "curl -Lo ./kind https://kind.sigs.k8s.io/dl/latest/kind-linux-amd64 && chmod +x ./kind && sudo mv ./kind /usr/local/bin/kind (kind-linux-arm64 on ARM)"

// toolInstall is the one-line install of each tool, by platform (runtime.GOOS names).
var toolInstall = map[string]map[string]string{
	litWindows: {litHelm: "winget install Helm.Helm", litKind: "winget install Kubernetes.kind",
		litDocker: "install Docker Desktop (https://docs.docker.com/desktop/setup/install/windows-install/)", litKubectl: "install Docker Desktop, which brings kubectl (https://docs.docker.com/desktop/setup/install/windows-install/)"},
	litDarwin: {litHelm: "brew install helm", litKind: "brew install kind",
		litDocker: "install Docker Desktop (https://docs.docker.com/desktop/setup/install/mac-install/)", litKubectl: "brew install kubectl"},
	litLinux: {litHelm: helmLinuxScript, litKind: kindLinuxLine,
		litDocker: "install Docker Engine (https://docs.docker.com/engine/install/)", litKubectl: "see https://kubernetes.io/docs/tasks/tools/"},
}

// installFor is how to install a tool on the platform.
func installFor(goos, tool string) string {
	if cmds, ok := toolInstall[goos]; ok {
		return cmds[tool]
	}
	return toolURL(tool)
}

// missingTools lists, in a fixed order, every tool of the path that is not on this machine. A new kind cluster adds
// docker and kind.
func (d *Deps) missingTools(newKind bool) []MissingTool {
	need := []string{litKubectl, litHelm}
	if newKind {
		need = append(need, litDocker, litKind)
	}
	var out []MissingTool
	for _, t := range need {
		if !d.Have(t) {
			out = append(out, MissingTool{Name: t, Install: installFor(d.GOOS, t)})
		}
	}
	return out
}

func toolNames(m []MissingTool) string {
	names := make([]string, len(m))
	for i, t := range m {
		names[i] = t.Name
	}
	return strings.Join(names, ", ")
}

// windowsPathNote is the last line of the hint on Windows.
const windowsPathNote = "Open a new PowerShell window afterwards, so PATH is updated."

// refuseMissing is the one refusal that lists every missing tool and how to install each.
func (d *Deps) refuseMissing(m []MissingTool) error {
	title := "Missing tool: " + m[0].Name
	if len(m) > 1 {
		title = "Missing tools: " + toolNames(m)
	}
	lines := make([]string, 0, len(m)+2)
	lines = append(lines, "Install what is missing, then run kmctl install again:")
	for _, t := range m {
		lines = append(lines, "  "+t.Line())
	}
	if d.GOOS == litWindows {
		lines = append(lines, windowsPathNote)
	}
	return stop(title+". Nothing was changed.", strings.Join(lines, "\n"))
}

// missingRow is the summary field of a dry run that found tools missing: each tool and its install line.
func missingRow(goos string, m []MissingTool) string {
	parts := make([]string, len(m))
	for i, t := range m {
		parts[i] = t.Line()
	}
	text := strings.Join(parts, "; ")
	if goos == litWindows {
		text += "; " + windowsPathNote
	}
	return text
}
