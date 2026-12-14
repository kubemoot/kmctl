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

// toolInstall is the one-line install of each tool kmoot needs on the machine (helm and kind are not among them: kmoot
// fetches its own pinned copies), by platform (runtime.GOOS names).
var toolInstall = map[string]map[string]string{
	goosWindows: {toolDocker: "install Docker Desktop (https://docs.docker.com/desktop/setup/install/windows-install/)", toolKubectl: "install Docker Desktop, which brings kubectl (https://docs.docker.com/desktop/setup/install/windows-install/)"},
	goosDarwin:  {toolDocker: "install Docker Desktop (https://docs.docker.com/desktop/setup/install/mac-install/)", toolKubectl: "brew install kubectl"},
	goosLinux:   {toolDocker: "install Docker Engine (https://docs.docker.com/engine/install/)", toolKubectl: "see https://kubernetes.io/docs/tasks/tools/"},
}

// installFor is how to install a tool on the platform.
func installFor(goos, tool string) string {
	if cmds, ok := toolInstall[goos]; ok {
		return cmds[tool]
	}
	return toolURL(tool)
}

// missingTools lists, in a fixed order, every tool of the path that is not on this machine: kubectl, and docker for a
// new kind cluster. helm and kind are not looked for: kmoot fetches its own.
func (d *Deps) missingTools(newKind bool) []MissingTool {
	need := []string{toolKubectl}
	if newKind {
		need = append(need, toolDocker)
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
	lines = append(lines, "Install what is missing, then run kubectl kmoot install again:")
	for _, t := range m {
		lines = append(lines, "  "+t.Line())
	}
	if d.GOOS == goosWindows {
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
	if goos == goosWindows {
		text += "; " + windowsPathNote
	}
	return text
}
