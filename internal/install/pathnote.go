package install

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"

	"github.com/kubemoot/kmctl/internal/toolcache"
)

// A helm or kind on PATH is mentioned, never run: kmoot looks for the file only to tell the person that its own
// pinned copy is the one in use, and how to use theirs instead.

// onPath is Deps.OnPath for the real machine: a regular file named tool in a PATH directory. It reads the directory
// entries and runs nothing.
func onPath(tool string) bool {
	names := []string{tool}
	if runtime.GOOS == "windows" {
		names = append(names, tool+".exe")
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		for _, name := range names {
			if info, err := os.Stat(filepath.Join(dir, name)); err == nil && info.Mode().IsRegular() {
				return true
			}
		}
	}
	return false
}

// pathNote is the one line said for a pinned tool the person also has on PATH. It names no version for their copy,
// which kmoot does not run to ask.
func pathNote(tool string) string {
	return "Using the pinned " + tool + " " + toolcache.Version(tool) + "; a " + tool + " is on your PATH (set " +
		toolcache.EnvName(tool) + " to use it)."
}

// notePathTools keeps, for the plan, a line for each pinned tool the install uses that is also on PATH. A tool the
// person named in its environment variable gets none: they chose their own.
func (in *Installer) notePathTools(newKind bool) {
	tools := []string{toolHelm}
	if newKind {
		tools = append(tools, toolKind)
	}
	notePathTools(in.D, tools)
}

// notePathTools says, through the Deps notice, a line for each of tools that is on PATH and not named in its
// environment variable.
func notePathTools(d *Deps, tools []string) {
	if d.OnPath == nil || d.Notice == nil {
		return
	}
	for _, tool := range tools {
		if toolcache.Override(tool) == "" && d.OnPath(tool) {
			d.Notice("On PATH", pathNote(tool))
		}
	}
}

// uninstallTools are the pinned tools an uninstall plan would run: helm for a release to remove, kind for a
// cluster to delete.
func uninstallTools(plan []Action) []string {
	var tools []string
	if slices.ContainsFunc(plan, func(a Action) bool { return a.Verb == verbUninstallRel }) {
		tools = append(tools, toolHelm)
	}
	if slices.ContainsFunc(plan, func(a Action) bool { return a.Verb == verbDeleteKindCluster }) {
		tools = append(tools, toolKind)
	}
	return tools
}
